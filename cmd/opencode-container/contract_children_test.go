package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// seedingWorkspace switches the signal suite's workspace to engine-free mode
// with credential seeding enabled, and returns the PATH that finds the mock
// host CLI.
func (ss *signalSuite) seedingWorkspace() string {
	ss.t.Helper()
	ss.writeJSON(filepath.Join(ss.workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"},
		"persistence": map[string]any{"data_volume": "children-volume", "seed_credentials": true},
	})
	ss.installHostCLI("opencode2")
	return ss.controlledPath()
}

func (ss *signalSuite) countForwarded(name string) int {
	return ss.count(ss.forwarded(), name)
}

// A SIGTERM or SIGHUP sent to the launcher during podman build is forwarded
// to the build; the launcher waits for it and exits 128+n without running a
// container.
func TestSignalForwardedToBuild(t *testing.T) {
	for _, tc := range signalCases[1:] {
		t.Run(tc.name, func(t *testing.T) {
			ss := newSignalSuite(t, "build-"+strings.ToLower(tc.name))
			context := ss.mkdir("build-context-" + strings.ToLower(tc.name))
			ss.writeJSON(filepath.Join(ss.workspace, ".opencode-sandbox.json"), map[string]any{
				"image":   "opencode2:test",
				"build":   map[string]any{"containerfile": filepath.Join(context, "Containerfile"), "context": context},
				"command": []any{"/bin/true"},
			})
			writeText(t, filepath.Join(context, "Containerfile"), "FROM scratch\n")
			cmd, stderr := ss.start(map[string]string{
				"PODMAN_IMAGE_EXISTS": "0",
				"PODMAN_BUILD_HOLD":   ss.ready,
			})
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
				t.Errorf("podman build received %q, want [%s]", got, tc.name)
			}
			if exists(ss.argvLog) {
				t.Error("a container ran after the build was signalled")
			}
		})
	}
}

// A signal during the credential listing container is forwarded to it; the
// launcher waits for it, exits 128+n, and starts nothing else.
func TestSignalForwardedToSeedListing(t *testing.T) {
	for _, tc := range signalCases[1:] {
		t.Run(tc.name, func(t *testing.T) {
			ss := newSignalSuite(t, "list-"+strings.ToLower(tc.name))
			path := ss.seedingWorkspace()
			cmd, stderr := ss.start(map[string]string{"PATH": path, "PODMAN_LIST_HOLD": ss.ready})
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
				t.Errorf("the listing container received %q, want [%s]", got, tc.name)
			}
			if got := len(ss.runs()); got != 1 {
				t.Errorf("podman run calls = %d, want only the listing", got)
			}
			if len(ss.hostCliLines()) != 0 {
				t.Error("the host CLI ran after the signal")
			}
		})
	}
}

// A signal while the host CLI's export pipes into the import container
// reaches both processes; the launcher waits for both and exits 128+n
// without the main run.
func TestSignalForwardedToSeedPipeline(t *testing.T) {
	for _, tc := range signalCases[1:] {
		t.Run(tc.name, func(t *testing.T) {
			ss := newSignalSuite(t, "pipeline-"+strings.ToLower(tc.name))
			path := ss.seedingWorkspace()
			exportReady := ss.dir("export.ready")
			cmd, stderr := ss.start(map[string]string{
				"PATH":               path,
				"AUTH_LIST_STDOUT":   "[]",
				"HOST_EXPORT_HOLD":   exportReady,
				"PODMAN_IMPORT_HOLD": ss.ready,
			})
			exporter, importer := ss.pidFrom(exportReady), ss.childPid()
			if err := cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			code := ss.wait(cmd, stderr)
			ss.childGone(exporter)
			ss.childGone(importer)
			if code != 128+int(tc.sig) {
				t.Errorf("exit = %d, want %d; stderr:\n%s", code, 128+int(tc.sig), ss.stderrText(stderr))
			}
			if got := ss.countForwarded(tc.name); got != 2 {
				t.Errorf("%s reached %d of the export and import processes, want 2 (%q)", tc.name, got, ss.forwarded())
			}
			if got := len(ss.runs()); got != 2 {
				t.Errorf("podman run calls = %d, want the listing and the import only", got)
			}
		})
	}
}

// The first SIGINT is forwarded and waited on; a workload that ignores it
// keeps the launcher waiting. A second SIGINT ends the launcher at once with
// 130 and its cleanups run.
func TestSecondInterruptExitsAtOnce(t *testing.T) {
	ss := newSignalSuite(t, "second-interrupt")
	cmd, stderr := ss.start(map[string]string{"PODMAN_RUN_HOLD": ss.ready, "PODMAN_RUN_IGNORE_INT": "1"})
	pid := ss.childPid()
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if syscall.Kill(cmd.Process.Pid, 0) != nil {
		t.Fatal("the launcher did not wait for the child after the first SIGINT")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(ss.runtime, "*")); len(leftovers) == 0 {
		t.Fatal("the cleanups ran while the launcher was still waiting for the child")
	}
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := ss.wait(cmd, stderr); code != 130 {
		t.Errorf("exit = %d, want 130; stderr:\n%s", code, ss.stderrText(stderr))
	}
	ss.noAgentEnvLeft()
}

func writeText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
