// Package ui prints the launcher's messages (refusals and warnings on stderr,
// status lines on stdout, each prefixed with the program name) and owns how
// the process ends: exit-time cleanup, exit statuses, and the signals that
// end the launcher or are forwarded to its child.
package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"sync"
	"syscall"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

// The streams messages go to. Tests may replace them.
var (
	Stdout io.Writer = os.Stdout
	Stderr io.Writer = os.Stderr
)

type cleanup struct{ run func() }

var (
	cleanupMu sync.Mutex
	cleanups  []*cleanup
)

// AtExit registers a cleanup that runs, in registration order, when the
// launcher exits through Exit, Die or a signal. The returned cancel
// unregisters it, for a resource that is gone before the launcher exits.
func AtExit(f func()) (cancel func()) {
	entry := &cleanup{run: f}
	cleanupMu.Lock()
	cleanups = append(cleanups, entry)
	cleanupMu.Unlock()
	return func() {
		cleanupMu.Lock()
		defer cleanupMu.Unlock()
		if index := slices.Index(cleanups, entry); index >= 0 {
			cleanups = slices.Delete(cleanups, index, index+1)
		}
	}
}

// RunCleanups runs and forgets every registered cleanup.
func RunCleanups() {
	cleanupMu.Lock()
	pending := cleanups
	cleanups = nil
	cleanupMu.Unlock()
	for _, entry := range pending {
		entry.run()
	}
}

// exitMu serializes the launcher's end against the work that must not be cut
// in half: Critical sections and starting or releasing a child. Whoever ends
// the launcher takes it and never gives it back, so once an exit has begun no
// resource is created and no child is started.
var exitMu sync.Mutex

// The children the launcher is running, and the signals that arrived while
// any ran. Guarded by exitMu.
var (
	children   = map[*os.Process]bool{}
	pending    syscall.Signal // the first signal forwarded; 0 when none
	interrupts int            // SIGINTs forwarded
)

// exitLocked runs the cleanups and ends the process. The caller holds exitMu.
func exitLocked(code int) {
	RunCleanups()
	os.Exit(code)
}

// Exit runs the cleanups and ends the process. Tests may replace it. It must
// not be called inside Critical.
var Exit = func(code int) {
	exitMu.Lock()
	exitLocked(code)
}

// Critical runs f with the launcher's end held off: an exit, a signal's
// included, that starts while f runs waits for f to return. Creating a
// resource and registering its cleanup inside one Critical leaves no moment
// at which the launcher could end with the resource created but not yet
// cleaned up. f must not exit.
func Critical(f func()) {
	exitMu.Lock()
	defer exitMu.Unlock()
	f()
}

// InterruptExitCode is the status an interrupt (SIGINT) exits with.
const InterruptExitCode = 128 + int(syscall.SIGINT)

// HandleSignals takes over SIGINT, SIGTERM and SIGHUP for the rest of the
// run; call it first thing.
//
// With no child running, a signal runs the cleanups and exits 128+n (130 for
// SIGINT). While children run (see Start), it is forwarded to every one of
// them and the launcher waits for them: once the last one is released it
// exits 128+n for the first such signal, except that the main podman run's
// own status stands (see StartMain). A second SIGINT does not wait: it is
// forwarded too, and the launcher runs the cleanups and exits 130 at once,
// so a workload that ignores SIGINT cannot hold the launcher.
func HandleSignals() {
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		for sig := range signals {
			handleSignal(sig.(syscall.Signal))
		}
	}()
}

func handleSignal(sig syscall.Signal) {
	exitMu.Lock()
	if len(children) == 0 {
		exitLocked(128 + int(sig))
		return
	}
	// A child that has just finished cannot receive it; it is released
	// shortly and the pending signal then ends the launcher.
	for process := range children {
		_ = process.Signal(sig)
	}
	if pending == 0 {
		pending = sig
	}
	if sig == syscall.SIGINT {
		interrupts++
		if interrupts > 1 {
			exitLocked(InterruptExitCode)
			return
		}
	}
	exitMu.Unlock()
}

// ErrExiting is Start's refusal once a signal has been forwarded: the
// launcher is waiting for its children to end so it can exit, and starts
// nothing new.
var ErrExiting = errors.New("the launcher is exiting on a signal")

func startLocked(cmd *exec.Cmd) error {
	if pending != 0 {
		return ErrExiting
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	children[cmd.Process] = true
	return nil
}

// Start starts cmd as a child of the launcher. From the moment it exists,
// SIGINT, SIGTERM and SIGHUP are forwarded to it rather than ending the
// launcher; a signal handled while it starts waits and is forwarded once it
// runs. Call release once cmd has been waited for, on every path: when a
// signal was forwarded while children ran and this was the last of them,
// release runs the cleanups and exits 128+n instead of returning.
func Start(cmd *exec.Cmd) (release func(), err error) {
	exitMu.Lock()
	defer exitMu.Unlock()
	if err := startLocked(cmd); err != nil {
		return nil, err
	}
	process := cmd.Process
	return func() {
		exitMu.Lock()
		delete(children, process)
		if pending != 0 && len(children) == 0 {
			exitLocked(128 + int(pending))
			return
		}
		exitMu.Unlock()
	}, nil
}

// Run starts cmd with Start, waits for it, and releases it.
func Run(cmd *exec.Cmd) error {
	release, err := Start(cmd)
	if err != nil {
		return err
	}
	err = cmd.Wait()
	release()
	return err
}

// StartMain starts the main podman run like Start, except that a forwarded
// signal does not end the launcher on release: the launcher exits with the
// child's status. release reports whether an interrupt (SIGINT) arrived
// while it ran, in which case the launcher exits 130 instead.
func StartMain(cmd *exec.Cmd) (release func() (interrupted bool), err error) {
	exitMu.Lock()
	defer exitMu.Unlock()
	if err := startLocked(cmd); err != nil {
		return nil, err
	}
	process := cmd.Process
	return func() bool {
		exitMu.Lock()
		defer exitMu.Unlock()
		delete(children, process)
		interrupted := interrupts > 0
		pending, interrupts = 0, 0
		return interrupted
	}, nil
}

// ExitStatus is an error that ends the launcher with Code and no message,
// such as a failed podman build's status.
type ExitStatus struct {
	Code int
}

func (e *ExitStatus) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Warn prints "opencode-container: warning: <msg>" on stderr.
func Warn(msg string) { _, _ = fmt.Fprintf(Stderr, "%s: warning: %s\n", policy.Prog, msg) }

// Notice prints a one-off status or skip message on stderr, so a piped
// container command's stdout is unchanged.
func Notice(msg string) { _, _ = fmt.Fprintf(Stderr, "%s: %s\n", policy.Prog, msg) }

// Status prints "opencode-container: <msg>" on stdout.
func Status(msg string) { _, _ = fmt.Fprintf(Stdout, "%s: %s\n", policy.Prog, msg) }

// Die prints "opencode-container: <msg>" on stderr and exits 1.
func Die(msg string) {
	_, _ = fmt.Fprintf(Stderr, "%s: %s\n", policy.Prog, msg)
	Exit(1)
}

// DieErr is Die with an error's text.
func DieErr(err error) { Die(err.Error()) }
