package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// realTemp is a symlink-free temporary directory.
func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// Realpath resolves every symlink it can and keeps the rest of the path as
// written: a dangling link resolves to its target, a loop is left at the
// link, and .. is applied after resolving the link before it.
func TestRealpath(t *testing.T) {
	d := realTemp(t)
	mkdir(t, d+"/real/sub")
	symlink(t, d+"/real", d+"/abs")         // absolute link
	symlink(t, "real/sub", d+"/rel")        // relative link
	symlink(t, "../real", d+"/real/sub/up") // relative link with ..
	symlink(t, d+"/nowhere/x", d+"/dangling")
	symlink(t, "loop2", d+"/loop1")
	symlink(t, "loop1", d+"/loop2")
	symlink(t, "self", d+"/self")
	symlink(t, "abs", d+"/chain")

	cases := map[string]string{
		d + "/abs":                    d + "/real",
		d + "/abs/sub":                d + "/real/sub",
		d + "/rel":                    d + "/real/sub",
		d + "/real/sub/up/sub":        d + "/real/real/sub",
		d + "/chain/sub/./up/../real": d + "/real/real",
		d + "/missing/a/../b":         d + "/missing/b",
		d + "/abs/missing/../../x":    d + "/x",
		d + "/dangling":               d + "/nowhere/x",
		d + "/dangling/../y":          d + "/nowhere/y",
		d + "/loop1":                  d + "/loop1",
		d + "/loop1/x":                d + "/loop1/x",
		d + "/self":                   d + "/self",
		d + "//real///sub/":           d + "/real/sub",
		"/":                           "/",
		"/..":                         "/",
		"/../..//abc":                 "/abc",
	}
	for in, want := range cases {
		if got := Realpath(in); got != want {
			t.Errorf("Realpath(%q) = %q, want %q", strings.TrimPrefix(in, d), strings.TrimPrefix(got, d), strings.TrimPrefix(want, d))
		}
	}

	t.Chdir(d + "/abs")
	if got := Realpath("sub/up"); got != d+"/real/real" {
		t.Errorf("relative = %q", got)
	}
	if got := Realpath(""); got != d+"/real" {
		t.Errorf("empty = %q", got)
	}
}

// fakeTool writes an executable shell script into a fresh directory placed
// first on PATH.
func fakeTool(t *testing.T, dir, name, script string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, name), "#!/bin/sh\n"+script, 0o755)
}

func pathWith(t *testing.T, dir string, keep bool) {
	t.Helper()
	if keep {
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	} else {
		t.Setenv("PATH", dir)
	}
}

func TestIDAndGit(t *testing.T) {
	bin := realTemp(t)
	fakeTool(t, bin, "id", `case "$1" in -u) printf ' 4242\r\n';; -un) printf 'tester\n';; *) exit 3;; esac`)
	pathWith(t, bin, true)
	if got, err := ID("-u"); err != nil || got != "4242" {
		t.Errorf("id -u = %q, %v", got, err)
	}
	if got, err := ID("-un"); err != nil || got != "tester" {
		t.Errorf("id -un = %q, %v", got, err)
	}
	if _, err := ID("-x"); err == nil || err.Error() != "unable to run id -x" {
		t.Errorf("id -x: %v", err)
	}

	fakeTool(t, bin, "git", `[ "$1" = -C ] || exit 9; shift 2; [ "$1" = ok ] && { printf 'a\rb\n'; exit 0; }; exit 1`)
	if out, ok := Git("/x", "ok"); !ok || out != "a\nb\n" {
		t.Errorf("git ok = %q %v", out, ok)
	}
	if _, ok := Git("/x", "fail"); ok {
		t.Error("failing git reported success")
	}

	empty := realTemp(t)
	pathWith(t, empty, false)
	if _, err := ID("-u"); err == nil || err.Error() != "id is required (used to identify the host user)" {
		t.Errorf("missing id: %v", err)
	}
}

