package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gitHash is the full SHA the mock git prints; the tags must carry its first
// eight characters, because the launcher truncates the hash itself.
const gitHash = "0123456789abcdef0123456789abcdef01234567"

// imageID is the id the mock podman reports for opencode2:latest.
const imageID = "sha256:deadbeef"

// mocks is a directory of mock podman and git scripts put on PATH. Each script
// appends its name and arguments, space separated, to calls, then runs the
// body it was written with.
type mocks struct {
	dir   string
	calls string
}

func newMocks(t *testing.T) *mocks {
	t.Helper()
	m := &mocks{dir: t.TempDir()}
	m.calls = filepath.Join(m.dir, "calls")
	m.stub(t, "podman", fmt.Sprintf("printf '%%s\\n' %s\n", imageID))
	m.stub(t, "git", fmt.Sprintf("printf '%%s\\n' %s\n", gitHash))
	t.Setenv("PATH", m.dir)
	return m
}

// stub writes the mock command name into the mock directory.
func (m *mocks) stub(t *testing.T, name, body string) {
	t.Helper()
	script := "#!/bin/sh\n" +
		fmt.Sprintf("printf '%%s %%s\\n' %q \"$*\" >> %q\n", name, m.calls) +
		body
	if err := os.WriteFile(filepath.Join(m.dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// logged is the calls the mocks saw, one command per line.
func (m *mocks) logged(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(m.calls)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

// runTagImage runs the command in-process, as main would, and returns its exit
// code and streams.
func runTagImage(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, nil, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRegistryRepo(t *testing.T) {
	cases := []struct {
		arg  string
		want string
	}{
		// A registry port survives.
		{"registry.example.com:5000", "registry.example.com:5000/opencode2"},
		{"registry.example.com:5000/", "registry.example.com:5000/opencode2"},
		{"host:5000/team", "host:5000/team/opencode2"},
		{"host:5000/team/", "host:5000/team/opencode2"},
		{"host:5000/team/opencode2:v1", "host:5000/team/opencode2"},
		{"registry.example.com:5000/opencode2:abc", "registry.example.com:5000/opencode2"},
		{"host:5000/opencode2", "host:5000/opencode2"},
		// A trailing tag, /opencode2 or both is stripped.
		{"registry.example.com/opencode2:abc", "registry.example.com/opencode2"},
		{"registry.example.com/opencode2:a:b", "registry.example.com/opencode2"},
		{"registry.example.com/opencode2", "registry.example.com/opencode2"},
		{"registry.example.com/opencode2:v1/", "registry.example.com/opencode2"},
		{"registry.example.com", "registry.example.com/opencode2"},
		{"quay.io/org/", "quay.io/org/opencode2"},
		{"quay.io/org//", "quay.io/org/opencode2"},
		// Nothing is left to build on.
		{"opencode2", ""},
		{"opencode2:latest", ""},
		{"", ""},
		{"/", ""},
	}
	for _, c := range cases {
		t.Run(c.arg, func(t *testing.T) {
			if got := registryRepo(c.arg); got != c.want {
				t.Errorf("registryRepo(%q) = %q, want %q", c.arg, got, c.want)
			}
		})
	}
}

func TestTag(t *testing.T) {
	m := newMocks(t)
	code, stdout, stderr := runTagImage(t, "registry.example.com/team")

	wantStdout := `tagged registry.example.com/team/opencode2:01234567
tagged registry.example.com/team/opencode2:latest

images created:
  registry.example.com/team/opencode2:01234567
  registry.example.com/team/opencode2:latest
`
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if stdout != wantStdout {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout, wantStdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	wantCalls := []string{
		"podman image inspect --format {{.Id}} opencode2:latest",
		"git rev-parse HEAD",
		"podman tag " + imageID + " registry.example.com/team/opencode2:01234567",
		"podman tag " + imageID + " registry.example.com/team/opencode2:latest",
	}
	if got := m.logged(t); strings.Join(got, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantCalls, "\n"))
	}
}

func TestTagPush(t *testing.T) {
	// Options are accepted before or after the positional argument.
	orders := map[string][]string{
		"push first": {"--push", "registry.example.com/team"},
		"push last":  {"registry.example.com/team", "--push"},
	}
	for name, args := range orders {
		t.Run(name, func(t *testing.T) {
			m := newMocks(t)
			code, stdout, stderr := runTagImage(t, args...)

			wantStdout := `tagged registry.example.com/team/opencode2:01234567
tagged registry.example.com/team/opencode2:latest
pushed registry.example.com/team/opencode2:01234567
pushed registry.example.com/team/opencode2:latest

images created:
  registry.example.com/team/opencode2:01234567
  registry.example.com/team/opencode2:latest
`
			if code != 0 {
				t.Errorf("exit code = %d, want 0", code)
			}
			if stdout != wantStdout {
				t.Errorf("stdout =\n%s\nwant\n%s", stdout, wantStdout)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
			wantCalls := []string{
				"podman image inspect --format {{.Id}} opencode2:latest",
				"git rev-parse HEAD",
				"podman tag " + imageID + " registry.example.com/team/opencode2:01234567",
				"podman tag " + imageID + " registry.example.com/team/opencode2:latest",
				"podman push registry.example.com/team/opencode2:01234567",
				"podman push registry.example.com/team/opencode2:latest",
			}
			if got := m.logged(t); strings.Join(got, "\n") != strings.Join(wantCalls, "\n") {
				t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantCalls, "\n"))
			}
		})
	}
}

func TestPodmanFailure(t *testing.T) {
	m := newMocks(t)
	m.stub(t, "podman", fmt.Sprintf(`if [ "$1" = tag ]; then
  printf '%%s\n' 'Error: no such image' >&2
  exit 1
fi
printf '%%s\n' %s
`, imageID))

	code, stdout, stderr := runTagImage(t, "registry.example.com/team")

	wantStderr := "error: podman tag " + imageID + " registry.example.com/team/opencode2:01234567 failed:\n" +
		"Error: no such image\n"
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr != wantStderr {
		t.Errorf("stderr = %q, want %q", stderr, wantStderr)
	}
	wantCalls := []string{
		"podman image inspect --format {{.Id}} opencode2:latest",
		"git rev-parse HEAD",
		"podman tag " + imageID + " registry.example.com/team/opencode2:01234567",
	}
	if got := m.logged(t); strings.Join(got, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantCalls, "\n"))
	}
}

func TestEmptyBase(t *testing.T) {
	// An empty PATH shows no external command is run before the refusal.
	t.Setenv("PATH", t.TempDir())
	code, stdout, stderr := runTagImage(t, "opencode2")

	wantStderr := "error: could not determine a registry path from the argument\n"
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr != wantStderr {
		t.Errorf("stderr = %q, want %q", stderr, wantStderr)
	}
}

func TestHelp(t *testing.T) {
	// Help wins wherever it appears among the options.
	for _, args := range [][]string{
		{"-h"},
		{"--help"},
		{"registry.example.com", "-h"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := runTagImage(t, args...)
			if code != 0 {
				t.Errorf("exit code = %d, want 0", code)
			}
			for _, want := range []string{
				"Tag the local opencode2:latest image",
				"Usage:\n  tag-image REGISTRY_PATH [--push]",
				"--push",
			} {
				if !strings.Contains(stdout, want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
		})
	}
}

func TestUsageError(t *testing.T) {
	cases := []struct {
		args []string
		msg  string
	}{
		{nil, "accepts 1 arg(s), received 0"},
		{[]string{"--bogus", "registry.example.com"}, "unknown flag: --bogus"},
		{[]string{"one", "two"}, "accepts 1 arg(s), received 2"},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			code, stdout, stderr := runTagImage(t, c.args...)
			want := "tag-image: " + c.msg + "\n" +
				"tag-image: run 'tag-image --help' for usage\n"
			if code != 2 {
				t.Errorf("exit code = %d, want 2", code)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if stderr != want {
				t.Errorf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}
