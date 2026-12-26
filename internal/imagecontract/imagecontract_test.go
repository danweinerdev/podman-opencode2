package imagecontract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

const aiDevtoolsPlugin = "file:///opt/opencode/plugins/ai-devtools"

var (
	expectedCmd        = []string{"opencode2", "--standalone", "--auto"}
	expectedEntrypoint = []string{"/usr/local/libexec/opencode-entrypoint"}
	nestedLabel        = "io.opencode.nested-podman"
	agentEnvLabel      = "io.opencode.agent-env"

	copyLineRE = regexp.MustCompile(`^\s*COPY\s+(.+)$`)
)

// repoRoot walks up from the test's working directory to the directory that
// contains go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("unable to find the repository root: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("unable to find the repository root: no go.mod above the test's directory")
		}
		dir = parent
	}
}

func readFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatalf("unable to read %s: %v", rel, err)
	}
	return string(data)
}

func loadJSON(t *testing.T, rel string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(readFile(t, rel)), &v); err != nil {
		t.Fatalf("unable to read %s: %v", filepath.Base(rel), err)
	}
	return v
}

// stringSlice returns the strings of a decoded JSON array, and whether every
// element was a string.
func stringSlice(v any) ([]string, bool) {
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

// groupValues projects the first capture group of every match.
func groupValues(matches [][]string) []string {
	values := make([]string, len(matches))
	for i, m := range matches {
		values[i] = m[1]
	}
	return values
}

// shlexSplit approximates shlex.split for the whitespace-separated, POSIX
// quoted COPY arguments the Containerfile uses.
func shlexSplit(s string) []string {
	var (
		out     []string
		cur     strings.Builder
		started bool
		quote   rune
		escaped bool
	)
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			started = true
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
		default:
			switch r {
			case '\\':
				escaped = true
				started = true
			case '\'':
				quote = '\''
				started = true
			case '"':
				quote = '"'
				started = true
			case ' ', '\t', '\n', '\r', '\f', '\v':
				if started {
					out = append(out, cur.String())
					cur.Reset()
					started = false
				}
			default:
				cur.WriteRune(r)
				started = true
			}
		}
	}
	if started {
		out = append(out, cur.String())
	}
	return out
}

func TestCommand(t *testing.T) {
	// `--auto` auto-approves every permission that is not explicitly denied, so
	// the whole instruction is pinned: changing the flag set is a conscious edit.
	source := readFile(t, "Containerfile")
	commands := regexp.MustCompile(`(?m)^CMD\s+(\[.*\])\s*$`).FindAllStringSubmatch(source, -1)
	if len(commands) != 1 {
		t.Fatalf("expected exactly one CMD instruction, found %d", len(commands))
	}
	var parsed any
	if err := json.Unmarshal([]byte(commands[0][1]), &parsed); err != nil {
		t.Fatalf("CMD is not a JSON array: %s", commands[0][1])
	}
	command, ok := stringSlice(parsed)
	if !ok || !slices.Equal(command, expectedCmd) {
		t.Fatalf("CMD drifted from %q: %v", expectedCmd, parsed)
	}
}

func TestDefaultAgent(t *testing.T) {
	config, ok := loadJSON(t, "container-config.json").(map[string]any)
	if !ok {
		t.Fatal("container-config.json must be a JSON object")
	}
	if got := config["default_agent"]; got != "aid-orchestrator" {
		t.Fatalf("default_agent must be aid-orchestrator, got %v", got)
	}
}

func pluginPackages(t *testing.T, config any) []string {
	t.Helper()
	obj, ok := config.(map[string]any)
	if !ok {
		t.Fatal("container-config.json must be a JSON object")
	}
	plugins, ok := obj["plugins"].([]any)
	if !ok {
		t.Fatal("container-config.json plugins must be an array")
	}
	packages := make([]string, 0, len(plugins))
	for _, entry := range plugins {
		switch e := entry.(type) {
		case string:
			packages = append(packages, e)
		case map[string]any:
			pkg, ok := e["package"].(string)
			if !ok {
				t.Fatalf("unrecognised plugins entry: %v", entry)
			}
			packages = append(packages, pkg)
		default:
			t.Fatalf("unrecognised plugins entry: %v", entry)
		}
	}
	return packages
}

func TestPlugins(t *testing.T) {
	packages := pluginPackages(t, loadJSON(t, "container-config.json"))
	if !slices.Equal(packages, []string{aiDevtoolsPlugin}) {
		t.Fatalf("plugins must be exactly [%s], got %v", aiDevtoolsPlugin, packages)
	}
}

