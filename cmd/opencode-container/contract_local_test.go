package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localOverlay is the overlay filename, written out literally so the tests
// pin the name users put on disk.
const localOverlay = ".opencode-sandbox.local.json"

func (s *suite) writeOverlay(workspace string, document any) {
	s.t.Helper()
	s.writeJSON(filepath.Join(workspace, localOverlay), document)
}

// TestLocalSandboxMounts ports the new .opencode-sandbox.local.json coverage:
// the overlay applies with and without a committed config.
func TestLocalSandboxMounts(t *testing.T) {
	// No committed config at all: the overlay alone still launches.
	s := newSuite(t)
	workspace := s.mkdir("overlay-no-config")
	if err := os.MkdirAll(filepath.Join(workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeOverlay(workspace, map[string]any{"mounts": []any{"data:/mnt/data"}})
	s.ok(workspace, nil, opts{})
	s.hasLine(s.argv(), filepath.Join(workspace, "data")+":/mnt/data", "argv")

	// Alongside a committed config: both sets mount.
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{"mounts": []any{}})
	if err := os.MkdirAll(filepath.Join(s.workspace, "local"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"local:/mnt/local"}})
	s.ok(s.workspace, nil, opts{})
	s.hasLine(s.argv(), filepath.Join(s.workspace, "local")+":/mnt/local", "argv")
}

// TestLocalSandboxMountOrder asserts the overlay's mounts follow the committed
// ones in argv, in file order.
func TestLocalSandboxMountOrder(t *testing.T) {
	s := newSuite(t)
	for _, name := range []string{"one", "two", "three"} {
		if err := os.MkdirAll(filepath.Join(s.workspace, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{
		"mounts": []any{
			map[string]any{"source": "one", "target": "/mnt/one"},
			map[string]any{"source": "two", "target": "/mnt/two"},
		},
	})
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"three:/mnt/three"}})
	s.ok(s.workspace, nil, opts{})
	argv := s.argv()
	first := argvIndex(argv, filepath.Join(s.workspace, "one")+":/mnt/one")
	second := argvIndex(argv, filepath.Join(s.workspace, "two")+":/mnt/two")
	overlay := argvIndex(argv, filepath.Join(s.workspace, "three")+":/mnt/three")
	if first < 0 || second < 0 || overlay < 0 {
		t.Fatalf("missing a mount in argv:\n%s", strings.Join(argv, "\n"))
	}
	if first >= second || second >= overlay {
		t.Fatalf("mount order is %d, %d, %d; overlay must follow committed mounts", first, second, overlay)
	}
}

// TestLocalSandboxMountOptions asserts ro adds :ro, while rw and no option
// stay read-write, and create makes the source directory 0755 under the umask.
func TestLocalSandboxMountOptions(t *testing.T) {
	s := newSuite(t)
	if err := os.MkdirAll(filepath.Join(s.workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{
		"data:/mnt/ro:ro",
		"data:/mnt/rw:rw",
		"data:/mnt/plain",
		"created/deep:/mnt/created:create",
	}})
	expectedMode := expectedDirMode(t, s.tmp)
	s.ok(s.workspace, nil, opts{})
	argv := s.argv()
	source := filepath.Join(s.workspace, "data")
	s.hasLine(argv, source+":/mnt/ro:ro", "argv")
	s.hasLine(argv, source+":/mnt/rw", "argv")
	s.hasLine(argv, source+":/mnt/plain", "argv")
	created := filepath.Join(s.workspace, "created", "deep")
	s.hasLine(argv, created+":/mnt/created", "argv")
	info, err := os.Stat(created)
	if err != nil || !info.IsDir() {
		t.Fatalf("create did not make the missing overlay source: %v", err)
	}
	if info.Mode().Perm() != expectedMode {
		t.Fatalf("created overlay source mode %#o != %#o", info.Mode().Perm(), expectedMode)
	}
}

