package run

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// launch returns a Launch for config text, rooted in a fresh workspace, with
// the engine off unless the config says otherwise.
func launch(t *testing.T, text string) *Launch {
	t.Helper()
	root := realTemp(t)
	cfg, err := config.Parse([]byte(text), root+"/.opencode-sandbox.json")
	if err != nil {
		t.Fatal(err)
	}
	return &Launch{Cfg: cfg, InvocationRoot: root, Mode: cfg.ContainersMode(), HostState: []string{"/nonexistent-state"}}
}

// parseRefusal asserts the typed decoding refuses text with the message.
func parseRefusal(t *testing.T, text, want string) {
	t.Helper()
	if _, err := config.Parse([]byte(text), "/w/.opencode-sandbox.json"); err == nil || err.Error() != want {
		t.Errorf("Parse(%s) = %v, want %s", text, err, want)
	}
}

func TestResolveWorkspace(t *testing.T) {
	l := launch(t, `{}`)
	if err := l.ResolveWorkspace(); err != nil || l.Workspace != l.InvocationRoot || len(l.ProjectKey) != 16 {
		t.Fatalf("default workspace: %q %q %v", l.Workspace, l.ProjectKey, err)
	}
	if err := l.ResolveWorkdir(); err != nil || l.Workdir != l.Workspace {
		t.Fatalf("default workdir: %q %v", l.Workdir, err)
	}
	cases := map[string]string{
		`{"workspace": "missing"}`:                   "workspace does not exist: ROOT/missing",
		`{"workspace": "/usr"}`:                      "workspace /usr shadows a container system path",
		`{"workspace": "/proc"}`:                     "workspace /proc shadows a container system path",
		`{"workspace": "/"}`:                         "workspace / overlaps host OpenCode/.agents/.claude/.mcp state",
		`{"workspace": "/opt", "containers": false}`: "workspace /opt shadows a baked config/plugin path",
	}
	for text, want := range cases {
		l := launch(t, text)
		want = strings.ReplaceAll(want, "ROOT", l.InvocationRoot)
		if err := l.ResolveWorkspace(); errText(err) != want {
			t.Errorf("%s: %v, want %s", text, err, want)
		}
	}
	parseRefusal(t, `{"workspace": 1}`, "workspace must be a string")
	l = launch(t, `{}`)
	l.HostState = []string{l.InvocationRoot + "/inner"}
	if err := l.ResolveWorkspace(); errText(err) != "workspace "+l.InvocationRoot+" overlaps host OpenCode/.agents/.claude/.mcp state" {
		t.Errorf("host state: %v", err)
	}
	l = launch(t, `{}`)
	l.GlobalAid = l.InvocationRoot + "/aid.json"
	if err := l.ResolveWorkspace(); errText(err) != "workspace "+l.InvocationRoot+" overlaps the user-global aid config" {
		t.Errorf("aid: %v", err)
	}

	for text, want := range map[string]string{
		`{"workdir": "sub/.."}`: "",
		`{"workdir": "../"}`:    "workdir PARENT must stay within workspace ROOT",
		`{"workdir": "/tmp"}`:   "workdir /tmp must stay within workspace ROOT",
		`{"workdir": "a/b/c"}`:  "",
	} {
		l := launch(t, text)
		if err := l.ResolveWorkspace(); err != nil {
			t.Fatal(err)
		}
		want = strings.ReplaceAll(strings.ReplaceAll(want, "PARENT", filepath.Dir(l.InvocationRoot)), "ROOT", l.InvocationRoot)
		if err := l.ResolveWorkdir(); errText(err) != want && (want != "" || err != nil) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
	parseRefusal(t, `{"workdir": ["x"]}`, "workdir must be a string")
}

func resolved(t *testing.T, text string) *Launch {
	t.Helper()
	l := launch(t, text)
	if err := l.ResolveWorkspace(); err != nil {
		t.Fatal(err)
	}
	if err := l.ResolveWorkdir(); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestMounts(t *testing.T) {
	outside := realTemp(t)
	if err := os.Mkdir(outside+"/src", 0o755); err != nil {
		t.Fatal(err)
	}
	l := resolved(t, `{"containers": false, "mounts": [
		{"source": "`+outside+`/src", "target": "/mnt/a", "read_only": true},
		{"source": "`+outside+`/src", "target": "/mnt/b"},
		{"source": "`+outside+`/new/deep", "target": "/mnt/d", "create": true}]}`)
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	if err := l.mounts(); err != nil {
		t.Fatal(err)
	}
	want := []string{"-v", outside + "/src:/mnt/a:ro", "-v", outside + "/src:/mnt/b",
		"-v", outside + "/new/deep:/mnt/d"}
	if !reflect.DeepEqual(l.Flags, want) {
		t.Errorf("flags = %q", l.Flags)
	}
	if info, err := os.Stat(outside + "/new/deep"); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("created source: %v %v", info, err)
	}

	refusals := map[string]string{
		`[{"source": "SRC", "target": "/usr/x", "create": true}]`: "mount target /usr/x shadows a container system path",
		`[{"source": "SRC", "target": "/mnt/../etc/opencode"}]`:   "mount target /etc/opencode shadows a baked config/plugin path",
		`[{"source": "SRC", "target": "/var/run/x"}]`:             "mount target /var/run/x shadows a container system path",
		`[{"source": "SRC", "target": "relative"}]`:               "mount target must be absolute: relative",
		`[{"source": "missing", "create": null}]`:                 "mount source does not exist: missing",
		`[{"target": "/mnt"}]`:                                    `mount entry missing "source"`,
	}
	for mounts, want := range refusals {
		l := resolved(t, `{"containers": false, "mounts": `+strings.ReplaceAll(mounts, "SRC", outside+"/src")+`}`)
		if err := l.mounts(); errText(err) != want {
			t.Errorf("%s: %v, want %s", mounts, err, want)
		}
	}
	// A null read_only keeps the default of read-write.
	l = resolved(t, `{"containers": false, "mounts": [{"source": "`+outside+`/src", "read_only": null, "target": "/mnt/null"}]}`)
	if err := l.mounts(); err != nil {
		t.Fatalf("null read_only: %v", err)
	}
	if !reflect.DeepEqual(l.Flags, []string{"-v", outside + "/src:/mnt/null"}) {
		t.Errorf("null read_only flags = %q", l.Flags)
	}
	// A refused created mount leaves the host untouched.
	l = resolved(t, `{"containers": false, "mounts": [{"source": "`+outside+`/never", "target": "/usr", "create": true}]}`)
	if err := l.mounts(); err == nil {
		t.Fatal("refusal expected")
	}
	if _, err := os.Stat(outside + "/never"); err == nil {
		t.Error("a refused mount created its source")
	}
	// Mode-specific targets.
	l = resolved(t, `{"containers": "host", "mounts": [{"source": "`+outside+`/src", "target": "/run/opencode-container-engine.sock"}]}`)
	if err := l.mounts(); errText(err) != "mount target /run/opencode-container-engine.sock shadows the managed container-engine socket" {
		t.Errorf("host socket: %v", err)
	}
	l = resolved(t, `{"mounts": [{"source": "`+outside+`/src", "target": "/var/lib/opencode-containers"}]}`)
	if err := l.mounts(); errText(err) != "mount target /var/lib/opencode-containers shadows the nested engine's storage volume" {
		t.Errorf("nested storage: %v", err)
	}
}

func TestTypedMountRefusals(t *testing.T) {
	for _, doc := range []struct{ text, want string }{
		{`{"mounts": [{"target": true}]}`, "mounts.target must be a string"},
		{`{"mounts": [{"create": "yes"}]}`, "mounts.create must be a boolean"},
		{`{"mounts": [{"create": 1}]}`, "mounts.create must be a boolean"},
		{`{"mounts": [{"read_only": "true"}]}`, "mounts.read_only must be a boolean"},
		{`{"mounts": [{"source": 5}]}`, "mounts.source must be a string"},
		{`{"mounts": ["x"]}`, "mount entries must be objects"},
		{`{"mounts": {}}`, "mounts must be an array"},
		{`{"mounts": 1}`, "mounts must be an array"},
	} {
		parseRefusal(t, doc.text, doc.want)
	}
}

// TestEnvSetAndArgMapsAreMaps asserts env.set and build.args decode to maps.
func TestEnvSetAndArgMapsAreMaps(t *testing.T) {
	parseRefusal(t, `{"env": {"set": []}}`, "env.set must be an object")
	parseRefusal(t, `{"env": {"set": {"A": 1}}}`, "env.set.A must be a string")
	parseRefusal(t, `{"build": {"args": {"Z": 1}}}`, "build.args.Z must be a string")
	parseRefusal(t, `{"build": {"args": []}}`, "build.args must be an object")
	cfg, err := config.Parse([]byte(`{"build": {"args": {"Z": "1", "A": "2"}}}`), "/w/.opencode-sandbox.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Build == nil || cfg.Build.Args["A"] != "2" || cfg.Build.Args["Z"] != "1" {
		t.Errorf("build.args = %#v", cfg.Build)
	}
}

func TestEnvironment(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("PASSED", "secret value")
	l := resolved(t, `{"containers": false, "env": {"pass": ["PASSED", "UNSET_VAR_X"],
		"set": {"TZ": "UTC", "PASSED": "literal", "OPENAI_API_KEY": "lit"}}}`)
	if err := l.environment(); err != nil {
		t.Fatal(err)
	}
	// OPENAI_API_KEY keeps its first (host) position; the later literal wins.
	want := []string{"-e", "OPENAI_API_KEY=lit", "-e", "PASSED=literal", "-e", "TZ=UTC"}
	if !reflect.DeepEqual(l.Flags, want) {
		t.Errorf("flags = %q", l.Flags)
	}

	l = resolved(t, `{"containers": "host", "env": {"set": {"DOCKER_HOST": "x"}}}`)
	if err := l.environment(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(l.Flags, " ") != "-e OPENAI_API_KEY -e DOCKER_HOST=unix:///run/opencode-container-engine.sock -e CONTAINER_HOST=unix:///run/opencode-container-engine.sock" {
		t.Errorf("host flags = %q", l.Flags)
	}

	runtimeRefusals := map[string]string{
		`{"env": {"pass": ["HOME"]}}`:           "reserved environment variable in env.pass: HOME",
		`{"env": {"pass": ["EUID"]}}`:           "environment variable EUID is readonly in the image's bash and cannot be set for the agent",
		`{"env": {"set": {"OPENCODE_X": "1"}}}`: "reserved environment variable: OPENCODE_X",
		`{"env": {"set": {"1A": "1"}}}`:         "invalid environment variable name: 1A",
		`{"provider_secrets": ["nope"]}`:        "unknown provider_secrets entry: nope",
	}
	for text, want := range runtimeRefusals {
		l := resolved(t, text)
		if err := l.environment(); errText(err) != want {
			t.Errorf("%s: %v, want %s", text, err, want)
		}
	}
	parseRefusal(t, `{"env": []}`, "env must be an object")
	parseRefusal(t, `{"env": {"pass": {}}}`, "env.pass must be an array")
	parseRefusal(t, `{"env": {"pass": [1]}}`, "env.pass entries must be strings")
	parseRefusal(t, `{"provider_secrets": "x"}`, "provider_secrets must be an array")
	parseRefusal(t, `{"provider_secrets": [true]}`, "provider_secrets entries must be strings")
}

func TestAgentEnvFile(t *testing.T) {
	runtime := realTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	t.Setenv("OPENAI_API_KEY", "k\nv")
	l := resolved(t, `{"env": {"set": {"B": "1=2 3", "A": ""}}}`)
	if err := l.environment(); err != nil {
		t.Fatal(err)
	}
	if len(l.Flags) != 2 || l.Flags[0] != "-v" || !strings.HasSuffix(l.Flags[1], ":/run/opencode/agent-env:ro") {
		t.Fatalf("flags = %q", l.Flags)
	}
	path := strings.TrimSuffix(l.Flags[1], ":/run/opencode/agent-env:ro")
	if filepath.Dir(filepath.Dir(path)) != runtime || !strings.HasPrefix(filepath.Base(filepath.Dir(path)), "opencode-container.") {
		t.Errorf("file location %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "OPENAI_API_KEY=k\nv\x00A=\x00B=1=2 3\x00" {
		t.Errorf("payload = %q %v", data, err)
	}
	fileInfo, _ := os.Stat(path)
	dirInfo, _ := os.Stat(filepath.Dir(path))
	if fileInfo.Mode().Perm() != 0o600 || dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("modes %v %v", fileInfo.Mode().Perm(), dirInfo.Mode().Perm())
	}
	ui.RunCleanups()
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("agent-env directory survived cleanup: %v", err)
	}

	// No variables: no file, and nested mode passes nothing with -e.
	if err := os.Unsetenv("OPENAI_API_KEY"); err != nil {
		t.Fatal(err)
	}
	l = resolved(t, `{}`)
	if err := l.environment(); err != nil || len(l.Flags) != 0 {
		t.Errorf("empty nested env: %q %v", l.Flags, err)
	}
}

func TestCapabilitiesAndRuntimeArgs(t *testing.T) {
	l := resolved(t, `{"capabilities": ["net_raw", "", "CAP_IPC_LOCK"], "runtime_args": ["--ulimit=nofile=5", ""]}`)
	if err := l.capabilities(); err != nil {
		t.Fatal(err)
	}
	if err := l.runtimeArgs(); err != nil {
		t.Fatal(err)
	}
	want := "--cap-add NET_RAW --cap-add IPC_LOCK -e OPENCODE_AGENT_CAPABILITIES=NET_RAW,IPC_LOCK --ulimit=nofile=5"
	if strings.Join(l.Flags, " ") != want {
		t.Errorf("flags = %q", l.Flags)
	}
	l = resolved(t, `{"containers": false}`)
	if err := l.capabilities(); err != nil || len(l.Flags) != 0 {
		t.Errorf("off mode passes no capability list: %q", l.Flags)
	}
	for text, want := range map[string]string{
		`{"capabilities": ["sys_admin"]}`:    "capabilities: SYS_ADMIN is not allowed: it can administer namespaces, mounts and host kernel state",
		`{"runtime_args": ["--privileged"]}`: "runtime_args entry is not allowed: --privileged",
	} {
		l := resolved(t, text)
		err := l.capabilities()
		if err == nil {
			err = l.runtimeArgs()
		}
		if errText(err) != want {
			t.Errorf("%s: %v", text, err)
		}
	}
	parseRefusal(t, `{"capabilities": "x"}`, "capabilities must be an array")
	parseRefusal(t, `{"capabilities": [1]}`, "capabilities entries must be strings")
	parseRefusal(t, `{"runtime_args": [1]}`, "runtime_args entries must be strings")
}

func TestPersistence(t *testing.T) {
	l := resolved(t, `{"containers": false}`)
	if err := l.persistence(); err != nil {
		t.Fatal(err)
	}
	want := "-v opencode2-data-" + l.ProjectKey + ":/var/lib/opencode-data:U -e XDG_DATA_HOME=/var/lib/opencode-data " +
		"-e XDG_STATE_HOME=/var/lib/opencode-data/state -e OPENCODE_DATA_MOUNT=/var/lib/opencode-data " +
		"-e OPENCODE_DATA_VOLUME=opencode2-data-" + l.ProjectKey
	if strings.Join(l.Flags, " ") != want {
		t.Errorf("flags = %q", l.Flags)
	}
	l = resolved(t, `{"persistence": {"data_volume": "v1"}}`)
	if err := l.persistence(); err != nil || l.Flags[1] != "v1:/var/lib/opencode-data" {
		t.Errorf("nested mount must not use :U: %q %v", l.Flags, err)
	}
	l = resolved(t, `{"persistence": {"data_volume": ""}}`)
	if err := l.persistence(); err != nil || len(l.Flags) != 0 {
		t.Errorf("empty volume: %q %v", l.Flags, err)
	}
	// A null seed_credentials takes its default of false.
	l = resolved(t, `{"persistence": {"data_volume": "v", "seed_credentials": null}}`)
	if err := l.persistence(); err != nil || l.seed {
		t.Errorf("null seed_credentials: %q %v", l.Flags, err)
	}
	l = resolved(t, `{"persistence": {"data_volume": "a b"}}`)
	if err := l.persistence(); errText(err) != "invalid persistence.data_volume: a b" {
		t.Errorf("%s: %v", "a b", err)
	}
	parseRefusal(t, `{"persistence": {"data_volume": []}}`, "persistence.data_volume must be a string")
	parseRefusal(t, `{"persistence": {"seed_credentials": "true"}}`, "persistence.seed_credentials must be a boolean")
	parseRefusal(t, `{"persistence": 1}`, "persistence must be an object")
}

func TestCommand(t *testing.T) {
	cases := []struct {
		text string
		cmd  cli.Command
		want []string
	}{
		{`{}`, cli.Command{Subcommand: cli.Run}, []string{"opencode2", "--standalone"}},
		{`{"command": []}`, cli.Command{Subcommand: cli.Run}, []string{"opencode2", "--standalone"}},
		{`{"command": ["a", "b"]}`, cli.Command{Subcommand: cli.Run}, []string{"a", "b"}},
		{`{"command": ["a"]}`, cli.Command{Subcommand: cli.Run, CommandArgs: []string{"--", "--", "x"}}, []string{"--", "--", "x"}},
		{`{"command": ["a"]}`, cli.Command{Subcommand: cli.Shell}, []string{"bash", "-l"}},
	}
	for _, c := range cases {
		l := launch(t, c.text)
		cmd := c.cmd
		got, err := l.command(&cmd)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %+v: %q %v", c.text, c.cmd, got, err)
		}
	}
	parseRefusal(t, `{"command": "x"}`, "command must be an array")
	parseRefusal(t, `{"command": ["a", 1]}`, "command entries must be strings")
	parseRefusal(t, `{"command": {}}`, "command must be an array")
	parseRefusal(t, `{"command": false}`, "command must be an array")
}