func copyDestinations(source string) []string {
	var destinations []string
	for _, line := range strings.Split(source, "\n") {
		m := copyLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		var tokens []string
		for _, token := range shlexSplit(m[1]) {
			if !strings.HasPrefix(token, "--") {
				tokens = append(tokens, token)
			}
		}
		if len(tokens) == 0 {
			continue
		}
		destinations = append(destinations, strings.TrimRight(tokens[len(tokens)-1], "/"))
	}
	return destinations
}

func TestSkillCopyDestinations(t *testing.T) {
	config, ok := loadJSON(t, "container-config.json").(map[string]any)
	if !ok {
		t.Fatal("container-config.json must be a JSON object")
	}
	skills, ok := config["skills"].([]any)
	if !ok {
		t.Fatal("container-config.json skills must be an array")
	}
	destinations := copyDestinations(readFile(t, "Containerfile"))
	for _, raw := range skills {
		skill, ok := raw.(string)
		if !ok {
			t.Fatalf("skills entries must be strings, got %v", raw)
		}
		if !strings.HasPrefix(skill, "/opt/opencode/plugins/") {
			continue
		}
		matched := false
		for _, destination := range destinations {
			if skill == destination || strings.HasPrefix(skill, destination+"/") {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("skills path %s has no matching Containerfile COPY destination", skill)
		}
	}
}

func TestOpencode2Version(t *testing.T) {
	source := readFile(t, "Containerfile")
	example := loadJSON(t, "examples/opencode-sandbox.json.example")
	sandbox := loadJSON(t, ".opencode-sandbox.json")

	match := regexp.MustCompile(`(?m)^ARG\s+OPENCODE2_VERSION=(\S+)\s*$`).FindStringSubmatch(source)
	if match == nil {
		t.Fatal("Containerfile does not declare ARG OPENCODE2_VERSION")
	}
	version := match[1]

	assertion := regexp.MustCompile(`"\$\(opencode2 --version\)"\s*=\s*"opencode v([^"]*)"`).FindStringSubmatch(source)
	if assertion == nil {
		t.Fatal("Containerfile has no opencode2 --version assertion")
	}
	asserted := assertion[1]
	// The assertion either pins the literal or interpolates the ARG itself.
	if asserted != "${OPENCODE2_VERSION}" && asserted != version {
		t.Fatalf("opencode2 --version assertion %q does not match OPENCODE2_VERSION %q", asserted, version)
	}

	// The ARG is the only pin (Renovate updates it). A sandbox config that
	// passes OPENCODE2_VERSION as a build arg would override it and drift.
	for _, c := range []struct {
		name   string
		config any
	}{
		{"examples/opencode-sandbox.json.example", example},
		{".opencode-sandbox.json", sandbox},
	} {
		obj, ok := c.config.(map[string]any)
		if !ok {
			t.Fatalf("%s must be a JSON object", c.name)
		}
		build, _ := obj["build"].(map[string]any)
		args, _ := build["args"].(map[string]any)
		if _, ok := args["OPENCODE2_VERSION"]; ok {
			t.Fatalf("%s overrides OPENCODE2_VERSION; the Containerfile ARG is the single pin", c.name)
		}
	}
}

func TestClaudeCodeVersion(t *testing.T) {
	source := readFile(t, "Containerfile")
	example := loadJSON(t, "examples/opencode-sandbox.json.example")
	sandbox := loadJSON(t, ".opencode-sandbox.json")

	match := regexp.MustCompile(`(?m)^ARG\s+CLAUDE_CODE_VERSION=(\S+)\s*$`).FindStringSubmatch(source)
	if match == nil {
		t.Fatal("Containerfile does not declare ARG CLAUDE_CODE_VERSION")
	}
	version := match[1]
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(version) {
		t.Fatalf("CLAUDE_CODE_VERSION must be an exact x.y.z release, got %q", version)
	}

	assertion := regexp.MustCompile(`"\$\(claude --version\)"\s*=\s*"([^"]*) \(Claude Code\)"`).FindStringSubmatch(source)
	if assertion == nil {
		t.Fatal("Containerfile has no claude --version assertion")
	}
	asserted := assertion[1]
	if asserted != "${CLAUDE_CODE_VERSION}" && asserted != version {
		t.Fatalf("claude --version assertion %q does not match CLAUDE_CODE_VERSION %q", asserted, version)
	}

	// The ARG is the only pin (Renovate updates it), and the image disables the
	// CLI's self-update so the pin is what runs.
	if !regexp.MustCompile(`(?m)^\s*DISABLE_AUTOUPDATER=1\b`).MatchString(source) {
		t.Fatal("Containerfile does not set DISABLE_AUTOUPDATER=1")
	}
	for _, c := range []struct {
		name   string
		config any
	}{
		{"examples/opencode-sandbox.json.example", example},
		{".opencode-sandbox.json", sandbox},
	} {
		obj, ok := c.config.(map[string]any)
		if !ok {
			t.Fatalf("%s must be a JSON object", c.name)
		}
		build, _ := obj["build"].(map[string]any)
		args, _ := build["args"].(map[string]any)
		if _, ok := args["CLAUDE_CODE_VERSION"]; ok {
			t.Fatalf("%s overrides CLAUDE_CODE_VERSION; the Containerfile ARG is the single pin", c.name)
		}
	}
}

// TestClaudeLogin holds claude-login in the sandbox stage, which full inherits,
// and Claude's config directory, in the image and as the script's fallback, on
// the volume the launcher mounts.
func TestClaudeLogin(t *testing.T) {
	runtime := instructionLines(stageNamed(t, readFile(t, "Containerfile"), "sandbox"))
	if !strings.Contains(runtime, "COPY --chmod=0755 tools/claude-login /usr/local/bin/claude-login\n") {
		t.Fatal("the sandbox stage must install tools/claude-login in /usr/local/bin, mode 0755")
	}
	dir := policy.OpencodeDataMount + "/claude"
	if !strings.Contains(runtime, "    CLAUDE_CONFIG_DIR="+dir+" \\\n") {
		t.Fatalf("the sandbox stage must set CLAUDE_CONFIG_DIR=%s", dir)
	}
	if !strings.Contains(readFile(t, "tools/claude-login"), "${CLAUDE_CONFIG_DIR:-"+dir+"}") {
		t.Fatalf("claude-login must default CLAUDE_CONFIG_DIR to %s", dir)
	}
}

func TestAIDevtoolsRef(t *testing.T) {
	source := readFile(t, "Containerfile")
	match := regexp.MustCompile(`(?m)^ARG\s+AI_DEVTOOLS_REF=(\S+)\s*$`).FindStringSubmatch(source)
	if match == nil {
		t.Fatal("Containerfile does not declare ARG AI_DEVTOOLS_REF")
	}
	ref := match[1]
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(ref) {
		t.Fatalf("AI_DEVTOOLS_REF must be a 40-character git SHA, got %q", ref)
	}
}

func TestSingularPlugin(t *testing.T) {
	config, ok := loadJSON(t, "container-config.json").(map[string]any)
	if !ok {
		t.Fatal("container-config.json must be a JSON object")
	}
	if _, ok := config["plugin"]; ok {
		t.Fatal(`container-config.json has a singular "plugin" key, which selects the legacy v1 loader`)
	}
}

func TestMCPServers(t *testing.T) {
	config, ok := loadJSON(t, "container-config.json").(map[string]any)
	if !ok {
		t.Fatal("container-config.json must be a JSON object")
	}
	mcp, _ := config["mcp"].(map[string]any)
	servers, ok := mcp["servers"].(map[string]any)
	if !ok {
		t.Fatal("container-config.json mcp.servers must be an object")
	}
	for _, name := range []string{"code-graph", "debug", "search"} {
		entry, ok := servers[name].(map[string]any)
		if !ok {
			t.Fatalf("container-config.json must configure the %s MCP server", name)
		}
		if disabled, ok := entry["disabled"].(bool); !ok || disabled {
			t.Fatalf("the %s MCP server must be enabled (disabled: false)", name)
		}
	}
}

func TestPolicyAssetPermissions(t *testing.T) {
	// The config tree is scanned by the runtime, so it stays root-owned and not
	// world-writable. The agents themselves come from the plugin at load time.
	source := readFile(t, "Containerfile")
	if regexp.MustCompile(`chown -R[^\n]*/opt/opencode/config`).MatchString(source) {
		t.Fatal("Containerfile must not chown -R /opt/opencode/config")
	}
	if strings.Contains(source, "chmod 1777 /opt/opencode/config/opencode") {
		t.Fatal("Containerfile must not chmod 1777 /opt/opencode/config/opencode")
	}
	if !strings.Contains(source, "chmod 0755 /opt/opencode/config/opencode") {
		t.Fatal("Containerfile must chmod 0755 /opt/opencode/config/opencode")
	}
}

// TestMainConfigWritable pins the one baked config a session may edit: the
// image user owns container-config.json, and nothing else under /etc/opencode.
func TestMainConfigWritable(t *testing.T) {
	source := strings.ReplaceAll(readFile(t, "Containerfile"), "\\\n", " ")
	owned := regexp.MustCompile(`(?m)\bchown\b[^\n&;]*/etc/opencode[^\n&;]*`).FindAllString(source, -1)
	want := `chown "${USER_UID}:${USER_GID}" /etc/opencode/container-config.json`
	if len(owned) != 1 || strings.TrimSpace(owned[0]) != want {
		t.Fatalf("Containerfile must hand the image user exactly the main config (%s), found %q", want, owned)
	}
}

func TestRuntimeTools(t *testing.T) {
	source := readFile(t, "Containerfile")
	runtime := stageNamed(t, source, "sandbox")
	if !strings.Contains(runtime, "ca-certificates curl wget git gnupg2") {
		t.Fatal("runtime image must install git")
	}
	if !strings.Contains(runtime, "jq ripgrep fd-find less vim nano ShellCheck") {
		t.Fatal("runtime image must install ShellCheck")
	}
	if !strings.Contains(runtime, "command -v git") {
		t.Fatal("runtime image must assert git is installed")
	}
	if !strings.Contains(runtime, "command -v shellcheck") {
		t.Fatal("runtime image must assert shellcheck is installed")
	}
	if !regexp.MustCompile(`(?m)^\s+libcap \\$`).MatchString(runtime) {
		t.Fatal("runtime image must install libcap, which ships getcap")
	}
	if !strings.Contains(runtime, "command -v getcap") {
		t.Fatal("runtime image must assert getcap is installed")
	}
}

// stage is one build stage of the Containerfile: the name its FROM line gives
// it ("" when the stage is unnamed) and the text from that FROM line to the
// next one.
type stage struct {
	name string
	body string
}

var fromLineRE = regexp.MustCompile(`(?m)^FROM\s+(\S+)(?:\s+[Aa][Ss]\s+(\S+))?\s*$`)

// buildStages splits the Containerfile into its stages, in build order.
func buildStages(t *testing.T, source string) []stage {
	t.Helper()
	matches := fromLineRE.FindAllStringSubmatchIndex(source, -1)
	if len(matches) == 0 {
		t.Fatal("Containerfile has no stages")
	}
	stages := make([]stage, len(matches))
	for i, m := range matches {
		end := len(source)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		name := ""
		if m[4] >= 0 {
			name = source[m[4]:m[5]]
		}
		stages[i] = stage{name: name, body: source[m[0]:end]}
	}
	return stages
}

// stageNamed returns the body of the named stage.
func stageNamed(t *testing.T, source, name string) string {
	t.Helper()
	for _, s := range buildStages(t, source) {
		if s.name == name {
			return s.body
		}
	}
	t.Fatalf("Containerfile has no %q stage", name)
	return ""
}

// lastStage returns the stage a default build (no --target) produces.
func lastStage(t *testing.T, source string) stage {
	t.Helper()
	stages := buildStages(t, source)
	return stages[len(stages)-1]
}

// instructionLines drops the comment lines of a stage body, so a comment that
// names a builder stage is not mistaken for an instruction using it.
func instructionLines(body string) string {
	var out strings.Builder
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		out.WriteString(line)
		out.WriteString("\n")
	}
	return out.String()
}