func TestRequireTools(t *testing.T) {
	bin := realTemp(t)
	pathWith(t, bin, false)
	if _, err := RequireTools(); err == nil || err.Error() != "git is required (install it and retry)" {
		t.Errorf("no tools: %v", err)
	}
	fakeTool(t, bin, "git", "exit 0")
	if _, err := RequireTools(); err == nil || err.Error() != "id is required (install it and retry)" {
		t.Errorf("no id: %v", err)
	}
	fakeTool(t, bin, "id", "exit 0")
	if _, err := RequireTools(); err == nil || err.Error() != "podman is required (install it and retry)" {
		t.Errorf("no podman: %v", err)
	}
	fakeTool(t, bin, "podman", `[ "$1" = image ] && [ "$2" = inspect ] && { printf '%s\n\n' "$4"; exit 0; }; [ "$1" = ok ]`)
	p, err := RequireTools()
	if err != nil || p.Path != bin+"/podman" {
		t.Fatalf("podman = %v, %v", p, err)
	}
	if !p.Quiet("ok") || p.Quiet("no") {
		t.Error("Quiet does not report the exit status")
	}
	if v, ok := p.ImageLabel("img", "io.x"); !ok || v != `{{index .Labels "io.x"}}` {
		t.Errorf("label = %q %v", v, ok)
	}
}

func TestHostSubidCount(t *testing.T) {
	bin := realTemp(t)
	pathWith(t, bin, false)
	files := realTemp(t)
	SubuidFile, SubgidFile = files+"/subuid", files+"/subgid"
	t.Cleanup(func() { SubuidFile, SubgidFile = "/etc/subuid", "/etc/subgid" })

	// No getsubids: the files, matching the user name or the uid.
	writeFile(t, SubuidFile, "tester:100000:65536\n 1000:200000:10 \nother:1:99999\ntester:1:x\ntester:1\n", 0o644)
	writeFile(t, SubgidFile, "tester:100000:5\r\n", 0o644)
	if got := HostSubidCount("tester", "1000", false); got != 65546 {
		t.Errorf("subuid = %d", got)
	}
	if got := HostSubidCount("tester", "1000", true); got != 5 {
		t.Errorf("subgid = %d", got)
	}
	_ = os.Remove(SubgidFile)
	if got := HostSubidCount("tester", "1000", true); got != 0 {
		t.Errorf("missing file = %d", got)
	}

	// getsubids wins over the files when present.
	fakeTool(t, bin, "getsubids", `if [ "$1" = -g ]; then printf '0: %s 1 7\n1: %s 9 x\n' "$2" "$2"; `+
		`else printf '0: %s 524288 65536\n1: %s 1 2 3\n2: %s 1 99999999999999999999\n' "$1" "$1" "$1"; fi`)
	if got := HostSubidCount("tester", "1000", true); got != 7 {
		t.Errorf("getsubids -g = %d", got)
	}
	if got := HostSubidCount("tester", "1000", false); got < 65536 {
		t.Errorf("getsubids saturating sum = %d", got)
	}
	fakeTool(t, bin, "getsubids", "exit 1")
	if got := HostSubidCount("tester", "1000", false); got != 0 {
		t.Errorf("failing getsubids = %d", got)
	}
}

