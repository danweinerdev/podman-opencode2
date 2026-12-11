package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNestedAgentEnvironment ports _nested_agent_environment.
func TestNestedAgentEnvironment(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("agent-environment")
	runtime := s.mkdir("agent-environment-runtime")
	tricky := "spaces = and\nnewlines\tand $(no expansion) `either`"
	// A literal $ is written $$ in the config; expansion turns it back.
	trickyConfig := strings.ReplaceAll(tricky, "$", "$$")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image":      "opencode2:test",
		"containers": "nested",
		"command":    []any{"/bin/true"},
		"env": map[string]any{
			"pass": []any{"AGENT_ENV_PASSED"},
			"set":  map[string]any{"TRICKY": trickyConfig},
		},
	})
	s.forgetAgentEnv()
	s.ok(workspace, nil, opts{env: map[string]string{
		"XDG_RUNTIME_DIR":  runtime,
		"AGENT_ENV_PASSED": "passed = value with spaces",
	}})
	argv := s.argv()
	// Not as process environment: neither names nor values reach argv.
	s.noSubstring(argv, "TRICKY", "argv")
	s.noLine(argv, "AGENT_ENV_PASSED", "argv")
	s.noSubstring(argv, "passed = value with spaces", "argv")
	s.noLine(argv, "AGENT_ENV_PASSED=passed = value with spaces", "argv")

	// The mount is read-only, at the fixed path, and its source lives
	// outside the workspace in a launcher-owned private directory.
	found := false
	for index := 0; index+1 < len(argv); index++ {
		if argv[index] == "-v" && strings.HasSuffix(argv[index+1], ":/run/opencode/agent-env:ro") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("nested argv lacks the read-only agent environment mount:\n%s", strings.Join(argv, "\n"))
	}
	source := s.agentEnvSource()
	if pathUnder(source, workspace) {
		t.Fatalf("agent environment file lives in the workspace: %s", source)
	}
	if !pathUnder(source, runtime) {
		t.Fatalf("agent environment file is not under XDG_RUNTIME_DIR: %s", source)
	}
	if mode := s.agentEnvMode(); mode != "0o600" {
		t.Fatalf("agent environment file mode is not 0600: %s", mode)
	}

	// NUL separation round-trips spaces, `=` and newlines unchanged.
	payload := s.agentEnv()
	if len(payload) == 0 || payload[len(payload)-1] != 0 {
		t.Fatalf("agent environment file does not end with NUL: %q", payload)
	}
	entries := strings.Split(string(payload[:len(payload)-1]), "\x00")
	expected := []string{
		"AGENT_ENV_PASSED=passed = value with spaces",
		"TRICKY=" + tricky,
	}
	if !sameStrings(sortedStrings(entries), sortedStrings(expected)) {
		t.Fatalf("agent environment file round-trip differs: %q", entries)
	}

	// Removed once the run finishes, with its private directory.
	if exists(source) {
		t.Fatalf("agent environment file survived the run: %s", source)
	}
	if exists(filepath.Dir(source)) {
		t.Fatalf("agent environment directory survived the run: %s", filepath.Dir(source))
	}

	// The prelude's own fixed variables and the launcher settings still
	// travel as `-e`; only project-supplied values moved.
	s.hasLine(argv, "XDG_DATA_HOME=/var/lib/opencode-data", "argv")
	s.hasLine(argv, "OPENCODE_DATA_MOUNT=/var/lib/opencode-data", "argv")

	// Off mode keeps the old argv: no file, and the same `-e` entries.
	s.forgetAgentEnv()
	s.setConfig(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{"containers": false})
	s.ok(workspace, nil, opts{env: map[string]string{"AGENT_ENV_PASSED": "passed = value with spaces"}})
	argv = s.argv()
	s.hasSubstring(argv, "TRICKY=spaces = and", "argv")
	s.hasLine(argv, "AGENT_ENV_PASSED", "argv")
	s.noSubstring(argv, ":/run/opencode/agent-env:ro", "argv")
	if exists(s.agentEnvLog) {
		t.Fatal("off mode wrote an agent environment file")
	}
}

