package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// signalSuite is a nested-mode workspace whose launch writes an agent-env
// file under its own XDG_RUNTIME_DIR, so a test can see whether the launcher
// removed it.
type signalSuite struct {
	*suite
	workspace string
	runtime   string
	ready     string
	signalLog string
}

func newSignalSuite(t *testing.T, name string) *signalSuite {
	t.Helper()
	s := newSuite(t)
	ss := &signalSuite{
		suite:     s,
		workspace: s.mkdir(name),
		runtime:   s.mkdir(name + "-runtime"),
		ready:     s.dir(name + ".ready"),
		signalLog: s.dir(name + ".signals"),
	}
	s.writeJSON(filepath.Join(ss.workspace, ".opencode-sandbox.json"), map[string]any{
		"image":      "opencode2:test",
		"containers": "nested",
		"command":    []any{"/bin/true"},
		"env":        map[string]any{"set": map[string]any{"TZ": "UTC"}},
	})
	return ss
}

// start runs the launcher in the background with the extra environment. Its
// stderr goes to a file rather than a pipe, so waiting for the launcher does
// not also wait for a podman run that outlived it and holds the pipe open.
func (ss *signalSuite) start(extra map[string]string) (*exec.Cmd, *os.File) {
	ss.t.Helper()
	env := map[string]string{
		"XDG_RUNTIME_DIR":       ss.runtime,
		"PODMAN_RUN_SIGNAL_LOG": ss.signalLog,
	}
	for key, value := range extra {
		env[key] = value
	}
	cmd := exec.Command(launcherPath)
	cmd.Dir = ss.workspace
	cmd.Env = ss.baseEnv(env)
	stderr, err := os.Create(ss.dir("launcher.stderr"))
	if err != nil {
		ss.t.Fatal(err)
	}
	ss.t.Cleanup(func() { _ = stderr.Close() })
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		ss.t.Fatalf("start launcher: %v", err)
	}
	return cmd, stderr
}

func (ss *signalSuite) stderrText(stderr *os.File) string {
	raw, _ := os.ReadFile(stderr.Name())
	return string(raw)
}

// wait returns the launcher's exit code: its status, or 128+n when signal n
// killed it. A launcher still running after ten seconds is killed and fails
// the test.
func (ss *signalSuite) wait(cmd *exec.Cmd, stderr *os.File) int {
	ss.t.Helper()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		ss.t.Fatalf("the launcher did not exit; stderr:\n%s", ss.stderrText(stderr))
	}
	status := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if status.Signaled() {
		return 128 + int(status.Signal())
	}
	return status.ExitStatus()
}

// childPid waits for the held podman run to write its pid.
func (ss *signalSuite) childPid() int {
	ss.t.Helper()
	return ss.pidFrom(ss.ready)
}

// pidFrom waits for a held mock to write its pid to the ready file.
func (ss *signalSuite) pidFrom(ready string) int {
	ss.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		raw, err := os.ReadFile(ready)
		if err == nil && len(raw) > 0 {
			pid, err := strconv.Atoi(string(raw))
			if err != nil {
				ss.t.Fatalf("ready file: %q", raw)
			}
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	ss.t.Fatalf("the held child never started (%s)", filepath.Base(ready))
	return 0
}

// childGone waits up to five seconds for pid to stop existing, and kills it
// (failing the test) when it outlives the launcher.
func (ss *signalSuite) childGone(pid int) {
	ss.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	ss.t.Errorf("a child (pid %d) outlived the launcher", pid)
}

func (ss *signalSuite) noAgentEnvLeft() {
	ss.t.Helper()
	leftovers, _ := filepath.Glob(filepath.Join(ss.runtime, "*"))
	if len(leftovers) != 0 {
		ss.t.Errorf("the launcher left files behind in XDG_RUNTIME_DIR: %v", leftovers)
	}
}

func (ss *signalSuite) forwarded() []string {
	ss.t.Helper()
	return ss.maybeLines(ss.signalLog)
}

var signalCases = []struct {
	name string
	sig  syscall.Signal
}{
	{"INT", syscall.SIGINT},
	{"TERM", syscall.SIGTERM},
	{"HUP", syscall.SIGHUP},
}

// A signal that reaches the launcher before podman run starts (here during
// the git worktree checks, after the agent-env file is written) runs the exit
// cleanups and exits 128+n.
func TestSignalBeforeChildRunsCleanups(t *testing.T) {
	for _, tc := range signalCases {
		t.Run(tc.name, func(t *testing.T) {
			ss := newSignalSuite(t, "before-child-"+strings.ToLower(tc.name))
			cmd, stderr := ss.start(map[string]string{"GIT_SIGNAL_PARENT": tc.name})
			if code := ss.wait(cmd, stderr); code != 128+int(tc.sig) {
				t.Errorf("exit = %d, want %d; stderr:\n%s", code, 128+int(tc.sig), ss.stderrText(stderr))
			}
			ss.noAgentEnvLeft()
			if exists(ss.argvLog) {
				t.Error("podman run started after the signal")
			}
		})
	}
}

// A signal sent to the launcher while podman run is running is forwarded to
// it; the launcher waits for it, removes the agent-env file, and exits with
// its status (128+n as podman dies by the signal), or 130 for SIGINT.
func TestSignalForwardedToChild(t *testing.T) {
	for _, tc := range signalCases {
		t.Run(tc.name, func(t *testing.T) {
			ss := newSignalSuite(t, "forward-"+strings.ToLower(tc.name))
			cmd, stderr := ss.start(map[string]string{"PODMAN_RUN_HOLD": ss.ready})
			pid := ss.childPid()
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			code := ss.wait(cmd, stderr)
			ss.childGone(pid)
			if code != 128+int(tc.sig) {
				t.Errorf("exit = %d, want %d; stderr:\n%s", code, 128+int(tc.sig), ss.stderrText(stderr))
			}
			if got := ss.forwarded(); !sameStrings(got, []string{tc.name}) {
				t.Errorf("podman run received %q, want [%s]", got, tc.name)
			}
			ss.noAgentEnvLeft()
		})
	}
}

// A signal that reaches the launcher the moment podman run has started is
// forwarded too: forwarding is in place before the child exists.
func TestSignalRightAfterStartIsForwarded(t *testing.T) {
	for _, tc := range signalCases[1:] {
		t.Run(tc.name, func(t *testing.T) {
			ss := newSignalSuite(t, "after-start-"+strings.ToLower(tc.name))
			cmd, stderr := ss.start(map[string]string{
				"PODMAN_RUN_HOLD":          ss.ready,
				"PODMAN_RUN_SIGNAL_PARENT": tc.name,
			})
			code := ss.wait(cmd, stderr)
			if raw, err := os.ReadFile(ss.ready); err == nil {
				if pid, err := strconv.Atoi(string(raw)); err == nil {
					ss.childGone(pid)
				}
			}
			if code != 128+int(tc.sig) {
				t.Errorf("exit = %d, want %d; stderr:\n%s", code, 128+int(tc.sig), ss.stderrText(stderr))
			}
			if got := ss.forwarded(); !sameStrings(got, []string{tc.name}) {
				t.Errorf("podman run received %q, want [%s]", got, tc.name)
			}
			ss.noAgentEnvLeft()
		})
	}
}