// TestSharedFedoraBase holds package upgrades in one place: `fedora-base` is the
// only stage that pulls Fedora or upgrades it, and the other Fedora stages start
// from it.
func TestSharedFedoraBase(t *testing.T) {
	source := instructionLines(readFile(t, "Containerfile"))
	pulls := regexp.MustCompile(`(?m)^FROM\s+\S*fedora:.*$`).FindAllString(source, -1)
	if !slices.Equal(pulls, []string{"FROM docker.io/library/fedora:44 AS fedora-base"}) {
		t.Fatalf("only fedora-base may start from a Fedora image, got %q", pulls)
	}
	upgradeRE := regexp.MustCompile(`\bdnf\s+(?:-\S+\s+)*(?:upgrade|update)\b`)
	if count := len(upgradeRE.FindAllString(source, -1)); count != 1 {
		t.Fatalf("expected exactly one dnf upgrade, found %d", count)
	}
	if !upgradeRE.MatchString(stageNamed(t, source, "fedora-base")) {
		t.Fatal("the dnf upgrade must be in fedora-base")
	}
	if !regexp.MustCompile(`(?m)^FROM\s+fedora-base\s+AS\s+mcp-builder\s*$`).MatchString(source) {
		t.Fatal("mcp-builder must be built FROM fedora-base")
	}
}