func TestRequireNestedSupport(t *testing.T) {
	bin := realTemp(t)
	pathWith(t, bin, false)
	fakeTool(t, bin, "id", `case "$1" in -u) echo 1000;; -un) echo tester;; esac`)
	fakeTool(t, bin, "getsubids", `n=${FAKE_SUBUID:-65536}; [ "$1" = -g ] && n=${FAKE_SUBGID:-65536}; echo "0: x 1 $n"`)
	fakeTool(t, bin, "podman", `case "$4" in *nested-podman*) echo "${NESTED:-1}";; *agent-env*) echo "${AGENTENV:-1}";; esac`)
	p := &Podman{Path: bin + "/podman"}
	if err := p.RequireNestedSupport("img"); err != nil {
		t.Fatalf("supported host refused: %v", err)
	}
	t.Setenv("FAKE_SUBGID", "100")
	err := p.RequireNestedSupport("img")
	want := `containers "nested" (the default) needs at least 65536 subordinate gids for host user tester, found 100 ` +
		`(see /etc/subgid); the inner engine's id ranges would not fit in the sandbox's user namespace; to proceed, ` +
		`set "containers": false in .opencode-sandbox.json for no engine, or "containers": "host" to mount the host ` +
		`engine socket (which exposes the host engine to the sandbox)`
	if err == nil || err.Error() != want {
		t.Errorf("subgid refusal:\n%v\nwant\n%s", err, want)
	}
	t.Setenv("FAKE_SUBGID", "65536")
	t.Setenv("NESTED", "0")
	if err := p.RequireNestedSupport("img"); err == nil || !strings.Contains(err.Error(), `does not carry io.opencode.nested-podman="1"; rebuild it with NESTED_PODMAN=1`) {
		t.Errorf("nested label refusal: %v", err)
	}
	t.Setenv("NESTED", "1")
	t.Setenv("AGENTENV", "0")
	if err := p.RequireNestedSupport("img"); err == nil || !strings.Contains(err.Error(), `does not carry io.opencode.agent-env="1": the image predates`) {
		t.Errorf("agent-env refusal: %v", err)
	}
}

func TestDiscoverContainerSocket(t *testing.T) {
	runtime := realTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	uid := "999999999" // no /run/user entry
	if _, ok := DiscoverContainerSocket(uid); ok && !hostHasSystemSocket() {
		t.Error("found a socket in an empty runtime dir")
	}
	writeFile(t, runtime+"/docker.sock", "", 0o600) // not a socket
	mkdir(t, runtime+"/podman")
	listener, err := net.Listen("unix", runtime+"/podman/real.sock")
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	defer func() { _ = listener.Close() }()
	symlink(t, "real.sock", runtime+"/podman/podman.sock")
	got, ok := DiscoverContainerSocket(uid)
	if !ok || got != runtime+"/podman/real.sock" {
		t.Errorf("socket = %q %v", got, ok)
	}
	t.Setenv("XDG_RUNTIME_DIR", "relative/dir")
	if got, ok := DiscoverContainerSocket(uid); ok && strings.HasPrefix(got, runtime) {
		t.Error("a relative XDG_RUNTIME_DIR must be ignored")
	}
}

func hostHasSystemSocket() bool {
	for _, p := range []string{"/var/run/docker.sock", "/run/docker.sock"} {
		if info, err := os.Stat(p); err == nil && info.Mode()&os.ModeSocket != 0 {
			return true
		}
	}
	return false
}

func captureStderr(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := ui.Stderr
	ui.Stderr = &buf
	t.Cleanup(func() { ui.Stderr = old })
	return &buf
}

func TestFindGlobalAidConfig(t *testing.T) {
	cfg := realTemp(t)
	stderr := captureStderr(t)
	if _, ok, err := FindGlobalAidConfig(cfg); ok || err != nil {
		t.Fatalf("absent: %v %v", ok, err)
	}
	mkdir(t, cfg+"/opencode2")
	writeFile(t, cfg+"/opencode2/aid.json", "{}", 0o644)
	if _, ok, err := FindGlobalAidConfig(cfg); ok || err != nil {
		t.Fatalf("legacy only: %v %v", ok, err)
	}
	want := "opencode-container: warning: ignoring legacy global aid config " + cfg + "/opencode2/aid.json; move it to " +
		cfg + "/opencode/aid.json\n"
	if stderr.String() != want {
		t.Errorf("legacy warning = %q", stderr.String())
	}

	mkdir(t, cfg+"/real")
	writeFile(t, cfg+"/real/aid.json", "{\"routing\": {}}\n", 0o644)
	mkdir(t, cfg+"/opencode")
	symlink(t, cfg+"/real/aid.json", cfg+"/opencode/aid.json")
	path, ok, err := FindGlobalAidConfig(cfg)
	if err != nil || !ok || path != cfg+"/real/aid.json" {
		t.Errorf("symlinked = %q %v %v", path, ok, err)
	}
	for _, text := range []string{"{ not json\n", "{}\n{}\n", "[]\n", "\xef\xbb\xbf{}", "null\n", "{\"routing\": {}}}\n"} {
		writeFile(t, cfg+"/real/aid.json", text, 0o644)
		if _, _, err := FindGlobalAidConfig(cfg); err == nil || err.Error() != "invalid global aid config: "+cfg+"/opencode/aid.json" {
			t.Errorf("%q: %v", text, err)
		}
	}
	_ = os.Remove(cfg + "/real/aid.json")
	if _, _, err := FindGlobalAidConfig(cfg); err == nil || err.Error() != "global aid config is not a regular file: "+cfg+"/opencode/aid.json" {
		t.Errorf("dangling: %v", err)
	}
}

