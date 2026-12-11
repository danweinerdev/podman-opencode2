package run

import (
	"os"
	"os/exec"

	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Execute runs `podman run <flags> <image> <command>` as a child and returns
// the status the launcher exits with: the child's (128+n when signal n
// killed it), or 130 when an interrupt arrived while it ran. A child process
// rather than exec, so the launcher can remove the agent-env file afterwards.
// SIGINT, SIGTERM and SIGHUP sent to the launcher are forwarded to the child
// (see ui.StartMain); the launcher waits for it either way, up to a second
// SIGINT.
func (l *Launch) Execute(command []string) int {
	argv := append([]string{"run"}, l.Flags...)
	argv = append(argv, l.Image)
	argv = append(argv, command...)
	cmd := exec.Command(l.Podman.Path, argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	release, err := ui.StartMain(cmd)
	if err != nil {
		ui.Die(err.Error())
		return 1
	}
	_ = cmd.Wait()
	if release() {
		return ui.InterruptExitCode
	}
	return host.ExitCode(cmd.ProcessState)
}
