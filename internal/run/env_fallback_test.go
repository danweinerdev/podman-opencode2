package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// A $XDG_RUNTIME_DIR the launcher cannot create a directory in (a stale value
// naming a directory that is gone) falls back to the system temporary
// directory, with the same private modes.
func TestAgentEnvFileStaleRuntimeDir(t *testing.T) {
	tmp := realTemp(t)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(tmp, "gone"))
	path, err := writeAgentEnvFile([]byte("A=1\x00"))
	if err != nil {
		t.Fatalf("writeAgentEnvFile: %v", err)
	}
	t.Cleanup(ui.RunCleanups)
	dir := filepath.Dir(path)
	if filepath.Dir(dir) != tmp || !strings.HasPrefix(filepath.Base(dir), "opencode-container.") {
		t.Errorf("file location %s, want a directory under %s", path, tmp)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fileInfo.Mode().Perm() != 0o600 || dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("modes %v %v", fileInfo.Mode().Perm(), dirInfo.Mode().Perm())
	}
	ui.RunCleanups()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("agent-env directory survived cleanup: %v", err)
	}
}