// TestLocalSandboxMountDefaults asserts a missing target mirrors the source,
// a relative source resolves from the configured workspace, and ${VAR}
// expansion applies to overlay entries.
func TestLocalSandboxMountDefaults(t *testing.T) {
	s := newSuite(t)
	// Mirroring a source inside the workspace would make the target overlap the
	// workspace, which is refused; use an external source for the mirror.
	mirrored := s.mkdir("overlay-mirrored")
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{mirrored}})
	s.ok(s.workspace, nil, opts{})
	s.hasLine(s.argv(), mirrored+":"+mirrored, "argv")
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{mirrored + ":"}})
	s.ok(s.workspace, nil, opts{})
	s.hasLine(s.argv(), mirrored+":"+mirrored, "argv")

	// A relative source resolves from the configured workspace, not from the
	// directory holding the overlay.
	relativeWorkspace := s.mkdir("overlay-relative-workspace")
	if err := os.MkdirAll(filepath.Join(relativeWorkspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.setConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"), map[string]any{
		"workspace": relativeWorkspace,
	})
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"data:/mnt/data"}})
	s.ok(s.workspace, nil, opts{})
	s.hasLine(s.argv(), filepath.Join(relativeWorkspace, "data")+":/mnt/data", "argv")

	// ${VAR} expansion works in an overlay entry.
	external := s.mkdir("overlay-external")
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{
		"${OVL_SOURCE}:/mnt/${OVL_TARGET}",
	}})
	s.ok(s.workspace, nil, opts{env: map[string]string{
		"OVL_SOURCE": external,
		"OVL_TARGET": "expanded",
	}})
	s.hasLine(s.argv(), external+":/mnt/expanded", "argv")

	// ${VAR:-fallback} works too: the ":" inside an expansion is not a field
	// separator, and the "ro" option after it still applies.
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{
		"${OVL_UNSET_SOURCE:-" + external + "}:${OVL_UNSET_TARGET:-/mnt/fallback}:ro",
	}})
	s.ok(s.workspace, nil, opts{})
	s.hasLine(s.argv(), external+":/mnt/fallback:ro", "argv")
}

// TestLocalSandboxMountChecks asserts the normal mount checks apply: a system
// target and a protected host-state source are both refused.
func TestLocalSandboxMountChecks(t *testing.T) {
	s := newSuite(t)
	if err := os.MkdirAll(filepath.Join(s.workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"data:/usr"}})
	s.fails(s.workspace, "launcher accepted an overlay mount shadowing a system path", nil, opts{},
		"mount target", "shadows a container system path")

	home := s.mkdir("overlay-home")
	if err := os.MkdirAll(filepath.Join(home, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{
		filepath.Join(home, ".agents") + ":/mnt/state",
	}})
	s.fails(s.workspace, "launcher accepted an overlay mount source overlapping host state", nil,
		opts{env: map[string]string{"HOME": home}},
		"overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestLocalSandboxCommittedMounts asserts the overlay merges with a committed
// mounts key: null is fine, and a non-array value is refused.
func TestLocalSandboxCommittedMounts(t *testing.T) {
	s := newSuite(t)
	if err := os.MkdirAll(filepath.Join(s.workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{"mounts": nil})
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"data:/mnt/data"}})
	s.ok(s.workspace, nil, opts{})
	s.hasLine(s.argv(), filepath.Join(s.workspace, "data")+":/mnt/data", "argv")

	s.setConfig(cfg, map[string]any{"mounts": "x"})
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"data:/mnt/data"}})
	s.fails(s.workspace, "launcher accepted a non-array committed mounts with an overlay", nil, opts{},
		"mounts", "array")
}

