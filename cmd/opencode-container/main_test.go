package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// emptyPath keeps every launch stubbed out of the real host tools: the unit
// tests here stop the launch before any external command runs.
func emptyPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func capture(t *testing.T) (*bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errBuf bytes.Buffer
	oldOut, oldErr := ui.Stdout, ui.Stderr
	ui.Stdout, ui.Stderr = &out, &errBuf
	t.Cleanup(func() { ui.Stdout, ui.Stderr = oldOut, oldErr })
	return &out, &errBuf
}

// TestHelpExitsZero asserts -h prints help on stdout and exits 0.
func TestHelpExitsZero(t *testing.T) {
	emptyPath(t)
	out, errBuf := capture(t)
	if code := launch([]string{"secrets", "add", "-h"}); code != 0 {
		t.Errorf("help exit = %d", code)
	}
	if !strings.HasPrefix(out.String(), "Create a Podman secret") || !strings.Contains(out.String(), "Usage:\n  opencode-container secrets add") || errBuf.Len() != 0 {
		t.Errorf("help output = %q / %q", out.String(), errBuf.String())
	}
}

// TestUsageErrorExitsTwo asserts the one usage-error format: the error, then
// the hint, on stderr, with exit 2.
func TestUsageErrorExitsTwo(t *testing.T) {
	emptyPath(t)
	out, errBuf := capture(t)
	if code := launch([]string{"build", "--forc"}); code != 2 {
		t.Errorf("usage exit = %d", code)
	}
	want := "opencode-container: unknown flag: --forc\nopencode-container: run 'opencode-container --help' for usage\n"
	if errBuf.String() != want || out.Len() != 0 {
		t.Errorf("usage output = %q / %q", out.String(), errBuf.String())
	}
}

// TestRefusalExitsOne asserts a refusal before any host command runs exits 1
// with the launcher's message.
func TestRefusalExitsOne(t *testing.T) {
	_, errBuf := capture(t)
	t.Setenv("PATH", t.TempDir())
	oldExit := ui.Exit
	defer func() { ui.Exit = oldExit }()
	type exited struct{ code int }
	ui.Exit = func(code int) { panic(exited{code}) }
	func() {
		defer func() {
			r := recover()
			e, ok := r.(exited)
			if !ok || e.code != 1 {
				t.Errorf("exit = %v", r)
			}
			if errBuf.String() != "opencode-container: git is required (install it and retry)\n" {
				t.Errorf("stderr = %q", errBuf.String())
			}
		}()
		launch(nil)
	}()
}

// TestMissingHelpHint asserts every usage error carries the --help hint.
func TestMissingHelpHint(t *testing.T) {
	emptyPath(t)
	_, errBuf := capture(t)
	launch([]string{"frobnicate"})
	want := "opencode-container: unknown command \"frobnicate\" (choose from run, shell, build, secrets)\n" +
		"opencode-container: run 'opencode-container --help' for usage\n"
	if errBuf.String() != want {
		t.Errorf("usage output = %q", errBuf.String())
	}
}

// TestNoSubcommandRunsTheDefault asserts a bare invocation runs the defaults.
func TestNoSubcommandRunsTheDefault(t *testing.T) {
	cmd, err := cli.Parse(nil)
	if err != nil || cmd.Subcommand != cli.Run {
		t.Errorf("bare invocation = %+v, %v", cmd, err)
	}
}
