package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunCommandPassthrough ports _run_command_passthrough.
func TestRunCommandPassthrough(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("bare-separator")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "workspace": ".", "command": []any{"/bin/true"},
	})
	for _, args := range [][]string{nil, {"run"}, {"run", "--"}} {
		s.ok(workspace, args, opts{})
		argv := s.argv()
		s.hasLine(argv, "opencode2:test", "argv")
		s.hasLine(argv, "/bin/true", "argv")
	}
	// A bare top-level -- is not an invocation; it is a usage error.
	s.failsUsage(workspace, "launcher accepted a bare top-level --", []string{"--"}, opts{})
	// Extra arguments after run override the configured command.
	s.ok(workspace, []string{"run", "ls", "-la"}, opts{})
	argv := s.argv()
	index := argvIndex(argv, "opencode2:test")
	if index < 0 {
		t.Fatalf("argv lacks the image:\n%s", strings.Join(argv, "\n"))
	}
	var tail []string
	for _, line := range argv[index+1:] {
		if line != "opencode2:test" {
			tail = append(tail, line)
		}
	}
	if !sameStrings(tail, []string{"ls", "-la"}) {
		t.Fatalf("run command override was mangled: %v", tail)
	}
	// The option separator passes dash-leading commands through.
	s.ok(workspace, []string{"run", "--", "-dash-cmd"}, opts{})
	argv = s.argv()
	index = argvIndex(argv, "opencode2:test")
	tail = nil
	for _, line := range argv[index+1:] {
		if line != "opencode2:test" {
			tail = append(tail, line)
		}
	}
	if !sameStrings(tail, []string{"-dash-cmd"}) {
		t.Fatalf("run -- -dash-cmd was mangled: %v", tail)
	}
	s.hasLine(s.argv(), workspace+":"+workspace, "argv")
}

// TestDanglingImage ports _dangling_image.
func TestDanglingImage(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("bare-separator")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "workspace": ".", "command": []any{"/bin/true"},
	})
	_ = os.Remove(s.argvLog)
	_ = os.Remove(s.buildArgvLog)
	s.failsUsage(workspace, "launcher accepted a dangling --image", []string{"run", "--image"}, opts{})
	if exists(s.argvLog) || exists(s.buildArgvLog) {
		t.Fatal("launcher reached podman with a dangling --image")
	}
}

// TestNonUTF8Config ports _non_utf8_config.
func TestNonUTF8Config(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("bad-utf8")
	if err := os.WriteFile(filepath.Join(workspace, ".opencode-sandbox.json"),
		append([]byte{0xff, 0xfe}, []byte(`{"command": ["/bin/true"]}`)...), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(s.argvLog)
	proc := s.fails(workspace, "launcher accepted a non-UTF-8 sandbox config", nil, opts{},
		"invalid sandbox config")
	if strings.Contains(string(proc.stderr), "Traceback") {
		t.Fatal("launcher crashed with a traceback on a non-UTF-8 sandbox config")
	}
	if exists(s.argvLog) {
		t.Fatal("launcher reached podman with a non-UTF-8 sandbox config")
	}
}

// TestCommandMustBeArray ports _command_must_be_array.
func TestCommandMustBeArray(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("command-string")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"command": "not-an-array",
	})
	_ = os.Remove(s.argvLog)
	s.fails(workspace, "launcher accepted a non-array command value", nil, opts{},
		"command", "array")
	if exists(s.argvLog) {
		t.Fatal("launcher reached podman with a non-array command")
	}
}

// TestShellSubcommand ports _shell_subcommand.
func TestShellSubcommand(t *testing.T) {
	s := newSuite(t)
	aliasWorkspace := s.mkdir("shell-alias")
	s.writeJSON(filepath.Join(aliasWorkspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "workspace": ".", "command": []any{"/bin/true"},
	})
	s.ok(aliasWorkspace, []string{"run", "--", "shell"}, opts{})
	argv := s.argv()
	s.hasLine(argv, "shell", "argv")
	s.noLine(argv, "bash", "argv")
	s.ok(aliasWorkspace, []string{"shell"}, opts{})
	argv = s.argv()
	s.hasLine(argv, "bash", "argv")
	s.hasLine(argv, "-l", "argv")
}

