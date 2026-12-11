package main

import (
	"bytes"
	"path/filepath"
	"testing"
)

// TestOwnedXDGNamesOnly asserts the reserved XDG names are exactly the ones
// the sandbox sets (XDG_CONFIG_HOME for the baked config, XDG_DATA_HOME and
// XDG_STATE_HOME for the data volume), while every other XDG name, such as
// XDG_RUNTIME_DIR pointed at a project's own /tmp, reaches the agent.
func TestOwnedXDGNamesOnly(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("xdg-names")
	runtime := s.mkdir("xdg-names-runtime")
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	hostEnv := map[string]string{"XDG_RUNTIME_DIR": runtime, "XDG_CACHE_HOME": "/host/cache"}

	// Engine-free: project values stay -e in argv.
	s.writeJSON(cfg, map[string]any{
		"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"},
		"env": map[string]any{
			"set":  map[string]any{"XDG_RUNTIME_DIR": "/tmp"},
			"pass": []any{"XDG_CACHE_HOME"},
		},
	})
	s.ok(workspace, nil, opts{env: hostEnv})
	argv := s.argv()
	s.hasLine(argv, "XDG_RUNTIME_DIR=/tmp", "argv")
	s.hasLine(argv, "XDG_CACHE_HOME", "argv")

	// Nested: the value is delivered through the agent environment file.
	s.writeJSON(cfg, map[string]any{
		"image": "opencode2:test", "containers": "nested", "command": []any{"/bin/true"},
		"env": map[string]any{"set": map[string]any{"XDG_RUNTIME_DIR": "/tmp"}},
	})
	s.forgetAgentEnv()
	s.ok(workspace, nil, opts{env: hostEnv})
	if !bytes.Contains(s.agentEnv(), []byte("XDG_RUNTIME_DIR=/tmp\x00")) {
		t.Fatalf("agent environment lacks XDG_RUNTIME_DIR=/tmp: %q", s.agentEnv())
	}

	// The names the sandbox owns stay refused, set or passed.
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		for _, env := range []map[string]any{
			{"set": map[string]any{name: "/elsewhere"}},
			{"pass": []any{name}},
		} {
			s.writeJSON(cfg, map[string]any{
				"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"}, "env": env,
			})
			s.fails(workspace, "accepted the sandbox-owned name "+name, nil,
				opts{env: map[string]string{name: "/host/value"}}, "reserved", name)
		}
	}
}