// TestCapabilityPolicy ports _capability_policy.
func TestCapabilityPolicy(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("capability-policy")
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	base := map[string]any{"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"}}
	withCaps := func(caps []any) map[string]any {
		document := map[string]any{}
		for key, value := range base {
			document[key] = value
		}
		document["capabilities"] = caps
		return document
	}
	s.writeJSON(cfg, withCaps([]any{}))
	s.ok(workspace, nil, opts{})
	s.noLine(s.argv(), "--cap-add", "argv")

	allowed := []any{"NET_RAW", "CAP_NET_BIND_SERVICE", "net_admin", "NET_BROADCAST",
		"sys_nice", "IPC_LOCK", "SYS_RESOURCE"}
	normalized := []string{"NET_RAW", "NET_BIND_SERVICE", "NET_ADMIN", "NET_BROADCAST",
		"SYS_NICE", "IPC_LOCK", "SYS_RESOURCE"}
	s.writeJSON(cfg, withCaps(allowed))
	s.ok(workspace, nil, opts{})
	argv := s.argv()
	for _, capability := range normalized {
		s.hasLine(argv, capability, "argv")
	}
	if got := s.count(argv, "--cap-add"); got != len(normalized) {
		t.Fatalf("off mode passed %d capabilities, want %d", got, len(normalized))
	}
	s.noSubstring(argv, "OPENCODE_AGENT_CAPABILITIES", "argv")

	// Nested mode carries exactly that set through the drop: Podman's own
	// SYS_ADMIN plus the configured ones, named for the prelude.
	runtime := s.mkdir("capability-policy-runtime")
	s.writeJSON(cfg, map[string]any{
		"image": "opencode2:test", "containers": "nested", "command": []any{"/bin/true"},
		"capabilities": []any{"NET_RAW", "cap_net_bind_service"},
	})
	s.ok(workspace, nil, opts{env: map[string]string{"XDG_RUNTIME_DIR": runtime}})
	argv = s.argv()
	s.hasPairRequired(argv, "--cap-add", "NET_RAW", "")
	s.hasPairRequired(argv, "--cap-add", "NET_BIND_SERVICE", "")
	s.hasLine(argv, "OPENCODE_AGENT_CAPABILITIES=NET_RAW,NET_BIND_SERVICE", "argv")
	if got := s.count(argv, "--cap-add"); got != 3 {
		t.Fatalf("nested mode added %d capabilities, not SYS_ADMIN and the configured set", got)
	}

	// Refusals name the capability and the rule it breaks.
	refusals := []struct {
		capability string
		needles    []string
	}{
		{"SYS_PTRACE", []string{"SYS_PTRACE", "is not allowed", "processes"}},
		{"cap_sys_admin", []string{"SYS_ADMIN", "is not allowed", "namespaces"}},
		{"CHOWN", []string{"CHOWN", "is not allowed", "file"}},
		{"AUDIT_WRITE", []string{"AUDIT_WRITE", "is not allowed", "audit log"}},
		{"SETUID", []string{"SETUID", "is not allowed", "uid"}},
		{"NOT_A_CAPABILITY", []string{"unknown capability", "NOT_A_CAPABILITY"}},
	}
	for _, refusal := range refusals {
		s.writeJSON(cfg, withCaps([]any{refusal.capability}))
		_ = os.Remove(s.argvLog)
		s.fails(workspace, "accepted capability "+refusal.capability, nil, opts{}, refusal.needles...)
		if exists(s.argvLog) {
			t.Fatalf("podman run ran with capability %s", refusal.capability)
		}
	}
}

// TestBashReadonlyEnvNames ports _bash_readonly_env_names.
func TestBashReadonlyEnvNames(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("bash-readonly-env")
	runtime := s.mkdir("bash-readonly-env-runtime")
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	names := []string{"SHELLOPTS", "BASHOPTS", "UID", "EUID", "PPID", "BASH_VERSINFO"}
	for _, mode := range []any{false, "nested"} {
		for _, name := range names {
			documents := []map[string]any{
				{"env": map[string]any{"set": map[string]any{name: "value"}}},
				{"env": map[string]any{"pass": []any{name}}},
			}
			for _, document := range documents {
				full := map[string]any{
					"image": "opencode2:test", "containers": mode, "command": []any{"/bin/true"},
				}
				for key, value := range document {
					full[key] = value
				}
				s.writeJSON(cfg, full)
				_ = os.Remove(s.argvLog)
				s.fails(workspace, fmt.Sprintf("containers %#v accepted the bash readonly name %s", mode, name),
					nil, opts{env: map[string]string{"XDG_RUNTIME_DIR": runtime}},
					name, "readonly", "bash")
				if exists(s.argvLog) {
					t.Fatalf("containers %#v reached podman with %s", mode, name)
				}
			}
		}
	}
}

// TestNonUTF8EnvPass ports _non_utf8_env_pass.
func TestNonUTF8EnvPass(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("non-utf8-env")
	runtime := s.mkdir("non-utf8-env-runtime")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": "nested", "command": []any{"/bin/true"},
		"env": map[string]any{"pass": []any{"NON_UTF8"}},
	})
	s.forgetAgentEnv()
	s.ok(workspace, nil, opts{env: map[string]string{
		"XDG_RUNTIME_DIR": runtime,
		"NON_UTF8":        "caf\xff",
	}})
	entries := strings.Split(string(s.agentEnv()), "\x00")
	entries = entries[:len(entries)-1]
	if !sameStrings(entries, []string{"NON_UTF8=caf\xff"}) {
		t.Fatalf("the agent environment file mangled a non-UTF-8 value: %q", entries)
	}
	source := s.agentEnvSource()
	if exists(source) || exists(filepath.Dir(source)) {
		t.Fatalf("the agent environment file or its directory survived: %s", source)
	}
	leftovers, err := os.ReadDir(runtime)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("the launcher left files behind in XDG_RUNTIME_DIR: %v", leftovers)
	}
}

// TestGitCommonDirSystemPath ports _git_common_dir_system_path.
func TestGitCommonDirSystemPath(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("git-common-system")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"},
	})
	for _, common := range []string{"/usr/libexec", "/usr/share"} {
		_ = os.Remove(s.argvLog)
		s.fails(workspace, "launcher accepted a git common directory at "+common, nil,
			opts{env: map[string]string{"FAKE_GIT_COMMON_DIR": common}},
			"git metadata directory", "shadows a container system path")
		if exists(s.argvLog) {
			t.Fatalf("podman run ran with a git common directory at %s", common)
		}
	}
}

// TestContainersNoSocket ports _containers_no_socket.
func TestContainersNoSocket(t *testing.T) {
	for _, candidate := range []string{"/var/run/docker.sock", "/run/docker.sock"} {
		if info, err := os.Stat(candidate); err == nil && info.Mode()&os.ModeSocket != 0 {
			t.Skipf("host has an accessible docker socket at %s", candidate)
		}
	}
	s := newSuite(t)
	workspace := s.mkdir("containers-missing")
	runtime := s.mkdir("empty-runtime")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{"containers": "host"})
	s.fails(workspace, `launcher accepted containers "host" without an accessible socket`, nil,
		opts{env: map[string]string{"XDG_RUNTIME_DIR": runtime, "FAKE_UID": "424242"}},
		"socket", "Podman", "Docker")
}
