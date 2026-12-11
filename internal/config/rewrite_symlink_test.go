package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A symlinked config is edited in place: the link stays, the target file (at
// the end of a chain of links, relative or absolute) gets the new content
// and keeps its mode, and no temporary file is left in either directory.
func TestWriteThroughSymlink(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	shared := filepath.Join(root, "shared")
	for _, dir := range []string{workspace, shared} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(shared, "sandbox.json")
	writeFile(t, target, `{"provider_secrets": ["a"]}`)
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../shared/sandbox.json", filepath.Join(workspace, "middle.json")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace, FileName)
	if err := os.Symlink(filepath.Join(workspace, "middle.json"), path); err != nil {
		t.Fatal(err)
	}

	entries, _, err := LoadTopLevel(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, _, err = ProviderSecretAdd(entries, "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(path, entries); err != nil {
		t.Fatalf("Write: %v", err)
	}

	for _, link := range []string{path, filepath.Join(workspace, "middle.json")} {
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s is no longer a symlink", filepath.Base(link))
		}
	}
	got, _ := os.ReadFile(target)
	if want := "{\n  \"provider_secrets\": [\n    \"a\",\n    \"b\"\n  ]\n}\n"; string(got) != want {
		t.Errorf("target = %q, want %q", got, want)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o640 {
		t.Errorf("target mode = %v, want 0640", info.Mode().Perm())
	}
	for _, dir := range []string{workspace, shared} {
		if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.json.*")); len(leftovers) != 0 {
			t.Errorf("temporary files left: %v", leftovers)
		}
	}
}

// A dangling symlink is refused, naming the path; nothing is created.
func TestWriteDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.Symlink(filepath.Join(dir, "gone.json"), path); err != nil {
		t.Fatal(err)
	}
	err := Write(path, NewTopLevel())
	if errText(err) != "sandbox config is a dangling symlink: "+path {
		t.Errorf("Write = %v", err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Error("the dangling symlink was replaced")
	}
	if _, err := os.Lstat(filepath.Join(dir, "gone.json")); err == nil {
		t.Error("the link's target was created")
	}
}