// TestImageFQNBuild ports _image_fqn_build.
func TestImageFQNBuild(t *testing.T) {
	s := newSuite(t)
	context := s.mkdir("fqn-context")
	if err := os.WriteFile(filepath.Join(context, "Containerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "init", "-q", "--initial-branch=main", context)
	gitRun(t, "-C", context, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"commit", "-qm", "initial", "--allow-empty")
	sha := gitRun(t, "-C", context, "rev-parse", "--verify", "HEAD")[:8]
	workspace := s.mkdir("fqn-workspace")
	image := "example.com/fqn-test/opencode2"
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test",
		"build": map[string]any{
			"containerfile": filepath.Join(context, "Containerfile"),
			"context":       context,
		},
		"command": []any{"/bin/true"},
	})
	s.ok(workspace, []string{"run", "--image", image}, opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "0"}})
	buildArgv := s.buildArgv()
	s.hasLine(buildArgv, "-t", "build argv")
	if got := s.count(buildArgv, "-t"); got != 2 {
		t.Fatalf("expected two -t tags on the --image build, got %d", got)
	}
	s.hasLine(buildArgv, image+":"+sha, "build argv")
	s.hasLine(buildArgv, image+":latest", "build argv")
	argv := s.argv()
	s.hasLine(argv, image+":"+sha, "argv")
	s.noSubstring(argv, "opencode2:test", "argv")
	s.noSubstring(argv, image+":latest", "argv")

	// A missing image is not rebuilt when the hash-pinned reference already
	// exists.
	_ = os.Remove(s.buildArgvLog)
	s.ok(workspace, []string{"run", "--image", image}, opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "1"}})
	if exists(s.buildArgvLog) {
		t.Fatal("launcher rebuilt despite an existing hash-pinned image")
	}
	s.hasLine(s.argv(), image+":"+sha, "argv")

	// The build subcommand never runs a container, and without --force it
	// skips an existing image.
	_ = os.Remove(s.argvLog)
	s.ok(workspace, []string{"build", "--image", image}, opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "1"}})
	if exists(s.argvLog) {
		t.Fatal("build subcommand ran a container")
	}
	if exists(s.buildArgvLog) {
		t.Fatal("build without --force rebuilt an existing image")
	}

	// build --force rebuilds even when the image exists, without running.
	s.ok(workspace, []string{"build", "--force", "--image", image},
		opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "1"}})
	buildArgv = s.buildArgv()
	s.hasLine(buildArgv, "-t", "build argv")
	if got := s.count(buildArgv, "-t"); got != 2 {
		t.Fatalf("expected two -t tags on the forced build, got %d", got)
	}
	s.hasLine(buildArgv, image+":"+sha, "build argv")
	s.hasLine(buildArgv, image+":latest", "build argv")
	if exists(s.argvLog) {
		t.Fatal("build --force ran a container")
	}

	// A tag on the --image name is rejected rather than silently mangled.
	s.fails(workspace, "launcher accepted a tagged --image name",
		[]string{"run", "--image", image + ":tagged"},
		opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "0"}}, "image", "tag")

	// A build context without git history cannot produce a hash-pinned tag.
	nongit := s.mkdir("nongit-context")
	if err := os.WriteFile(filepath.Join(nongit, "Containerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.setConfig(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"build": map[string]any{
			"containerfile": filepath.Join(nongit, "Containerfile"),
			"context":       nongit,
		},
	})
	s.fails(workspace, "launcher accepted --image with a non-git build context",
		[]string{"build", "--image", image},
		opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "0"}}, "git repository")
}

// TestBuildRequiresBuildConfig ports _build_requires_build_config.
func TestBuildRequiresBuildConfig(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("build-no-block")
	_ = os.Remove(s.argvLog)
	_ = os.Remove(s.buildArgvLog)
	s.fails(workspace, "build succeeded without a build block", []string{"build", "--force"},
		opts{env: map[string]string{"PODMAN_IMAGE_EXISTS": "1"}}, "build block")
	if exists(s.argvLog) {
		t.Fatal("build ran a container despite a missing build block")
	}
	if exists(s.buildArgvLog) {
		t.Fatal("build reached podman build without a build block")
	}
}