// TestRuntimeStageLayout pins the two runtime stages: `sandbox` carries
// everything the launcher and its policy need, and `full` — the last stage, and
// so the image a default build produces — adds the MCP and ai-devtools layers
// on top of it. CI builds `sandbox` alone.
func TestRuntimeStageLayout(t *testing.T) {
	source := readFile(t, "Containerfile")
	if !regexp.MustCompile(`(?m)^FROM\s+fedora-base\s+AS\s+sandbox\s*$`).MatchString(source) {
		t.Fatal("the runtime base must be the named stage `sandbox`, built FROM fedora-base")
	}

	full := lastStage(t, source)
	if full.name != "full" {
		t.Fatalf("the last stage must be `full`, got %q", full.name)
	}
	if !regexp.MustCompile(`(?m)^FROM\s+sandbox\s+AS\s+full\s*$`).MatchString(full.body) {
		t.Fatal("the full stage must be built FROM sandbox")
	}

	// ARGs do not carry across stages, so `full` re-declares the username its
	// USER and WORKDIR expand; ENTRYPOINT, CMD, ENV and the labels are
	// inherited and must not be repeated.
	body := instructionLines(full.body)
	argAt := regexp.MustCompile(`(?m)^ARG\s+USERNAME=`).FindStringIndex(body)
	userAt := regexp.MustCompile(`(?m)^USER\s+\$\{USERNAME\}\s*$`).FindStringIndex(body)
	if argAt == nil || userAt == nil || userAt[0] < argAt[0] {
		t.Fatal("the full stage must declare ARG USERNAME before USER ${USERNAME}")
	}
	if !regexp.MustCompile(`(?m)^WORKDIR\s+/home/\$\{USERNAME\}\s*$`).MatchString(body) {
		t.Fatal("the full stage must restore WORKDIR /home/${USERNAME}")
	}
	for _, inherited := range []string{"ENTRYPOINT", "CMD", "ENV", "LABEL"} {
		if regexp.MustCompile(`(?m)^` + inherited + `\b`).MatchString(body) {
			t.Fatalf("the full stage must inherit %s from sandbox, not repeat it", inherited)
		}
	}

	// The layers `full` adds must not widen the setuid policy the sandbox stage
	// enforced, so it re-runs the check against the value sandbox recorded.
	if !strings.Contains(body, `/usr/local/libexec/opencode-setuid-policy "$(cat /etc/opencode-nested-podman)"`) {
		t.Fatal("the full stage must re-run opencode-setuid-policy over the layers it adds")
	}
}

