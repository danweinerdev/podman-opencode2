package main

import (
	"path/filepath"
	"testing"
)

// An empty argument in the configured command reaches podman as an empty
// argument, in its place.
func TestCommandKeepsEmptyArgument(t *testing.T) {
	s := newSuite(t)
	s.setConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"), map[string]any{
		"command": []any{"printf", "<%s><%s>", "", "end"},
	})
	s.ok(s.workspace, nil, opts{})
	runs := s.runs()
	if len(runs) != 1 {
		t.Fatalf("podman run calls = %d, want 1", len(runs))
	}
	argv := runs[0]
	want := []string{"opencode2:test", "printf", "<%s><%s>", "", "end"}
	if len(argv) < len(want) || !sameStrings(argv[len(argv)-len(want):], want) {
		t.Fatalf("podman run argv ends %q, want %q", argv, want)
	}

	s.setConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"), map[string]any{
		"command": []any{"printf", nil},
	})
	s.fails(s.workspace, "a null command element was accepted", nil, opts{}, "command entries must be strings")
}
