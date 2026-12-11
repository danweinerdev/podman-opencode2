package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// FirstLine is the first non-blank line of process output, trimmed, for a
// one-line report.
func FirstLine(raw []byte) string {
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func seedSkipped(msg string) { ui.Warn("credential seeding skipped: " + msg) }

func exitedWith(what string, state *os.ProcessState, stderr []byte) string {
	msg := what + " exited " + strconv.Itoa(host.ExitCode(state))
	if detail := FirstLine(stderr); detail != "" {
		msg += ": " + detail
	}
	return msg
}

var timeoutText = strconv.Itoa(int(policy.SeedCredentialsTimeout/time.Second)) + "s"

// waitTimeout waits for a started command, killing it after d. It reports
// whether the command finished in time.
func waitTimeout(cmd *exec.Cmd, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		_ = cmd.Process.Kill()
		<-done
		return false
	}
}

// seedFromHost copies every host OpenCode credential into a new project data
// volume. One-shot containers on the same image, user mapping (userns, the
// main run's --userns flag), data volume and XDG paths list the store and
// import into it; the host CLI's export goes straight into the import
// container's stdin and neither stream is printed. Any failure warns once and
// the launch continues.
func seedFromHost(podman *host.Podman, image, userns, mount string) {
	bootstrap := []string{
		"run", "--rm", userns, "--network", "none", "--entrypoint", "",
		"-v", mount,
		"-e", "XDG_DATA_HOME=" + policy.OpencodeDataMount,
		"-e", "XDG_STATE_HOME=" + policy.OpencodeDataMount + "/state",
	}
	timeout := policy.SeedCredentialsTimeout

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	listing := exec.CommandContext(ctx, podman.Path,
		append(append([]string{}, bootstrap...), image, "opencode2", "--standalone", "auth", "list", "--format", "json")...)
	listing.Stdin = os.Stdin
	var listOut, listErr bytes.Buffer
	listing.Stdout, listing.Stderr = &listOut, &listErr
	listing.WaitDelay = time.Second
	err := ui.Run(listing)
	if ctx.Err() != nil {
		seedSkipped("auth list timed out after " + timeoutText)
		return
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		seedSkipped("unable to run auth list: " + err.Error())
		return
	}
	if host.ExitCode(listing.ProcessState) != 0 {
		seedSkipped(exitedWith("auth list", listing.ProcessState, listErr.Bytes()))
		return
	}
	raw := bytes.TrimPrefix(listOut.Bytes(), []byte{0xef, 0xbb, 0xbf})
	var stored []json.RawMessage
	if err := json.Unmarshal(raw, &stored); err != nil {
		seedSkipped("auth list returned unparseable JSON")
		return
	}
	if len(stored) > 0 {
		return
	}

	cli, ok := host.HostOpencodeCLI()
	if !ok {
		ui.Notice("persistence.seed_credentials is enabled, but no host opencode2 or opencode CLI was found; skipping")
		return
	}

	pipeRead, pipeWrite, err := os.Pipe()
	if err != nil {
		seedSkipped("unable to run " + cli + " auth export: " + err.Error())
		return
	}
	exporter := exec.Command(cli, "auth", "export")
	exporter.Stdin, exporter.Stdout = os.Stdin, pipeWrite
	var exportErr bytes.Buffer
	exporter.Stderr = &exportErr
	exporter.WaitDelay = time.Second
	releaseExporter, err := ui.Start(exporter)
	if err != nil {
		_ = pipeRead.Close()
		_ = pipeWrite.Close()
		seedSkipped("unable to run " + cli + " auth export: " + err.Error())
		return
	}
	_ = pipeWrite.Close()

	importer := exec.Command(podman.Path,
		append(append([]string{}, bootstrap...), "-i", image, "opencode2", "--standalone", "auth", "import")...)
	importer.Stdin = pipeRead
	var importOut, importErr bytes.Buffer
	importer.Stdout, importer.Stderr = &importOut, &importErr
	importer.WaitDelay = time.Second
	releaseImporter, err := ui.Start(importer)
	if err != nil {
		_ = pipeRead.Close()
		_ = exporter.Process.Kill()
		_ = exporter.Wait()
		releaseExporter()
		seedSkipped("unable to run auth import: " + err.Error())
		return
	}
	// The import container holds the only reader now; it sees EOF when the
	// exporter exits.
	_ = pipeRead.Close()

	// Both run as tracked children: a signal reaches both, and the launcher
	// exits once both are released.
	importedInTime := waitTimeout(importer, timeout)
	releaseImporter()
	if !importedInTime {
		_ = exporter.Process.Kill()
		_ = exporter.Wait()
		releaseExporter()
		seedSkipped("auth import timed out after " + timeoutText)
		return
	}
	exportedInTime := waitTimeout(exporter, timeout)
	releaseExporter()
	if !exportedInTime {
		seedSkipped("auth export timed out after " + timeoutText)
		return
	}

	if host.ExitCode(exporter.ProcessState) != 0 {
		seedSkipped(exitedWith("auth export", exporter.ProcessState, exportErr.Bytes()))
		return
	}
	if host.ExitCode(importer.ProcessState) != 0 {
		seedSkipped(exitedWith("auth import", importer.ProcessState, importErr.Bytes()))
		return
	}
	summary := FirstLine(importOut.Bytes())
	if summary == "" {
		// The preview CLI writes its import summary to stderr.
		for _, line := range strings.Split(importErr.String(), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "Imported") {
				summary = strings.TrimSpace(line)
				break
			}
		}
	}
	if summary == "" {
		seedSkipped("auth import produced no summary line")
		return
	}
	ui.Notice("seeded OpenCode credentials from the host: " + summary)
}