// TestLocalSandboxRefusals asserts every overlay refusal, with a short stable
// phrase naming the cause and the field.
func TestLocalSandboxRefusals(t *testing.T) {
	s := newSuite(t)
	if err := os.MkdirAll(filepath.Join(s.workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(s.workspace, localOverlay)

	// Not a regular file: a directory and a dangling symlink.
	if err := os.Mkdir(overlay, 0o755); err != nil {
		t.Fatal(err)
	}
	s.fails(s.workspace, "launcher accepted a directory as the local sandbox config", nil, opts{},
		"local sandbox config", "regular file")
	if err := os.Remove(overlay); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(s.tmp, "missing-overlay"), overlay); err != nil {
		t.Fatal(err)
	}
	s.fails(s.workspace, "launcher accepted a dangling overlay symlink", nil, opts{},
		"local sandbox config", "regular file")
	if err := os.Remove(overlay); err != nil {
		t.Fatal(err)
	}

	// Invalid JSON, a BOM and trailing data all carry the file's label.
	for _, item := range []struct{ name, text string }{
		{"invalid JSON", "{ not json\n"},
		{"BOM", "\xef\xbb\xbf{}\n"},
		{"NaN", `{"mounts": [NaN]}` + "\n"},
		{"trailing data", "{}\n{}\n"},
	} {
		if err := os.WriteFile(overlay, []byte(item.text), 0o644); err != nil {
			t.Fatal(err)
		}
		s.fails(s.workspace, "launcher accepted an overlay with "+item.name, nil, opts{},
			"invalid local sandbox config")
	}

	// Unknown top-level key.
	if err := os.WriteFile(overlay, []byte(`{"extra": 1}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.fails(s.workspace, "launcher accepted an unknown overlay key", nil, opts{},
		"local sandbox config", "unknown", "extra")

	// mounts is not an array.
	if err := os.WriteFile(overlay, []byte(`{"mounts": "x"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.fails(s.workspace, "launcher accepted a non-array overlay mounts", nil, opts{},
		"mounts", "array")

	// A non-string or empty entry.
	for _, item := range []struct {
		name string
		body string
	}{
		{"non-string", `{"mounts": [1]}` + "\n"},
		{"empty", `{"mounts": [""]}` + "\n"},
	} {
		if err := os.WriteFile(overlay, []byte(item.body), 0o644); err != nil {
			t.Fatal(err)
		}
		s.fails(s.workspace, "launcher accepted an overlay entry that is "+item.name, nil, opts{},
			"local mounts[0]", "string")
	}

	// Too many separators, missing source, unknown option, and ro+rw.
	cases := []struct {
		name    string
		entry   string
		needles []string
	}{
		{"too many separators", "a:b:c:d", []string{"local mounts[0]", "too many"}},
		{"missing source", ":/mnt/x", []string{"local mounts[0]", "source"}},
		{"unknown option", "data:/mnt/x:bogus", []string{"local mounts[0]", "unknown option", "bogus"}},
		{"ro and rw", "data:/mnt/x:ro,rw", []string{"local mounts[0]", "ro", "rw"}},
	}
	for _, item := range cases {
		s.writeOverlay(s.workspace, map[string]any{"mounts": []any{item.entry}})
		s.fails(s.workspace, "launcher accepted an overlay entry with "+item.name, nil, opts{},
			item.needles...)
	}
}

// TestLocalSandboxSecretsAddUntouched asserts `secrets add` leaves the
// uncommitted overlay alone.
func TestLocalSandboxSecretsAddUntouched(t *testing.T) {
	s := newSuite(t)
	s.writeOverlay(s.workspace, map[string]any{"mounts": []any{"data:/mnt/data"}})
	overlay := filepath.Join(s.workspace, localOverlay)
	before, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(s.tmp, "overlay-key.txt")
	if err := os.WriteFile(keyFile, []byte("sk-overlay-key\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.ok(s.workspace, []string{"secrets", "add", "openai-api-key", "--in", keyFile},
		opts{env: map[string]string{"HOME": s.mkdir("overlay-secrets-home")}})
	after, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("secrets add rewrote the local overlay:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestLocalSandboxRefusalsDoNotRun asserts overlay refusals never reach podman
// run.
func TestLocalSandboxRefusalsDoNotRun(t *testing.T) {
	s := newSuite(t)
	if err := os.MkdirAll(filepath.Join(s.workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"data:/usr", ":/mnt/x", "data:/mnt/x:ro,rw"} {
		_ = os.Remove(s.argvLog)
		s.writeOverlay(s.workspace, map[string]any{"mounts": []any{entry}})
		s.run(s.workspace, nil, opts{})
		if exists(s.argvLog) {
			t.Fatalf("overlay entry %q reached podman run", entry)
		}
	}
}