// TestMCPLayersInFullStage holds the MCP servers, their plugins and commands,
// and the ai-devtools plugin in `full`: CI builds `sandbox` alone, so a layer
// that reaches for the Go or Rust builder stage from there would pull those
// compiles back into every CI run.
func TestMCPLayersInFullStage(t *testing.T) {
	source := readFile(t, "Containerfile")
	sandbox := instructionLines(stageNamed(t, source, "sandbox"))
	full := instructionLines(lastStage(t, source).body)

	for _, builder := range []string{"mcp-builder", "aid-builder"} {
		if strings.Contains(sandbox, builder) {
			t.Fatalf("the sandbox stage must not reference %s", builder)
		}
	}

	for _, moved := range []struct{ builder, destination string }{
		{"aid-builder", "/opt/mcp/bin/aid"},
		{"mcp-builder", "/opt/mcp/bin/code-graph-mcp"},
		{"mcp-builder", "/opt/mcp/bin/debug-mcp"},
		{"mcp-builder", "/opt/mcp/bin/search-mcp"},
		{"mcp-builder", "/opt/opencode/plugins/code-graph"},
		{"mcp-builder", "/opt/opencode/plugins/debug"},
		{"mcp-builder", "/opt/opencode/plugins/search"},
		{"aid-builder", "/opt/opencode/plugins/ai-devtools"},
	} {
		pattern := `(?m)^COPY\s+--from=` + regexp.QuoteMeta(moved.builder) + `\s+\S+\s+` +
			regexp.QuoteMeta(moved.destination) + `\s*$`
		if !regexp.MustCompile(pattern).MatchString(full) {
			t.Errorf("the full stage must COPY %s from %s", moved.destination, moved.builder)
		}
	}

	commands := regexp.MustCompile(`(?m)^COPY\s+--from=mcp-builder\s+\S+/commands/\*\.md\s+/opt/opencode/config/opencode/command/\s*$`).
		FindAllString(full, -1)
	if len(commands) != 2 {
		t.Errorf("the full stage must COPY both MCP command sets into /opt/opencode/config/opencode/command/, found %d", len(commands))
	}

	// The binaries are re-chmodded where they land, and the directories the
	// baked config names exist in `sandbox` already.
	if !strings.Contains(full, "chmod 0755 /opt/mcp/bin/*") {
		t.Error("the full stage must make the MCP binaries executable")
	}
	for _, directory := range []string{"/opt/mcp/bin", "/opt/opencode/plugins", "/opt/opencode/config/opencode/command"} {
		if !strings.Contains(sandbox, directory) {
			t.Errorf("the sandbox stage must keep %s, which the baked config names", directory)
		}
	}
}

