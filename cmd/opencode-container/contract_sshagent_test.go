package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	sshNotAuthorized = "run opencode-container build --ssh-agent"
	sshNotOptedIn    = "--ssh-agent needs build.ssh_agent to be true"
)

type sshSuite struct {
	*suite
	workspace string
	socket    string
}

func newSSHSuite(t *testing.T) *sshSuite {
	t.Helper()
	s := &sshSuite{suite: newSuite(t)}
	s.workspace = s.mkdir("ssh-agent")
	if err := os.WriteFile(filepath.Join(s.workspace, "Containerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.socket = filepath.Join(s.tmp, "agent.sock")
	makeUnixSocket(t, s.socket)
	return s
}

// configure writes a config with raw build text, so keys can repeat.
func (s *sshSuite) configure(build string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.workspace, ".opencode-sandbox.json"),
		[]byte(`{"image": "opencode2:test", "command": ["/bin/true"], `+build+`}`), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sshSuite) reset() {
	for _, path := range []string{s.buildArgvLog, s.argvLog, s.agentEnvLog} {
		_ = os.Remove(path)
	}
}

// built runs args and asserts podman build ran, with the agent or without.
func (s *sshSuite) built(agent bool, env map[string]string, args ...string) {
	s.t.Helper()
	s.reset()
	s.ok(s.workspace, args, opts{env: env})
	if got := hasPair(s.buildArgv(), "--ssh", "default"); got != agent {
		s.t.Fatalf("%v: SSH agent offered = %v, want %v", args, got, agent)
	}
	s.noSubstring(s.buildArgv(), s.socket, "build argv")
}

// refused runs args and asserts they stop before podman build or run.
func (s *sshSuite) refused(want string, env map[string]string, args ...string) {
	s.t.Helper()
	s.reset()
	result := s.fails(s.workspace, strings.Join(args, " ")+" was not refused", args, opts{env: env}, want)
	if exists(s.buildArgvLog) || exists(s.argvLog) {
		s.t.Fatalf("%v reached podman build or run", args)
	}
	if strings.Contains(string(result.stderr), s.socket) {
		s.t.Fatalf("the refusal prints the socket path:\n%s", result.stderr)
	}
}

// TestBuildSSHAgentNeedsBoth: the agent is forwarded only when the workspace
// opts in and the user authorizes that build. Either alone is refused, however
// available the agent is.
func TestBuildSSHAgentNeedsBoth(t *testing.T) {
	s := newSSHSuite(t)
	missing := map[string]string{"PODMAN_IMAGE_EXISTS": "0", "SSH_AUTH_SOCK": s.socket}
	present := map[string]string{"PODMAN_IMAGE_EXISTS": "1", "SSH_AUTH_SOCK": s.socket}

	s.configure(`"build": {"ssh_agent": true}`)
	s.built(true, missing, "build", "--ssh-agent")
	s.built(true, present, "build", "--force", "--ssh-agent")
	if exists(s.argvLog) {
		t.Fatal("build ran a container")
	}
	// No launch, and no plain build, forwards it on the workspace's word alone.
	for _, args := range [][]string{nil, {"run"}, {"shell"}, {"build"}, {"build", "--ssh-agent=false"}} {
		s.refused(sshNotAuthorized, missing, args...)
	}
	s.refused(sshNotAuthorized, present, "build", "--force")
	s.refused("opencode-container build --github-auth", missing, "run")

	// The user's flag alone does not do it either, even with nothing to build.
	for _, build := range []string{`"build": {}`, `"build": {"ssh_agent": false}`, `"build": null`} {
		s.configure(build)
		s.refused(sshNotOptedIn, missing, "build", "--ssh-agent")
		s.refused(sshNotOptedIn, present, "build", "--ssh-agent")
	}

	// A workspace that does not opt in builds as before, without the agent.
	s.configure(`"build": {}`)
	s.built(false, missing, "run")
	s.built(false, missing, "build")
}

// TestBuildSSHAgentExistingImage: with nothing to build, an opted-in workspace
// needs neither authorization nor an agent, and the sandbox never gets one.
func TestBuildSSHAgentExistingImage(t *testing.T) {
	s := newSSHSuite(t)
	s.configure(`"build": {"ssh_agent": true}`)
	for _, args := range [][]string{{"run"}, {"build"}, {"build", "--ssh-agent"}} {
		s.reset()
		s.ok(s.workspace, args, opts{})
		if exists(s.buildArgvLog) {
			t.Fatalf("%v built an existing image", args)
		}
	}
	s.reset()
	s.ok(s.workspace, []string{"run"}, opts{env: map[string]string{"SSH_AUTH_SOCK": s.socket}})
	s.noSubstring(s.argv(), s.socket, "argv")
	s.noSubstring(s.argv(), "SSH_AUTH_SOCK", "argv")
	if exists(s.agentEnvLog) {
		s.noSubstring(s.lines(s.agentEnvLog), "SSH_AUTH_SOCK", "agent env")
	}
}

func TestBuildSSHAgentUnavailable(t *testing.T) {
	s := newSSHSuite(t)
	s.configure(`"build": {"ssh_agent": true}`)
	s.refused("--ssh-agent: SSH_AUTH_SOCK is not set", nil, "build", "--force", "--ssh-agent")
}

// TestBuildSSHAgentLastValueWins: a repeated key takes its last value, null
// and an omitted setting included, so an earlier true is no opt-in.
func TestBuildSSHAgentLastValueWins(t *testing.T) {
	s := newSSHSuite(t)
	env := map[string]string{"SSH_AUTH_SOCK": s.socket}
	for _, build := range []string{
		`"build": {"ssh_agent": true, "ssh_agent": null}`,
		`"build": {"ssh_agent": true, "ssh_agent": false}`,
		`"build": {"ssh_agent": true, "SSH_Agent": null}`,
		`"build": {"SSH_AGENT": true, "ssh_agent": false}`,
		`"build": {"ssh_agent": true}, "build": {}`,
		`"build": {"ssh_agent": true}, "build": {"ssh_agent": null}`,
		`"build": {"ssh_agent": true}, "Build": {"ssh_agent": false}`,
		`"build": {"ssh_agent": true}, "BUILD": {}`,
		`"build": {"ssh_agent": true}, "build": null, "build": {}`,
	} {
		s.configure(build)
		s.built(false, env, "build", "--force")
		s.refused(sshNotOptedIn, env, "build", "--force", "--ssh-agent")
	}
	for _, build := range []string{
		`"build": {"ssh_agent": null, "SSH_Agent": true}`,
		`"build": {"ssh_agent": false}, "Build": {"ssh_agent": true}`,
	} {
		s.configure(build)
		s.refused(sshNotAuthorized, env, "build", "--force")
		s.built(true, env, "build", "--force", "--ssh-agent")
	}
}
