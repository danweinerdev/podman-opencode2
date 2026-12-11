// Package host is every contact the launcher has with the host: external
// commands (id, git, podman, getsubids, the host opencode CLI), always found
// through PATH so tests can replace them, and host discovery (XDG paths, the
// global aid and Git configs, host agent state, the local provider catalog,
// subordinate ids, container-engine sockets) plus the non-strict realpath the
// overlap guards rely on.
//
// Errors carry the launcher's exact refusal text, without the program prefix.
package host

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// LookPath finds an executable through PATH, reporting whether one was found.
func LookPath(name string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	return path, true
}

// Podman runs the podman executable resolved once at startup.
type Podman struct {
	Path string
}

// RequireTools checks that git, id and podman are on PATH, in that order, and
// resolves podman to the path every later podman call uses.
func RequireTools() (*Podman, error) {
	for _, tool := range []string{"git", "id"} {
		if _, ok := LookPath(tool); !ok {
			return nil, errors.New(tool + " is required (install it and retry)")
		}
	}
	podman, ok := LookPath("podman")
	if !ok {
		return nil, errors.New("podman is required (install it and retry)")
	}
	return &Podman{Path: podman}, nil
}

// output runs a command with stdin and stderr closed off, returning its
// stdout and whether it ran and exited 0.
func output(name string, args ...string) ([]byte, bool, error) {
	cmd := exec.Command(name, args...)
	cmd.Stderr = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	err := ui.Run(cmd)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return out.Bytes(), false, nil
		}
		return nil, false, err
	}
	return out.Bytes(), true, nil
}

// ID runs `id <flag>` through PATH, so the host's own tooling identifies the
// user, and returns its output with surrounding whitespace removed.
func ID(flag string) (string, error) {
	out, ok, err := output("id", flag)
	if err != nil {
		return "", errors.New("id is required (used to identify the host user)")
	}
	if !ok {
		return "", errors.New("unable to run id " + flag)
	}
	return strings.TrimSpace(string(out)), nil
}

// Git runs `git -C <cwd> <args>` and returns its stdout with \r and \r\n line
// endings normalized to \n, or false when git fails or cannot run.
func Git(cwd string, args ...string) (string, bool) {
	out, ok, err := output("git", append([]string{"-C", cwd}, args...)...)
	if err != nil || !ok {
		return "", false
	}
	return lineText(out), true
}

// Quiet runs `podman <args>` with all output discarded and reports success.
func (p *Podman) Quiet(args ...string) bool {
	cmd := exec.Command(p.Path, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = nil
	return ui.Run(cmd) == nil
}

// lineText normalizes \r\n and lone \r line endings to \n.
func lineText(b []byte) string {
	s := string(b)
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// ImageLabel returns one label of a local image, or false when the image
// cannot be inspected or the label is empty or missing.
func (p *Podman) ImageLabel(image, label string) (string, bool) {
	out, ok, err := output(p.Path, "image", "inspect", "--format", `{{index .Labels "`+label+`"}}`, image)
	if err != nil || !ok {
		return "", false
	}
	value := lineText(out)
	for len(value) > 0 && value[len(value)-1] == '\n' {
		value = value[:len(value)-1]
	}
	return value, value != ""
}

// HostOpencodeCLI finds the host's OpenCode CLI: opencode2, else opencode.
func HostOpencodeCLI() (string, bool) {
	if path, ok := LookPath("opencode2"); ok {
		return path, true
	}
	return LookPath("opencode")
}

// Getenv is os.Getenv; a seam for callers that take an environment lookup.
func Getenv(name string) string { return os.Getenv(name) }

// ExitCode maps a finished process to the shell's view of its status: the
// exit code, or 128+n when signal n killed it.
func ExitCode(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return state.ExitCode()
}
