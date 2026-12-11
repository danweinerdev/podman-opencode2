package config

import (
	"path/filepath"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

func encoded(t *testing.T, entries []Entry) string {
	t.Helper()
	body, err := Encode(entries)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func topLevel(t *testing.T, text string) []Entry {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	writeFile(t, path, text)
	entries, _, err := LoadTopLevel(path)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// With a repeated provider_secrets key the rewrite works on the last one,
// which is the one the launcher reads, and writes a single key in the first
// one's position.
func TestProviderSecretsRepeatedKey(t *testing.T) {
	repeated := `{"provider_secrets": ["a"], "x": 1, "provider_secrets": ["b"]}`

	entries, changed, err := ProviderSecretAdd(topLevel(t, repeated), "c")
	if err != nil || !changed {
		t.Fatalf("add: %v %v", changed, err)
	}
	want := "{\n  \"provider_secrets\": [\n    \"b\",\n    \"c\"\n  ],\n  \"x\": 1\n}\n"
	if got := encoded(t, entries); got != want {
		t.Errorf("add c:\n%s\nwant\n%s", got, want)
	}

	if _, changed, err := ProviderSecretAdd(topLevel(t, repeated), "b"); changed || err != nil {
		t.Errorf("add of the read list's entry changed the config: %v %v", changed, err)
	}
	entries, changed, err = ProviderSecretAdd(topLevel(t, repeated), "a")
	if err != nil || !changed {
		t.Fatalf("add a: %v %v", changed, err)
	}
	want = "{\n  \"provider_secrets\": [\n    \"b\",\n    \"a\"\n  ],\n  \"x\": 1\n}\n"
	if got := encoded(t, entries); got != want {
		t.Errorf("add a:\n%s\nwant\n%s", got, want)
	}

	if _, changed, err := ProviderSecretRemove(topLevel(t, repeated), "a"); changed || err != nil {
		t.Errorf("remove of a shadowed entry changed the config: %v %v", changed, err)
	}
	entries, changed, err = ProviderSecretRemove(topLevel(t, repeated), "b")
	if err != nil || !changed {
		t.Fatalf("remove b: %v %v", changed, err)
	}
	// Emptying the read list drops every occurrence, so the shadowed one
	// does not come back into effect.
	if got := encoded(t, entries); got != "{\n  \"x\": 1\n}\n" {
		t.Errorf("remove b:\n%s", got)
	}

	entries, changed, err = ProviderSecretAdd(topLevel(t, `{"provider_secrets": ["a"], "provider_secrets": null}`), "b")
	if err != nil || !changed {
		t.Fatalf("add over null: %v %v", changed, err)
	}
	if got := encoded(t, entries); got != "{\n  \"provider_secrets\": [\n    \"b\"\n  ]\n}\n" {
		t.Errorf("add over null:\n%s", got)
	}
	if _, _, err := ProviderSecretAdd(topLevel(t, `{"provider_secrets": ["a"], "provider_secrets": 1}`), "b"); err == nil {
		t.Error("a non-array last provider_secrets was accepted")
	}
}

// Removing an entry that is not listed changes nothing, so the file is not
// rewritten.
func TestProviderSecretRemoveAbsent(t *testing.T) {
	for _, text := range []string{`{"provider_secrets": []}`, `{"provider_secrets": ["a"]}`, `{"provider_secrets": null}`, `{}`} {
		if _, changed, err := ProviderSecretRemove(topLevel(t, text), "x"); changed || err != nil {
			t.Errorf("%s: remove x changed = %v, %v", text, changed, err)
		}
	}
}

// An interrupt while the new config is being written leaves no temporary
// file: the temporary file is registered with the exit cleanups.
func TestWriteRegistersTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	var during []string
	beforeRename = func() {
		ui.RunCleanups() // what the interrupt handler runs before exiting
		during, _ = filepath.Glob(filepath.Join(dir, FileName+".*"))
	}
	t.Cleanup(func() { beforeRename = func() {} })
	_ = Write(path, NewTopLevel())
	if len(during) != 0 {
		t.Errorf("the exit cleanups left temporary files: %v", during)
	}
}
