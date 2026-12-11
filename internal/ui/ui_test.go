package ui

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
)

// Once a signal has been forwarded to the running children, the launcher is
// on its way out: no further child starts.
func TestNoChildStartsAfterForwardedSignal(t *testing.T) {
	sleeper := exec.Command("/bin/sleep", "5")
	if _, err := Start(sleeper); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		exitMu.Lock()
		delete(children, sleeper.Process)
		pending, interrupts = 0, 0
		exitMu.Unlock()
	})
	handleSignal(syscall.SIGTERM)
	_ = sleeper.Wait()
	if status := sleeper.ProcessState.Sys().(syscall.WaitStatus); !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Errorf("the running child was not sent SIGTERM: %v", sleeper.ProcessState)
	}
	late := exec.Command("/bin/true")
	if _, err := Start(late); !errors.Is(err, ErrExiting) {
		t.Errorf("Start after a forwarded signal = %v, want ErrExiting", err)
	}
	if late.Process != nil {
		t.Error("a child started after the signal")
	}
}

// AtExit's cancel unregisters exactly its own cleanup.
func TestAtExitCancel(t *testing.T) {
	var ran []string
	AtExit(func() { ran = append(ran, "a") })
	cancel := AtExit(func() { ran = append(ran, "b") })
	AtExit(func() { ran = append(ran, "c") })
	cancel()
	RunCleanups()
	if len(ran) != 2 || ran[0] != "a" || ran[1] != "c" {
		t.Errorf("cleanups ran %q, want [a c]", ran)
	}
}