func TestNestedPodman(t *testing.T) {
	// The nested engine ships by default; the launcher detects it by label and
	// the entrypoint prelude must wrap every command, including the CMD.
	source := readFile(t, "Containerfile")
	runtime := stageNamed(t, source, "sandbox")
	args := groupValues(regexp.MustCompile(`(?m)^ARG\s+NESTED_PODMAN=(\S*)\s*$`).FindAllStringSubmatch(runtime, -1))
	if !slices.Equal(args, []string{"1"}) {
		t.Fatalf("the sandbox stage must declare ARG NESTED_PODMAN=1 exactly once, got %v", args)
	}
	labels := groupValues(regexp.MustCompile(`(?m)^LABEL\s+`+regexp.QuoteMeta(nestedLabel)+`="([^"]*)"\s*$`).FindAllStringSubmatch(runtime, -1))
	if !slices.Equal(labels, []string{"${NESTED_PODMAN}"}) {
		t.Fatalf(`the sandbox stage must LABEL %s="${NESTED_PODMAN}", got %v`, nestedLabel, labels)
	}
	if policy.NestedPodmanLabel != nestedLabel {
		t.Fatalf("launcher NESTED_PODMAN_LABEL must be %q", nestedLabel)
	}
	agentEnvLabels := groupValues(regexp.MustCompile(`(?m)^LABEL\s+`+regexp.QuoteMeta(agentEnvLabel)+`="([^"]*)"\s*$`).FindAllStringSubmatch(runtime, -1))
	if !slices.Equal(agentEnvLabels, []string{"1"}) {
		t.Fatalf(`the sandbox stage must LABEL %s="1", got %v`, agentEnvLabel, agentEnvLabels)
	}
	if policy.AgentEnvLabel != agentEnvLabel {
		t.Fatalf("launcher AGENT_ENV_LABEL must be %q", agentEnvLabel)
	}

	entrypoints := regexp.MustCompile(`(?m)^ENTRYPOINT\s+(.*?)\s*$`).FindAllStringSubmatch(source, -1)
	if len(entrypoints) != 1 {
		t.Fatalf("expected exactly one ENTRYPOINT instruction, found %d", len(entrypoints))
	}
	var parsed any
	if err := json.Unmarshal([]byte(entrypoints[0][1]), &parsed); err != nil {
		t.Fatalf("ENTRYPOINT is not a JSON array: %s", entrypoints[0][1])
	}
	entrypoint, ok := stringSlice(parsed)
	if !ok || !slices.Equal(entrypoint, expectedEntrypoint) {
		t.Fatalf("ENTRYPOINT drifted from %q: %v", expectedEntrypoint, parsed)
	}
	if !regexp.MustCompile(`(?m)^COPY\s+image/opencode-entrypoint\s.*/usr/local/libexec/\s*$`).MatchString(runtime) {
		t.Fatal("the sandbox stage must COPY image/opencode-entrypoint to /usr/local/libexec/")
	}
	if !regexp.MustCompile(`(?m)^COPY\s+image/opencode-entrypoint\s.*opencode-agent-env\s.*/usr/local/libexec/\s*$`).MatchString(runtime) {
		t.Fatal("the sandbox stage must COPY image/opencode-agent-env to /usr/local/libexec/")
	}
	joinedRuntime := joinContinuations(runtime)
	if !regexp.MustCompile(`chmod 0755 [^;\n]*/usr/local/libexec/opencode-agent-env`).MatchString(joinedRuntime) {
		t.Fatal("the agent environment loader must be installed executable")
	}

	// The setuid policy runs in the sandbox stage, again over the layers `full`
	// adds (TestRuntimeStageLayout), and again after the dev image's package
	// installs, so none of them widens it.
	if !strings.Contains(runtime, `/usr/local/libexec/opencode-setuid-policy "${NESTED_PODMAN}"`) {
		t.Fatal("the sandbox stage must run opencode-setuid-policy with NESTED_PODMAN")
	}
	dev := readFile(t, "Containerfile.dev")
	if !strings.Contains(dev, "/usr/local/libexec/opencode-setuid-policy") {
		t.Fatal("Containerfile.dev must re-run opencode-setuid-policy after installing packages")
	}
	// A baked engine address would hijack the nested engine's podman.
	if regexp.MustCompile(`(?m)^\s*(ENV\b.*)?\b(CONTAINER_HOST|DOCKER_HOST)=`).MatchString(dev) {
		t.Fatal("Containerfile.dev must not bake CONTAINER_HOST or DOCKER_HOST")
	}

	// The prelude drops privileges only after the cgroup is delegated, and a
	// non-root start is passed straight through.
	script := readFile(t, "image/opencode-entrypoint")
	passthrough := regexp.MustCompile(`if \[ "\$\(/usr/bin/id -u\)" != 0 \]; then\s+` +
		`PATH=\$saved_path\s+export PATH\s+exec "\$@"\s+fi`)
	if !passthrough.MatchString(script) {
		t.Fatal("entrypoint must restore PATH and exec the command for a non-root start")
	}
	drop := strings.LastIndex(script, "exec /usr/bin/setpriv --reuid")
	if drop == -1 {
		t.Fatal("entrypoint must drop to the image user with setpriv")
	}
	if !strings.Contains(script[drop:], `--inh-caps="$capability_ops" --ambient-caps="$capability_ops"`) {
		t.Fatal("entrypoint must carry the configured capabilities on both sets at the drop")
	}
	if !strings.Contains(script, "capability_ops=-all") {
		t.Fatal("entrypoint must start the capability list from -all")
	}
	if !strings.Contains(script, "OPENCODE_AGENT_CAPABILITIES") {
		t.Fatal("entrypoint must read the launcher's capability list")
	}
	if idx := strings.Index(script, "cgroup.subtree_control"); idx > drop {
		t.Fatal("entrypoint must delegate the cgroup before dropping privileges")
	}

	// The image's setuid/setgid policy is verified at startup, before the drop,
	// and names the same two helpers opencode-setuid-policy leaves in place.
	setuidPolicy := readFile(t, "image/opencode-setuid-policy")
	checkStart := strings.Index(script, "setuid_files=")
	if checkStart == -1 || checkStart > drop {
		t.Fatal("entrypoint must verify the image's setuid policy before the drop")
	}
	check := script[checkStart:]
	if !strings.Contains(check, "unexpected setuid/setgid files") {
		t.Fatal("entrypoint must refuse an image with unexpected setuid/setgid files")
	}
	if !strings.Contains(check, "-perm /6000") {
		t.Fatal("entrypoint must list setuid/setgid files with find -perm /6000")
	}
	for _, helper := range []string{"/usr/bin/newuidmap", "/usr/bin/newgidmap"} {
		if !strings.Contains(check, helper) || !strings.Contains(setuidPolicy, helper) {
			t.Fatalf("the setuid policy check must name %s", helper)
		}
	}
	if !strings.Contains(check, "/usr/sbin/getcap") {
		t.Fatal("entrypoint must check for file capabilities with getcap")
	}
	if !strings.Contains(script, `if [ ! -x /usr/sbin/getcap ]`) {
		t.Fatal("entrypoint must refuse a start when getcap is missing")
	}
	if !strings.Contains(script, `/usr/bin/find / -xdev -type f -perm /111 -exec /usr/sbin/getcap {} +`) {
		t.Fatal("entrypoint must ask getcap about every executable on the root filesystem")
	}
	checkEntrypointCapabilities(t, script)

	// The agent environment file: one fixed path, agreed by the launcher, the
	// prelude and the loader, and never applied by sourcing or eval.
	launcherAgentEnv := policy.AgentEnvTarget
	if launcherAgentEnv != "/run/opencode/agent-env" {
		t.Fatalf("launcher AGENT_ENV_TARGET must be '/run/opencode/agent-env', got %q", launcherAgentEnv)
	}
	agentEnvLine := `(?m)^AGENT_ENV=` + regexp.QuoteMeta(launcherAgentEnv) + `$`
	if !regexp.MustCompile(agentEnvLine).MatchString(script) {
		t.Fatal("the prelude's agent environment path drifted from the launcher's")
	}
	loader := readFile(t, "image/opencode-agent-env")
	if !regexp.MustCompile(agentEnvLine).MatchString(loader) {
		t.Fatal("the agent environment loader's path drifted from the launcher's")
	}
	if regexp.MustCompile(`(?m)^\s*(eval|source|\.)\s`).MatchString(loader) {
		t.Fatal("the agent environment loader must not eval or source the file")
	}
	if !strings.Contains(loader, "read -r -d ''") {
		t.Fatal("the agent environment loader must read NUL-separated entries")
	}
	if !strings.Contains(loader, `export "$entry"`) {
		t.Fatal("the agent environment loader must export each entry literally")
	}
	if !strings.Contains(script, `set -- "$AGENT_ENV_LOADER" "$@"`) {
		t.Fatal("the prelude must route the command through the agent environment loader")
	}
	joined := joinContinuations(script)
	if !regexp.MustCompile(`(?m)exec /usr/bin/setpriv [^\n]*-- "\$@"$`).MatchString(joined) {
		t.Fatal("the prelude must exec the dropped command through setpriv")
	}

	// Command resolution: the script sets its own PATH and calls every external
	// command by absolute path, so a workspace PATH cannot redirect them. The
	// incoming PATH is saved and restored only for the user's command.
	if !regexp.MustCompile(`(?m)^PATH=/usr/sbin:/usr/bin$`).MatchString(script) {
		t.Fatal("entrypoint must set PATH=/usr/sbin:/usr/bin for its own commands")
	}
	if !regexp.MustCompile(`(?m)^saved_path=\$\{?PATH`).MatchString(script) {
		t.Fatal("entrypoint must save the incoming PATH before overriding it")
	}
	if !regexp.MustCompile(`(?m)^PATH=\$saved_path$`).MatchString(script) {
		t.Fatal("entrypoint must restore the incoming PATH for the user's command")
	}
	var code strings.Builder
	for _, line := range strings.Split(script, "\n") {
		if strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "#") {
			continue
		}
		code.WriteString(line)
		code.WriteString("\n")
	}
	for _, command := range []string{"id", "setpriv", "mkdir", "chown", "cat", "grep",
		"getent", "cut", "tty", "find", "sort", "getcap", "tr"} {
		if hasBareCommand(code.String(), command) {
			t.Fatalf("entrypoint invokes %s without an absolute path", command)
		}
	}

	// Cgroup delegation chowns the delegated directory and its three control
	// files, never the recursive tree, per the kernel's cgroup v2 guidance.
	if strings.Contains(joined, "chown -R") {
		t.Fatal("entrypoint must not chown -R the cgroup tree")
	}
	if !strings.Contains(joined, `for delegated in "$cg/agent" "$cg/agent/self"`) {
		t.Fatal("entrypoint must delegate both $cg/agent and $cg/agent/self")
	}
	var delegated []string
	for _, line := range strings.Split(joined, "\n") {
		if strings.Contains(line, "/usr/bin/chown") && strings.Contains(line, "$delegated") {
			delegated = append(delegated, line)
		}
	}
	if len(delegated) == 0 {
		t.Fatal("entrypoint must chown the delegated cgroup and its control files")
	}
	for _, control := range []string{"cgroup.procs", "cgroup.threads", "cgroup.subtree_control"} {
		if !strings.Contains(delegated[0], control) {
			t.Fatalf("entrypoint cgroup delegation must chown %s", control)
		}
	}
}

