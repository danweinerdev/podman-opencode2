package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSecretsSubcommand ports _secrets_subcommand.
func TestSecretsSubcommand(t *testing.T) {
	s := newSuite(t)
	_ = os.Remove(s.argvLog)
	_ = os.Remove(s.secretLog)
	_ = os.Remove(s.secretValueLog)
	workspace := s.mkdir("secrets-workspace")
	keyFile := filepath.Join(s.tmp, "api-key.txt")
	if err := os.WriteFile(keyFile, []byte("sk-test-key\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defaultHome := s.mkdir("default-home")
	env := map[string]string{"HOME": defaultHome}
	configPath := filepath.Join(workspace, ".opencode-sandbox.json")

	// add from a file: creates the secret over stdin (one trailing newline
	// dropped) and creates the workspace config with the opt-in.
	s.ok(workspace, []string{"secrets", "add", "openai-api-key", "--in", keyFile}, opts{env: env})
	s.hasLine(s.secretLines(), "create openai-api-key", "secret")
	if !bytes.Equal(s.secretValue(), []byte("sk-test-key")) {
		t.Fatalf("file secret value was not passed to podman verbatim: %q", s.secretValue())
	}
	if exists(s.argvLog) {
		t.Fatal("secrets add launched a container")
	}
	s.configEqual(configPath, map[string]any{
		"schema_version":   1,
		"provider_secrets": []any{"openai-api-key"},
	})

	// An existing secret is rejected before prompting, without touching the
	// config.
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	s.fails(workspace, "launcher accepted secrets add for an existing secret",
		[]string{"secrets", "add", "openai-api-key", "--in", keyFile},
		opts{env: map[string]string{"HOME": defaultHome, "AVAILABLE_SECRETS": "openai-api-key"}},
		"already exists")
	after, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("secrets add rewrote the config for an existing secret")
	}

	// Without --in and without a terminal the prompt is refused, not
	// silently read from stdin.
	s.fails(workspace, "launcher read a secret from non-tty stdin without --in",
		[]string{"secrets", "add", "deepseek-api-key"}, opts{env: env}, "--in")
	for _, line := range s.secretLines() {
		if line == "create deepseek-api-key" {
			t.Fatal("secrets add created a secret with no usable value source")
		}
	}

	// --in - reads the value from stdin; a newline-less file is verbatim.
	s.ok(workspace, []string{"secrets", "add", "deepseek-api-key", "--in", "-"},
		opts{env: env, input: []byte("sk-piped-key\n")})
	s.hasLine(s.secretLines(), "create deepseek-api-key", "secret")
	if !bytes.Equal(s.secretValue(), []byte("sk-piped-key")) {
		t.Fatalf("stdin secret value was not passed through: %q", s.secretValue())
	}
	rawFile := filepath.Join(s.tmp, "raw-key.txt")
	if err := os.WriteFile(rawFile, []byte("sk-no-newline"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.ok(workspace, []string{"secrets", "add", "groq-api-key", "--in", rawFile}, opts{env: env})
	if !bytes.Equal(s.secretValue(), []byte("sk-no-newline")) {
		t.Fatalf("newline-less file value was mangled: %q", s.secretValue())
	}
	s.configEqual(configPath, map[string]any{
		"schema_version":   1,
		"provider_secrets": []any{"openai-api-key", "deepseek-api-key", "groq-api-key"},
	})

	// Empty values and unknown names are rejected before any podman call.
	emptyFile := filepath.Join(s.tmp, "empty-key.txt")
	if err := os.WriteFile(emptyFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s.fails(workspace, "launcher accepted an empty secret value",
		[]string{"secrets", "add", "anthropic-api-key", "--in", emptyFile}, opts{env: env},
		"empty")
	s.fails(workspace, "launcher accepted an unknown secret name",
		[]string{"secrets", "add", "not-a-provider-key", "--in", keyFile}, opts{env: env},
		"unknown provider secret")
	for _, name := range []string{"anthropic-api-key", "not-a-provider-key"} {
		for _, line := range s.secretLines() {
			if line == "create "+name {
				t.Fatalf("secrets add created a secret for a rejected input: %s", name)
			}
		}
	}

	// The openapi-api-key alias normalizes to openai-api-key without
	// duplicating the config entry.
	s.ok(workspace, []string{"secrets", "add", "openapi-api-key", "--in", keyFile}, opts{env: env})
	if got := s.count(s.secretLines(), "create openai-api-key"); got != 2 {
		t.Fatalf("alias add created the canonical podman secret %d times", got)
	}
	s.configEqual(configPath, map[string]any{
		"schema_version":   1,
		"provider_secrets": []any{"openai-api-key", "deepseek-api-key", "groq-api-key"},
	})

	// remove: podman rm plus config cleanup; the last entry drops the key.
	s.ok(workspace, []string{"secrets", "remove", "openai-api-key"},
		opts{env: map[string]string{"HOME": defaultHome, "AVAILABLE_SECRETS": "openai-api-key"}})
	s.hasLine(s.secretLines(), "rm openai-api-key", "secret")
	s.configEqual(configPath, map[string]any{
		"schema_version":   1,
		"provider_secrets": []any{"deepseek-api-key", "groq-api-key"},
	})
	s.ok(workspace, []string{"secrets", "remove", "deepseek-api-key"},
		opts{env: map[string]string{"HOME": defaultHome, "AVAILABLE_SECRETS": "deepseek-api-key"}})
	s.ok(workspace, []string{"secrets", "remove", "groq-api-key"},
		opts{env: map[string]string{"HOME": defaultHome, "AVAILABLE_SECRETS": "groq-api-key"}})
	s.hasLine(s.secretLines(), "rm groq-api-key", "secret")
	s.configEqual(configPath, map[string]any{"schema_version": 1})

	// Removing a secret present in neither store is a clean no-op.
	s.ok(workspace, []string{"secrets", "remove", "cohere-api-key"}, opts{env: env})
	s.configEqual(configPath, map[string]any{"schema_version": 1})
	for _, line := range s.secretLines() {
		if line == "rm cohere-api-key" {
			t.Fatal("secrets remove called podman rm for an absent secret")
		}
	}

	// An existing config keeps every other key; the opt-in is the only edit.
	rich := map[string]any{
		"schema_version":   1,
		"image":            "opencode2:test",
		"workspace":        ".",
		"provider_secrets": []any{"perplexity-api-key"},
		"env":              map[string]any{"set": map[string]any{"TZ": "UTC"}},
		"network":          "none",
	}
	s.writeJSON(configPath, rich)
	s.ok(workspace, []string{"secrets", "add", "together-api-key", "--in", keyFile}, opts{env: env})
	expectedRich := map[string]any{}
	for key, value := range rich {
		expectedRich[key] = value
	}
	expectedRich["provider_secrets"] = []any{"perplexity-api-key", "together-api-key"}
	s.configEqual(configPath, expectedRich)
	s.ok(workspace, []string{"secrets", "remove", "together-api-key"},
		opts{env: map[string]string{"HOME": defaultHome, "AVAILABLE_SECRETS": "together-api-key"}})
	s.configEqual(configPath, rich)

	// A stale config entry (secret already gone) still gets cleaned up.
	beforeLog := s.secretLines()
	s.ok(workspace, []string{"secrets", "remove", "perplexity-api-key"}, opts{env: env})
	withoutSecrets := map[string]any{}
	for key, value := range rich {
		if key != "provider_secrets" {
			withoutSecrets[key] = value
		}
	}
	s.configEqual(configPath, withoutSecrets)
	if !sameStrings(s.secretLines(), beforeLog) {
		t.Fatal("stale entry removal called podman rm")
	}

	// "run --" keeps "secrets" a literal container command.
	s.ok(workspace, []string{"run", "--", "secrets", "add", "openai-api-key"}, opts{env: env})
	s.hasLine(s.argv(), "secrets", "argv")
	s.hasLine(s.argv(), "add", "argv")
	if got := s.count(s.secretLines(), "create openai-api-key"); got != 2 {
		t.Fatalf("run -- secrets must not invoke the secrets subcommand (%d creates)", got)
	}

	// The removed top-level launcher options are rejected by the parser.
	s.failsUsage(workspace, "launcher accepted a removed top-level launcher option",
		[]string{"--rebuild", "secrets", "add", "openai-api-key", "--in", keyFile}, opts{env: env},
		"--rebuild")

	// A bare secrets argument is a usage error.
	s.failsUsage(workspace, "launcher accepted a bare secrets subcommand",
		[]string{"secrets"}, opts{env: env}, "required")
}

// TestSeedCredentials ports _seed_credentials.
func TestSeedCredentials(t *testing.T) {
	s := newSuite(t)
	creds := `[{"type":"api","key":"fake-provider","access":"FAKE_CREDENTIAL_SENTINEL"}]`

	workspace := func(name string, persistence map[string]any) string {
		root := s.mkdir("seed-" + name)
		s.writeJSON(filepath.Join(root, ".opencode-sandbox.json"), map[string]any{
			"image": "opencode2:test", "workspace": ".", "containers": false,
			"command": []any{"/bin/true"}, "persistence": persistence,
		})
		return root
	}
	seedEnv := func(extra map[string]string) map[string]string {
		out := map[string]string{"PATH": s.controlledPath()}
		for key, value := range extra {
			out[key] = value
		}
		return out
	}
	pair := func(argv []string, flag, value, label string) {
		t.Helper()
		if !hasPair(argv, flag, value) {
			t.Fatalf("%s argv lacks %s %q: %v", label, flag, value, argv)
		}
	}
	assertOneShot := func(argv []string, volume, label string) {
		t.Helper()
		if len(argv) == 0 || argv[0] != "run" {
			t.Fatalf("%s is not a podman run: %v", label, argv)
		}
		for _, required := range []string{"--rm", "--userns=keep-id"} {
			if !contains(argv, required) {
				t.Fatalf("%s lacks %s: %v", label, required, argv)
			}
		}
		pair(argv, "--entrypoint", "", label)
		pair(argv, "--network", "none", label)
		pair(argv, "-v", volume+":/var/lib/opencode-data:U", label)
		pair(argv, "-e", "XDG_DATA_HOME=/var/lib/opencode-data", label)
		pair(argv, "-e", "XDG_STATE_HOME=/var/lib/opencode-data/state", label)
		if !contains(argv, "opencode2:test") {
			t.Fatalf("%s used the wrong image: %v", label, argv)
		}
	}

	// Off by default: a launch starts exactly one container, the main run,
	// and never asks the host CLI anything.
	s.installHostCLI("opencode2")
	s.forgetRuns()
	s.ok(workspace("off", map[string]any{"data_volume": "seed-off-volume"}), nil,
		opts{env: seedEnv(map[string]string{"HOST_EXPORT_STDOUT": creds})})
	if got := len(s.runs()); got != 1 {
		t.Fatalf("credential seeding ran without being enabled: %d runs", got)
	}
	if len(s.hostCliLines()) != 0 {
		t.Fatal("credential seeding exported host credentials without being enabled")
	}

	// Enabled against an empty store: export once, pipe those exact bytes
	// into the import container, then run the main container.
	s.forgetRuns()
	empty := workspace("empty", map[string]any{
		"data_volume": "seed-empty-volume", "seed_credentials": true,
	})
	proc := s.ok(empty, nil, opts{env: seedEnv(map[string]string{
		"HOST_EXPORT_STDOUT": creds,
		"AUTH_LIST_STDOUT":   "[]",
		"AUTH_IMPORT_STDERR": "Imported 1 credentials\n",
	})})
	runs := s.runs()
	if len(runs) != 3 {
		t.Fatalf("expected list, import and main runs; got %d: %v", len(runs), runs)
	}
	listing, importing, mainRun := runs[0], runs[1], runs[2]
	assertOneShot(listing, "seed-empty-volume", "credential list")
	if tail := listing[len(listing)-6:]; !sameStrings(tail,
		[]string{"opencode2", "--standalone", "auth", "list", "--format", "json"}) {
		t.Fatalf("credential list ran the wrong command: %v", listing)
	}
	if contains(listing, "-i") {
		t.Fatalf("credential list must not attach stdin: %v", listing)
	}
	assertOneShot(importing, "seed-empty-volume", "credential import")
	if tail := importing[len(importing)-4:]; !sameStrings(tail,
		[]string{"opencode2", "--standalone", "auth", "import"}) {
		t.Fatalf("credential import ran the wrong command: %v", importing)
	}
	if !contains(importing, "-i") {
		t.Fatalf("credential import must attach stdin: %v", importing)
	}
	if !bytes.Equal(s.authImportStdin(), []byte(creds)) {
		t.Fatal("the import container did not receive the export's exact bytes")
	}
	if !sameStrings(s.hostCliLines(), []string{"auth export"}) {
		t.Fatalf("unexpected host CLI invocation: %v", s.hostCliLines())
	}
	if mainRun[len(mainRun)-1] != "/bin/true" {
		t.Fatalf("the main run did not finish the launch: %v", mainRun)
	}
	if !strings.Contains(string(proc.stderr),
		"seeded OpenCode credentials from the host: Imported 1 credentials") {
		t.Fatalf("the launcher did not report the import summary:\n%s", proc.stderr)
	}
	// The credentials travel only through the pipe: never on a command
	// line, and never in the environment of any container.
	encoded, err := json.Marshal(runs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "FAKE_CREDENTIAL_SENTINEL") {
		t.Fatal("a credential value appeared in a container argument list")
	}
	envLog, err := os.ReadFile(s.envLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(envLog), "FAKE_CREDENTIAL_SENTINEL") {
		t.Fatal("a credential value appeared in a container environment")
	}

	// `opencode` is the fallback CLI name when `opencode2` is absent.
	s.forgetRuns()
	if err := os.Remove(filepath.Join(s.hostbin, "opencode2")); err != nil {
		t.Fatal(err)
	}
	s.installHostCLI("opencode")
	s.ok(workspace("fallback", map[string]any{
		"data_volume": "seed-fallback-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{
		"HOST_EXPORT_STDOUT": creds,
		"AUTH_LIST_STDOUT":   "[]",
		"AUTH_IMPORT_STDERR": "Imported 1 credentials\n",
	})})
	if !sameStrings(s.hostCliLines(), []string{"auth export"}) {
		t.Fatal("the fallback host CLI was not used")
	}
	if err := os.Remove(filepath.Join(s.hostbin, "opencode")); err != nil {
		t.Fatal(err)
	}

	// A store that already holds credentials is left alone: no export and
	// no import, and no message.
	s.installHostCLI("opencode2")
	s.forgetRuns()
	proc = s.ok(workspace("nonempty", map[string]any{
		"data_volume": "seed-nonempty-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{
		"HOST_EXPORT_STDOUT": creds,
		"AUTH_LIST_STDOUT":   `[{"type":"api","key":"fake-provider"}]`,
	})})
	if got := len(s.runs()); got != 2 {
		t.Fatalf("a non-empty credential store still seeded: %d runs", got)
	}
	if len(s.hostCliLines()) != 0 {
		t.Fatal("host credentials were exported for a non-empty store")
	}
	if exists(s.authImportStdinLog) {
		t.Fatal("a non-empty credential store still ran an import")
	}
	if strings.Contains(string(proc.stderr), "seeded OpenCode credentials") {
		t.Fatal("a non-empty credential store was reported as seeded")
	}

	// No host CLI: one notice, and the launch proceeds normally.
	s.forgetRuns()
	if err := os.Remove(filepath.Join(s.hostbin, "opencode2")); err != nil {
		t.Fatal(err)
	}
	proc = s.ok(workspace("no-cli", map[string]any{
		"data_volume": "seed-no-cli-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{"AUTH_LIST_STDOUT": "[]"})})
	if !strings.Contains(string(proc.stderr), "no host opencode2 or opencode CLI was found") {
		t.Fatalf("the launcher did not notice the missing host CLI:\n%s", proc.stderr)
	}
	if got := len(s.runs()); got != 2 {
		t.Fatalf("a missing host CLI changed the launch: %d runs", got)
	}
	if exists(s.authImportStdinLog) {
		t.Fatal("a missing host CLI still ran an import")
	}

	// An export failure warns once, naming the exit status and the first
	// stderr line, and never echoes the export's stdout.
	s.installHostCLI("opencode2")
	s.forgetRuns()
	proc = s.ok(workspace("export-fail", map[string]any{
		"data_volume": "seed-export-fail-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{
		"HOST_EXPORT_STDOUT": creds,
		"HOST_EXPORT_STDERR": "export service unavailable\nsecond line\n",
		"HOST_EXPORT_RC":     "1",
		"AUTH_LIST_STDOUT":   "[]",
	})})
	if !strings.Contains(string(proc.stderr), "auth export exited 1") {
		t.Fatal("an export failure did not report the exit status")
	}
	if !strings.Contains(string(proc.stderr), "export service unavailable") {
		t.Fatal("an export failure did not report its first stderr line")
	}
	if strings.Contains(string(proc.stderr), "second line") {
		t.Fatal("an export failure reported more than the first stderr line")
	}
	if strings.Contains(string(proc.stderr), "FAKE_CREDENTIAL_SENTINEL") {
		t.Fatal("an export failure echoed the export's stdout")
	}
	if strings.Contains(string(proc.stderr), "seeded OpenCode credentials") {
		t.Fatal("a failed export was reported as seeded")
	}
	if got := len(s.runs()); got != 3 {
		t.Fatalf("a failed export prevented the launch: %d runs", got)
	}

	// An import failure warns once and the launch continues.
	s.forgetRuns()
	proc = s.ok(workspace("import-fail", map[string]any{
		"data_volume": "seed-import-fail-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{
		"HOST_EXPORT_STDOUT": creds,
		"AUTH_LIST_STDOUT":   "[]",
		"AUTH_IMPORT_STDERR": "invalid credentials json\nsecond line\n",
		"AUTH_IMPORT_RC":     "1",
	})})
	if !strings.Contains(string(proc.stderr), "auth import exited 1") {
		t.Fatal("an import failure did not report the exit status")
	}
	if !strings.Contains(string(proc.stderr), "invalid credentials json") {
		t.Fatal("an import failure did not report its first stderr line")
	}
	if strings.Contains(string(proc.stderr), "second line") {
		t.Fatal("an import failure reported more than the first stderr line")
	}
	if strings.Contains(string(proc.stderr), "seeded OpenCode credentials") {
		t.Fatal("a failed import was reported as seeded")
	}

	// Unparseable list output warns once and skips the export.
	s.forgetRuns()
	proc = s.ok(workspace("bad-list", map[string]any{
		"data_volume": "seed-bad-list-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{
		"HOST_EXPORT_STDOUT": creds,
		"AUTH_LIST_STDOUT":   "not json",
	})})
	if !strings.Contains(string(proc.stderr), "auth list returned unparseable JSON") {
		t.Fatal("unparseable list output was not reported")
	}
	if len(s.hostCliLines()) != 0 {
		t.Fatal("host credentials were exported after unparseable list output")
	}
	if got := len(s.runs()); got != 2 {
		t.Fatalf("unparseable list output prevented the launch: %d runs", got)
	}

	// A failing list warns with its status and first stderr line.
	s.forgetRuns()
	proc = s.ok(workspace("list-fail", map[string]any{
		"data_volume": "seed-list-fail-volume", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{
		"AUTH_LIST_STDOUT": "",
		"AUTH_LIST_STDERR": "store error\nsecond line\n",
		"AUTH_LIST_RC":     "1",
	})})
	if !strings.Contains(string(proc.stderr), "auth list exited 1") {
		t.Fatal("a list failure did not report the exit status")
	}
	if !strings.Contains(string(proc.stderr), "store error") {
		t.Fatal("a list failure did not report its first stderr line")
	}
	if strings.Contains(string(proc.stderr), "second line") {
		t.Fatal("a list failure reported more than the first stderr line")
	}
	if got := len(s.runs()); got != 2 {
		t.Fatalf("a list failure prevented the launch: %d runs", got)
	}

	// Persistence disabled: one notice, and no seeding container.
	s.forgetRuns()
	proc = s.ok(workspace("disabled", map[string]any{
		"data_volume": "", "seed_credentials": true,
	}), nil, opts{env: seedEnv(map[string]string{"AUTH_LIST_STDOUT": "[]"})})
	if !strings.Contains(string(proc.stderr), "persistence.seed_credentials is ignored") {
		t.Fatal("seeding was not noticed as ignored without persistence")
	}
	if got := len(s.runs()); got != 1 {
		t.Fatalf("seeding ran without a data volume: %d runs", got)
	}

	// A null seed_credentials takes its default of false: never seeded.
	s.forgetRuns()
	s.ok(workspace("null-seed", map[string]any{
		"data_volume": "seed-null-volume", "seed_credentials": nil,
	}), nil, opts{env: seedEnv(map[string]string{"AUTH_LIST_STDOUT": "[]"})})
	if got := len(s.runs()); got != 1 {
		t.Fatalf("a null seed_credentials seeded: %d runs", got)
	}
	// Anything but a JSON boolean is refused before any container starts.
	invalid := []struct {
		name  string
		value any
	}{
		{"string", "true"},
		{"number", 1},
		{"array", []any{}},
		{"object", map[string]any{}},
	}
	for _, item := range invalid {
		s.forgetRuns()
		s.fails(workspace("invalid-"+item.name, map[string]any{
			"data_volume": "seed-invalid-volume", "seed_credentials": item.value,
		}), fmt.Sprintf("launcher accepted a %s persistence.seed_credentials", item.name),
			nil, opts{env: seedEnv(nil)}, "seed_credentials", "boolean")
		if len(s.runs()) != 0 {
			t.Fatal("a non-boolean seed_credentials still started a container")
		}
	}
}
