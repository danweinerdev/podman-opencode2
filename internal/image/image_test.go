package image

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

func parse(t *testing.T, text string) *config.Config {
	t.Helper()
	cfg, err := config.Parse([]byte(text), "/w/.opencode-sandbox.json")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func TestConfigured(t *testing.T) {
	for text, want := range map[string]string{
		`{}`:               "opencode2:latest",
		`{"image": null}`:  "opencode2:latest",
		`{"image": "x:1"}`: "x:1",
		`{"image": ""}`:    "",
	} {
		if got := Configured(parse(t, text)); got != want {
			t.Errorf("%s: %q", text, got)
		}
	}
	if _, err := config.Parse([]byte(`{"image": 1}`), "/w/.opencode-sandbox.json"); err == nil || err.Error() != "image must be a string" {
		t.Errorf("non-string image: %v", err)
	}
}

func TestParseBuild(t *testing.T) {
	cases := []struct {
		text, containerfile, context string
		configured                   bool
	}{
		{`{}`, "/r/Containerfile", "/r/.", false},
		{`{"build": null}`, "/r/Containerfile", "/r/.", false},
		{`{"build": {}}`, "/r/Containerfile", "/r/.", true},
		{`{"build": {"containerfile": "img/Containerfile"}}`, "/r/img/Containerfile", "/r/img", true},
		{`{"build": {"containerfile": "/abs/C", "context": ""}}`, "/abs/C", "/abs", true},
		{`{"build": {"containerfile": "C", "context": "ctx"}}`, "/r/C", "/r/ctx", true},
		{`{"build": {"containerfile": null, "context": null}}`, "/r/Containerfile", "/r/.", true},
	}
	for _, c := range cases {
		b := ParseBuild(parse(t, c.text), "/r")
		if b.Configured != c.configured || b.Containerfile != c.containerfile || b.Context != c.context {
			t.Errorf("%s: %+v", c.text, b)
		}
	}
	for text, want := range map[string]string{
		`{"build": []}`:                      "build must be an object",
		`{"build": "x"}`:                     "build must be an object",
		`{"build": {"containerfile": 1}}`:    "build.containerfile must be a string",
		`{"build": {"context": ["x"]}}`:      "build.context must be a string",
		`{"build": {"containerfile": true}}`: "build.containerfile must be a string",
	} {
		if _, err := config.Parse([]byte(text), "/w/.opencode-sandbox.json"); errText(err) != want {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", dir},
		{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "i", "--allow-empty"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, out)
		}
	}
	return dir
}

func TestResolveFQN(t *testing.T) {
	repo := gitRepo(t)
	out, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	sha := strings.TrimSpace(string(out))[:8]
	image, tags, err := ResolveFQN("reg:5000/team/img", repo)
	if err != nil || image != "reg:5000/team/img:"+sha || strings.Join(tags, " ") != image+" reg:5000/team/img:latest" {
		t.Errorf("ResolveFQN = %q %q %v", image, tags, err)
	}
	for fqn, want := range map[string]string{
		"a b":       "--image contains whitespace: a b",
		"a\tb":      "--image contains whitespace: a\tb",
		"img:tag":   "--image must be a fully qualified name without a tag (got img:tag); the launcher tags <name>:<git-sha> and <name>:latest",
		"r:1/i:tag": "--image must be a fully qualified name without a tag (got r:1/i:tag); the launcher tags <name>:<git-sha> and <name>:latest",
	} {
		if _, _, err := ResolveFQN(fqn, repo); errText(err) != want {
			t.Errorf("ResolveFQN(%q) = %v", fqn, err)
		}
	}
	plain := t.TempDir()
	if _, _, err := ResolveFQN("img", plain); errText(err) != "--image requires the build context to be a git repository with at least one commit: "+plain {
		t.Errorf("non-git context: %v", err)
	}
}

// mockPodman puts a podman and an id on PATH; podman records each build's
// argv in build.log and answers image exists/inspect from the environment.
func mockPodman(t *testing.T) (*host.Podman, string) {
	t.Helper()
	dir := t.TempDir()
	podman := `#!/bin/sh
case "$1 $2" in
  "image exists") [ "$IMG_EXISTS" = 1 ]; exit $?;;
  "image inspect") [ -n "$DIGEST" ] || exit 1; echo "$DIGEST"; exit 0;;
esac
[ "$1" = info ] && { echo false; exit 0; }
[ "$1" = build ] || [ "$1 $2" = "--remote=false build" ] && { printf '%s\n' "$@" > "` + dir + `/build.log"; exit "${BUILD_RC:-0}"; }
exit 99
`
	id := "#!/bin/sh\ncase \"$1\" in -u) echo 1000;; -g) echo 1001;; -un) echo tester;; esac\n"
	for name, body := range map[string]string{"podman": podman, "id": id} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return &host.Podman{Path: filepath.Join(dir, "podman")}, dir
}

func captureUI(t *testing.T) (*bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errBuf bytes.Buffer
	oldOut, oldErr := ui.Stdout, ui.Stderr
	ui.Stdout, ui.Stderr = &out, &errBuf
	t.Cleanup(func() { ui.Stdout, ui.Stderr = oldOut, oldErr })
	return &out, &errBuf
}

func TestEnsure(t *testing.T) {
	podman, dir := mockPodman(t)
	stdout, stderr := captureUI(t)
	root := t.TempDir()
	if err := os.WriteFile(root+"/Containerfile", []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	build := ParseBuild(parse(t, `{"build": {"args": {"B": "2", "A": "1"}}}`), root)
	digest := strings.Repeat("ab", 32)
	opts := Options{Podman: podman, Image: "img:1", Tags: []string{"img:1", "img:latest"}, Build: build,
		LocalProviders: &host.LocalProviders{Path: "/c", SHA256: digest}}

	t.Setenv("IMG_EXISTS", "1")
	t.Setenv("DIGEST", digest)
	if built, err := Ensure(opts); built || err != nil {
		t.Fatalf("existing stamped image rebuilt: %v %v", built, err)
	}

	// A stamped digest that differs is exactly one rebuild, with the build
	// args emitted in sorted key order.
	t.Setenv("DIGEST", strings.Repeat("cd", 32))
	if built, err := Ensure(opts); !built || err != nil {
		t.Fatalf("moved catalog not rebuilt: %v %v", built, err)
	}
	log, _ := os.ReadFile(dir + "/build.log")
	want := strings.Join([]string{"build",
		"--build-arg", "USER_UID=1000", "--build-arg", "USER_GID=1001", "--build-arg", "USERNAME=tester",
		"--build-arg", "A=1", "--build-arg", "B=2",
		"--build-arg", "LOCAL_PROVIDERS_SHA256=" + digest, "--label", "io.opencode.local-providers-sha256=" + digest,
		"-t", "img:1", "-t", "img:latest", "-f", root + "/Containerfile", root + "/."}, "\n") + "\n"
	if string(log) != want {
		t.Errorf("build argv:\n%s\nwant\n%s", log, want)
	}
	if stdout.String() != "opencode-container: building img:1 img:latest (containerfile "+root+"/Containerfile, context "+root+"/.)\n" {
		t.Errorf("status = %q", stdout.String())
	}

	// An unstamped image is named, not rebuilt.
	t.Setenv("DIGEST", "absent")
	if built, _ := Ensure(opts); built {
		t.Error("unstamped image rebuilt")
	}
	if !strings.Contains(stderr.String(), "warning: image img:1 records no provider-catalog digest") {
		t.Errorf("warning = %q", stderr.String())
	}

	// A failed build is its exit status.
	t.Setenv("IMG_EXISTS", "0")
	t.Setenv("BUILD_RC", "7")
	_, err := Ensure(opts)
	var status *ui.ExitStatus
	if !errors.As(err, &status) || status.Code != 7 {
		t.Errorf("failed build: %v", err)
	}

	noBlock := ParseBuild(parse(t, `{}`), root)
	opts.Build = noBlock
	if _, err := Ensure(opts); errText(err) != "image img:1 is missing and no build block is configured" {
		t.Errorf("missing without block: %v", err)
	}
	t.Setenv("IMG_EXISTS", "1")
	opts.Force = true
	if _, err := Ensure(opts); errText(err) != "no build block is configured to rebuild image img:1" {
		t.Errorf("forced without block: %v", err)
	}

	missing := ParseBuild(parse(t, `{"build": {"containerfile": "nope"}}`), root)
	opts.Build = missing
	if _, err := Ensure(opts); errText(err) != "containerfile not found: "+root+"/nope" {
		t.Errorf("missing containerfile: %v", err)
	}
}

func TestParseBuildSSHAgent(t *testing.T) {
	for text, want := range map[string]bool{
		`{}`:                              false,
		`{"build": {}}`:                   false,
		`{"build": {"ssh_agent": null}}`:  false,
		`{"build": {"ssh_agent": false}}`: false,
		`{"build": {"ssh_agent": true}}`:  true,
	} {
		if got := ParseBuild(parse(t, text), "/r").SSHAgent; got != want {
			t.Errorf("%s: SSHAgent = %v, want %v", text, got, want)
		}
	}
}

// TestEnsureSSHAgentSocket covers which SSH_AUTH_SOCK values an authorized
// SSH build accepts, and that a refusal reaches no build and never prints the
// value.
func TestEnsureSSHAgentSocket(t *testing.T) {
	podman, dir := mockPodman(t)
	captureUI(t)
	t.Setenv("IMG_EXISTS", "0")
	root := t.TempDir()
	if err := os.WriteFile(root+"/Containerfile", []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "agent.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	link := filepath.Join(root, "agent-link.sock")
	if err := os.Symlink(socket, link); err != nil {
		t.Fatal(err)
	}
	opts := Options{Podman: podman, Image: "img:1", Tags: []string{"img:1"},
		SSHAgent: true, Build: ParseBuild(parse(t, `{"build": {"ssh_agent": true}}`), root)}
	buildLog := filepath.Join(dir, "build.log")

	for _, value := range []string{socket, link} {
		_ = os.Remove(buildLog)
		t.Setenv("SSH_AUTH_SOCK", value)
		if built, err := Ensure(opts); !built || err != nil {
			t.Fatalf("SSH_AUTH_SOCK=%s: built %v, %v", value, built, err)
		}
		log, _ := os.ReadFile(buildLog)
		if strings.Count(string(log), "--ssh\ndefault\n") != 1 {
			t.Errorf("SSH_AUTH_SOCK=%s: build argv lacks one --ssh default:\n%s", value, log)
		}
		if strings.Contains(string(log), value) {
			t.Errorf("build argv carries the socket path:\n%s", log)
		}
	}

	for value, want := range map[string]string{
		"":                      "--ssh-agent: SSH_AUTH_SOCK is not set",
		root + "/missing":       "--ssh-agent: SSH_AUTH_SOCK does not name an accessible socket",
		root + "/Containerfile": "--ssh-agent: SSH_AUTH_SOCK is not a socket",
		root:                    "--ssh-agent: SSH_AUTH_SOCK is not a socket",
	} {
		_ = os.Remove(buildLog)
		t.Setenv("SSH_AUTH_SOCK", value)
		built, err := Ensure(opts)
		if built || !strings.HasPrefix(errText(err), want) {
			t.Errorf("SSH_AUTH_SOCK=%q: built %v, %v; want %q", value, built, err, want)
		}
		if value != "" && strings.Contains(errText(err), value) {
			t.Errorf("refusal prints the SSH_AUTH_SOCK value: %v", err)
		}
		if _, err := os.Stat(buildLog); err == nil {
			t.Errorf("SSH_AUTH_SOCK=%q: podman build ran", value)
		}
	}
}

// TestEnsureGitHubAuthEnvironment: the token is in podman build's environment
// only; the launcher's own, which every later child inherits, never holds it.
func TestEnsureGitHubAuthEnvironment(t *testing.T) {
	podman, dir := mockPodman(t)
	captureUI(t)
	t.Setenv("IMG_EXISTS", "0")
	t.Setenv("OPENCODE_CONTAINER_GH", "")
	root := t.TempDir()
	for path, body := range map[string]string{
		root + "/Containerfile": "FROM scratch\n",
		dir + "/gh":             "#!/bin/sh\necho gho_unit\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := os.Environ()
	built, err := Ensure(Options{Podman: podman, Image: "img:1", Tags: []string{"img:1"},
		Build: ParseBuild(parse(t, `{"build": {}}`), root), GitHubAuth: true, InvocationRoot: root})
	if !built || err != nil {
		t.Fatalf("built %v, %v", built, err)
	}
	log, _ := os.ReadFile(dir + "/build.log")
	if !strings.Contains(string(log), "--secret\nid=github_token,env=OPENCODE_CONTAINER_BUILD_GITHUB_TOKEN\n") {
		t.Errorf("build argv:\n%s", log)
	}
	if !slices.Equal(before, os.Environ()) {
		t.Error("the launcher's environment changed")
	}
}