func TestFirstLineAndPayload(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "\n  \nfirst \nsecond": "first", "a\r\nb": "a",
		"auth: boom\nmore": "auth: boom",
	} {
		if got := FirstLine([]byte(in)); got != want {
			t.Errorf("FirstLine(%q) = %q", in, got)
		}
	}
	got := AgentEnvPayload([]string{"B", "A"}, map[string]string{"A": "1", "B": "x\x01y"})
	if string(got) != "B=x\x01y\x00A=1\x00" {
		t.Errorf("payload = %q", got)
	}
}

func TestExecuteExitMapping(t *testing.T) {
	dir := realTemp(t)
	script := "#!/bin/sh\n[ \"$1\" = run ] || exit 99\nshift\nfor a; do last=$a; done\ncase \"$last\" in kill) kill -TERM $$;; *) exit \"$last\";; esac\n"
	if err := os.WriteFile(dir+"/podman", []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	l := &Launch{Podman: &host.Podman{Path: dir + "/podman"}, Image: "img"}
	if code := l.Execute([]string{"0"}); code != 0 {
		t.Errorf("exit 0 -> %d", code)
	}
	if code := l.Execute([]string{"42"}); code != 42 {
		t.Errorf("exit 42 -> %d", code)
	}
	if code := l.Execute([]string{"kill"}); code != 128+15 {
		t.Errorf("SIGTERM -> %d", code)
	}
}