func TestFindGlobalGitConfig(t *testing.T) {
	home := realTemp(t)
	if _, ok, err := FindGlobalGitConfig(home); ok || err != nil {
		t.Fatalf("absent: %v %v", ok, err)
	}
	mkdir(t, home+"/.gitconfig")
	if _, _, err := FindGlobalGitConfig(home); err == nil || err.Error() != "user-global Git config is not a readable regular file: "+home+"/.gitconfig" {
		t.Errorf("directory: %v", err)
	}
	_ = os.Remove(home + "/.gitconfig")
	writeFile(t, home+"/real", "[user]\n", 0o644)
	symlink(t, "real", home+"/.gitconfig")
	if path, ok, err := FindGlobalGitConfig(home); err != nil || !ok || path != home+"/real" {
		t.Errorf("symlinked = %q %v %v", path, ok, err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(home+"/real", 0); err != nil {
			t.Fatal(err)
		}
		if _, _, err := FindGlobalGitConfig(home); err == nil {
			t.Error("unreadable gitconfig accepted")
		}
	}
}

func TestFindLocalProviders(t *testing.T) {
	cfg := realTemp(t)
	if lp, err := FindLocalProviders(cfg); lp != nil || err != nil {
		t.Fatalf("absent: %v %v", lp, err)
	}
	mkdir(t, cfg+"/opencode2")
	path := cfg + "/opencode2/local-providers.json"
	good := `{"provider":{"l":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://h/v1"},"models":{"m":{}}}}}`
	writeFile(t, path, good, 0o644)
	lp, err := FindLocalProviders(cfg)
	sum := sha256.Sum256([]byte(good))
	if err != nil || lp.Path != path || lp.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("valid = %+v %v", lp, err)
	}
	writeFile(t, path, `{"provider":{"l":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x","apiKey":"k"},"models":{"m":{}}}}}`, 0o644)
	if _, err := FindLocalProviders(cfg); err == nil || err.Error() != "invalid local provider catalog: "+path {
		t.Errorf("credential key: %v", err)
	}
	for _, text := range []string{"{}{}", good + "}", "null"} {
		writeFile(t, path, text, 0o644)
		if _, err := FindLocalProviders(cfg); err == nil || err.Error() != "invalid local provider catalog: "+path {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestHostStateRoots(t *testing.T) {
	home := realTemp(t)
	mkdir(t, home+"/elsewhere")
	symlink(t, home+"/elsewhere", home+"/.claude")
	roots := HostStateRoots(Dirs{Home: home, ConfigHome: home + "/c", DataHome: home + "/d", StateHome: home + "/s", CacheHome: home + "/k"})
	want := []string{home + "/c/opencode", home + "/d/opencode", home + "/s/opencode", home + "/k/opencode",
		home + "/.agents", home + "/elsewhere", home + "/.mcp"}
	if strings.Join(roots, "|") != strings.Join(want, "|") {
		t.Errorf("roots = %v", roots)
	}
}

func TestXDGPath(t *testing.T) {
	t.Setenv("XDG_TEST_X", "")
	if XDGPath("XDG_TEST_X", "/d") != "/d" {
		t.Error("empty must fall back")
	}
	t.Setenv("XDG_TEST_X", "rel")
	if XDGPath("XDG_TEST_X", "/d") != "rel" {
		t.Error("set value must win")
	}
}
