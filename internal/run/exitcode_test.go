package run

import (
	"os/exec"
	"testing"
)

// A seeding step killed by a signal is reported with the shell's view of its
// status, 128+n, like every other status the launcher reports.
func TestExitedWithSignal(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "kill -9 $$")
	_ = cmd.Run()
	if got := exitedWith("auth list", cmd.ProcessState, []byte("\n  boom \n")); got != "auth list exited 137: boom" {
		t.Errorf("exitedWith = %q", got)
	}
}