// joinContinuations replaces backslash-newline plus indentation with a single
// space, so a continued command reads as one line.
func joinContinuations(script string) string {
	return regexp.MustCompile(`\\\n\s*`).ReplaceAllString(script, " ")
}

func checkEntrypointCapabilities(t *testing.T, script string) {
	t.Helper()
	// The prelude applies whatever list it is handed, so it validates each name
	// against its own copy of the allow-list. That copy must be the launcher's
	// list, or a capability the launcher refuses could still be applied by an
	// image ENV.
	match := regexp.MustCompile(`(?m)^ALLOWED_CAPABILITIES="([^"]*)"$`).FindStringSubmatch(script)
	if match == nil {
		t.Fatal(`entrypoint must declare ALLOWED_CAPABILITIES="..."`)
	}
	names := slices.Sorted(slices.Values(strings.Fields(match[1])))
	allowed := slices.Sorted(slices.Values(policy.AllowedCapabilities))
	if !slices.Equal(names, allowed) {
		t.Fatalf("entrypoint ALLOWED_CAPABILITIES drifted from the launcher's:\n  entrypoint: %q\n  launcher:   %q", names, allowed)
	}
}

// hasBareCommand reports whether code names command without an absolute path:
// an occurrence not preceded by a word character, '/', '.' or '-', and not
// followed by a word character, '.' or '-'.
func hasBareCommand(code, command string) bool {
	for offset := 0; ; {
		i := strings.Index(code[offset:], command)
		if i < 0 {
			return false
		}
		i += offset
		before := rune(-1)
		if i > 0 {
			before, _ = utf8.DecodeLastRuneInString(code[:i])
		}
		after := rune(-1)
		if end := i + len(command); end < len(code) {
			after, _ = utf8.DecodeRuneInString(code[end:])
		}
		beforeBad := before != -1 && (isWordRune(before) || before == '/' || before == '.' || before == '-')
		afterBad := after != -1 && (isWordRune(after) || after == '.' || after == '-')
		if !beforeBad && !afterBad {
			return true
		}
		offset = i + 1
	}
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
