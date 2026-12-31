package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// oddToken is a token no shell, format string or option parser may touch.
const oddToken = "-gho_`id`$(id)$HOME;,env=X=%s%n'\"\\|&*"

const githubSecretVar = "OPENCODE_CONTAINER_BUILD_GITHUB_TOKEN"

type githubSuite struct {
	*suite
	workspace string
}

// newGitHubSuite has a workspace whose build context is not the invocation
// directory, so a path resolved against the wrong one is not found.
func newGitHubSuite(t *testing.T) *githubSuite {
	t.Helper()
	s := &githubSuite{suite: newSuite(t)}
	s.workspace = s.mkdir("github-auth")
	context := s.mkdir("github-auth/image")
	if err := os.WriteFile(filepath.Join(context, "Containerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.configure(map[string]any{})
	return s
}

func (s *githubSuite) configure(build map[string]any) {
	s.t.Helper()
	build["containerfile"] = "image/Containerfile"
	s.writeJSON(filepath.Join(s.workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "build": build, "command": []any{"/bin/true"},
	})
}

func (s *githubSuite) reset() {
	for _, path := range []string{s.buildArgvLog, s.buildSecretLog, s.ghLog, s.infoLog, s.argvLog, s.agentEnvLog} {
		_ = os.Remove(path)
	}
}

func (s *githubSuite) script(path, body string, mode os.FileMode) string {
	s.t.Helper()
	path = filepath.Join(s.workspace, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// noLeak asserts token is in neither output stream nor any file the launcher
// or a mock wrote, other than the mock's record of the mounted secret.
func (s *githubSuite) noLeak(token string, result runResult) {
	s.t.Helper()
	if bytes.Contains(result.stdout, []byte(token)) || bytes.Contains(result.stderr, []byte(token)) {
		s.t.Fatalf("the token was printed:\n%s\n%s", result.stdout, result.stderr)
	}
	err := filepath.WalkDir(s.tmp, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || path == s.buildSecretLog {
			return err
		}
		raw, err := os.ReadFile(path)
		if bytes.Contains(raw, []byte(token)) {
			s.t.Errorf("the token was written to %s", path)
		}
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
}

// build runs build --force --github-auth and asserts podman got exactly token.
func (s *githubSuite) build(token string, env map[string]string) runResult {
	s.t.Helper()
	s.reset()
	env["FAKE_GH_STDOUT"] = token + "\n"
	result := s.ok(s.workspace, []string{"build", "--force", "--github-auth"}, opts{env: env})
	s.hasPairRequired(s.buildArgv(), "--secret", "id=github_token,env="+githubSecretVar, "build")
	raw, err := os.ReadFile(s.buildSecretLog)
	if err != nil || string(raw) != token {
		s.t.Fatalf("podman build got secret %q (%v), want %q", raw, err, token)
	}
	s.noLeak(token, result)
	return result
}

// refused runs build --force --github-auth and asserts it stops before podman
// build.
func (s *githubSuite) refused(env map[string]string, want string) runResult {
	s.t.Helper()
	s.reset()
	result := s.fails(s.workspace, "launcher built without the requested GitHub credential",
		[]string{"build", "--force", "--github-auth"}, opts{env: env}, want)
	if exists(s.buildArgvLog) {
		s.t.Fatal("podman build ran without the requested GitHub credential")
	}
	return result
}

func (s *githubSuite) ghCalls() [][]string {
	s.t.Helper()
	var calls [][]string
	for _, line := range s.maybeLines(s.ghLog) {
		var call []string
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			s.t.Fatal(err)
		}
		calls = append(calls, call)
	}
	return calls
}

// oneCall asserts gh ran once, from the invocation directory, with exactly the
// token request.
func (s *githubSuite) oneCall() {
	s.t.Helper()
	calls := s.ghCalls()
	want := []string{s.workspace, "auth", "token", "--hostname", "github.com"}
	if len(calls) != 1 || !sameStrings(calls[0], want) {
		s.t.Fatalf("gh calls = %q, want one %q", calls, want)
	}
}

func TestBuildGitHubAuth(t *testing.T) {
	s := newGitHubSuite(t)
	// A value already in the host's environment does not win over gh's.
	for _, token := range []string{"gho_plain", oddToken} {
		s.build(token, map[string]string{githubSecretVar: "stale"})
		s.oneCall()
		s.noLine(s.buildArgv(), "--ssh", "build argv")
	}
	if exists(s.argvLog) {
		t.Fatal("build ran a container")
	}
}

// TestBuildGitHubAuthPrecedence: the flag replaces the SSH agent, and neither
// credential stands in for the other.
func TestBuildGitHubAuthPrecedence(t *testing.T) {
	s := newGitHubSuite(t)
	s.configure(map[string]any{"ssh_agent": true})
	socket := filepath.Join(s.tmp, "agent.sock")
	makeUnixSocket(t, socket)

	for _, env := range []map[string]string{{}, {"SSH_AUTH_SOCK": socket}} {
		s.build("gho_plain", env)
		s.noLine(s.buildArgv(), "--ssh", "build argv")
	}
	s.refused(map[string]string{"SSH_AUTH_SOCK": socket, "FAKE_GH_RC": "1"}, "--github-auth")

	// Without the flag gh is never asked, not even when SSH is not authorized.
	available := map[string]string{"FAKE_GH_STDOUT": "gho_plain\n"}
	s.reset()
	s.fails(s.workspace, "launcher built without an authorized credential",
		[]string{"build", "--force"}, opts{env: available}, "build --github-auth")
	s.configure(map[string]any{})
	s.ok(s.workspace, []string{"build", "--force"}, opts{env: available})
	s.noLine(s.buildArgv(), "--secret", "build argv")
	if exists(s.ghLog) {
		t.Fatal("gh ran without --github-auth")
	}
}

func TestBuildGitHubAuthRefusals(t *testing.T) {
	s := newGitHubSuite(t)
	const token = "gho_leaky"
	for name, env := range map[string]map[string]string{
		"not logged in": {"FAKE_GH_RC": "1", "FAKE_GH_STDOUT": token, "FAKE_GH_STDERR": "bad " + token},
		"empty":         {"FAKE_GH_STDOUT": "\n", "FAKE_GH_STDERR": token},
		"two lines":     {"FAKE_GH_STDOUT": "notice\n" + token + "\n"},
		"space":         {"FAKE_GH_STDOUT": "token " + token},
		"control":       {"FAKE_GH_STDOUT": token + "\x1b[0m"},
		"non-ASCII":     {"FAKE_GH_STDOUT": token + "\xff"},
	} {
		t.Run(name, func(t *testing.T) {
			s.noLeak(token, s.refused(env, "--github-auth: "))
		})
	}

	// No gh at all: a PATH holding only the tools the launcher requires.
	bin := s.mkdir("no-gh-bin")
	for _, tool := range []string{"podman", "id", "git"} {
		if err := os.Symlink(testExec, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	s.refused(map[string]string{"PATH": bin}, "--github-auth: gh is not on PATH")
}

// TestBuildGitHubAuthNoOp: with nothing to build, no credential is looked up,
// however broken the source is.
func TestBuildGitHubAuthNoOp(t *testing.T) {
	s := newGitHubSuite(t)
	for _, env := range []map[string]string{
		{"FAKE_GH_RC": "1"},
		{"PODMAN_INFO_STDOUT": "true\n"},
		{"PODMAN_INFO_RC": "125"},
		{"OPENCODE_CONTAINER_GH": "./missing"},
	} {
		s.reset()
		result := s.ok(s.workspace, []string{"build", "--github-auth"}, opts{env: env})
		if exists(s.ghLog) || exists(s.infoLog) || exists(s.buildArgvLog) {
			t.Fatal("a build with nothing to do asked for a credential or built")
		}
		if !strings.Contains(string(result.stdout), "already exists") {
			t.Fatalf("stdout = %q", result.stdout)
		}
	}
}

func TestBuildGitHubCLIOverride(t *testing.T) {
	s := newGitHubSuite(t)
	// The wrapper passes its arguments and directory on to the mock gh.
	const wrapper = "#!/bin/sh\necho used > \"$0.used\"\nexec gh \"$@\"\n"
	relative := s.script("tools/gh-wrapper", wrapper, 0o755)
	odd := s.script("tools/gh $(touch pwned); touch pwned #", wrapper, 0o755)

	for value, path := range map[string]string{
		"./tools/gh-wrapper": relative,
		"tools/gh-wrapper":   relative,
		relative:             relative,
		"./tools/gh $(touch pwned); touch pwned #": odd,
	} {
		_ = os.Remove(path + ".used")
		s.build(oddToken, map[string]string{"OPENCODE_CONTAINER_GH": value})
		s.oneCall()
		if !exists(path + ".used") {
			t.Fatalf("OPENCODE_CONTAINER_GH=%q did not run %s", value, path)
		}
	}

	// A bare name is looked up on PATH, and an empty value is the default.
	named := s.script("tools/other-gh", wrapper, 0o755)
	s.build("gho_plain", map[string]string{"OPENCODE_CONTAINER_GH": "other-gh",
		"PATH": filepath.Dir(named) + ":" + s.bin + ":/usr/bin:/bin"})
	if !exists(named + ".used") {
		t.Fatal("a bare name was not looked up on PATH")
	}
	s.build("gho_plain", map[string]string{"OPENCODE_CONTAINER_GH": ""})

	// An unusable override is refused; the gh on PATH does not replace it.
	s.script("tools/plain.sh", wrapper, 0o644)
	s.script("tools/no-shebang", "touch pwned\n", 0o755)
	for _, value := range []string{
		"./tools/plain.sh", "./tools", "./missing", "other-gh",
		"gh auth", "gh; touch pwned", "./tools/gh-wrapper; touch pwned", "$(touch pwned)",
		"./tools/no-shebang",
	} {
		s.refused(map[string]string{"OPENCODE_CONTAINER_GH": value, "FAKE_GH_STDOUT": "gho_plain\n"},
			"OPENCODE_CONTAINER_GH")
		if exists(s.ghLog) {
			t.Fatalf("OPENCODE_CONTAINER_GH=%q fell back to gh", value)
		}
	}
	if exists(filepath.Join(s.workspace, "pwned")) {
		t.Fatal("OPENCODE_CONTAINER_GH was evaluated by a shell")
	}
}

// TestGitHubCLIOverrideStaysOnHost: the sandbox sees neither the override nor
// the build's secret variable.
func TestGitHubCLIOverrideStaysOnHost(t *testing.T) {
	s := newGitHubSuite(t)
	env := map[string]string{"OPENCODE_CONTAINER_GH": "./tools/gh-wrapper", githubSecretVar: "gho_plain",
		"PODMAN_IMAGE_EXISTS": "0"}
	s.ok(s.workspace, []string{"run"}, opts{env: env})
	s.noLine(s.buildArgv(), "--secret", "build argv")
	for _, name := range []string{"OPENCODE_CONTAINER_GH", githubSecretVar, "gho_plain"} {
		s.noSubstring(s.argv(), name, "argv")
		if exists(s.agentEnvLog) && bytes.Contains(s.agentEnv(), []byte(name)) {
			t.Fatalf("the agent environment carries %s", name)
		}
	}
	for _, name := range []string{"OPENCODE_CONTAINER_GH", githubSecretVar} {
		s.setConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"),
			map[string]any{"env": map[string]any{"pass": []any{name}}})
		s.fails(s.workspace, "launcher forwarded "+name, []string{"run"}, opts{env: env},
			"reserved environment variable in env.pass: "+name)
	}
}

// TestBuildGitHubAuthNeedsLocalPodman: a remote Podman client copies build
// secrets into the build context, so unless podman reports exactly that it is
// local, the build stops before gh is asked for a token.
func TestBuildGitHubAuthNeedsLocalPodman(t *testing.T) {
	s := newGitHubSuite(t)

	// Local: checked once, and the build is held to the local engine.
	s.build("gho_plain", map[string]string{})
	if got := s.lines(s.infoLog); !sameStrings(got, []string{"info --format {{.Host.ServiceIsRemote}}"}) {
		t.Fatalf("podman info calls = %q", got)
	}
	if argv := s.buildArgv(); argv[0] != "--remote=false" || argv[1] != "build" {
		t.Fatalf("build argv does not pin the local engine: %q", argv)
	}

	const remote = "--github-auth: Podman is using a remote service"
	const unknown = "--github-auth: unable to confirm that Podman is local"
	const detail = "ssh://user:hunter2@example.com"
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"remote":           {map[string]string{"PODMAN_INFO_STDOUT": "true\n"}, remote},
		"info fails":       {map[string]string{"PODMAN_INFO_RC": "125", "PODMAN_INFO_STDOUT": ""}, unknown},
		"fails with false": {map[string]string{"PODMAN_INFO_RC": "1"}, unknown},
		"empty":            {map[string]string{"PODMAN_INFO_STDOUT": ""}, unknown},
		"no value":         {map[string]string{"PODMAN_INFO_STDOUT": "<no value>\n"}, unknown},
		"other case":       {map[string]string{"PODMAN_INFO_STDOUT": "False\n"}, unknown},
		"extra output":     {map[string]string{"PODMAN_INFO_STDOUT": "false\ntrue\n"}, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			c.env["FAKE_GH_STDOUT"] = "gho_plain\n"
			c.env["PODMAN_INFO_STDERR"] = "cannot connect to " + detail
			result := s.refused(c.env, c.want)
			if exists(s.ghLog) {
				t.Fatal("gh was asked for a token before podman was known to be local")
			}
			if strings.Contains(string(result.stderr), detail) {
				t.Fatalf("the refusal prints podman's connection details:\n%s", result.stderr)
			}
		})
	}
}

// TestOtherBuildsAllowRemotePodman: ordinary and SSH builds neither ask where
// podman runs nor pin it.
func TestOtherBuildsAllowRemotePodman(t *testing.T) {
	s := newGitHubSuite(t)
	socket := filepath.Join(s.tmp, "agent.sock")
	makeUnixSocket(t, socket)
	for _, ssh := range []bool{false, true} {
		s.configure(map[string]any{"ssh_agent": ssh})
		s.reset()
		args := []string{"build", "--force"}
		if ssh {
			args = append(args, "--ssh-agent")
		}
		s.ok(s.workspace, args, opts{env: map[string]string{
			"PODMAN_INFO_STDOUT": "true\n", "SSH_AUTH_SOCK": socket}})
		if exists(s.infoLog) || s.buildArgv()[0] != "build" {
			t.Fatalf("ssh_agent %v: the build was checked or pinned: %q", ssh, s.buildArgv())
		}
	}
}
