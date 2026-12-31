package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustParse(t *testing.T, text string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(text), "/w/.opencode-sandbox.json")
	if err != nil {
		t.Fatalf("Parse(%s): %v", text, err)
	}
	return cfg
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func parseErr(t *testing.T, text string) string {
	t.Helper()
	_, err := Parse([]byte(text), "/w/.opencode-sandbox.json")
	return errText(err)
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)

	cfg, present, err := Load(path)
	if err != nil || present || cfg == nil {
		t.Fatalf("absent: %v %v %v", cfg, present, err)
	}

	if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
		t.Fatal(err)
	}
	_, present, err = Load(path)
	if !present || errText(err) != "sandbox config is not a regular file: "+path {
		t.Errorf("dangling symlink: %v %v", present, err)
	}
	_ = os.Remove(path)

	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err = Load(path)
	if errText(err) != "sandbox config is not a regular file: "+path {
		t.Errorf("directory: %v", err)
	}
	_ = os.Remove(path)

	writeFile(t, path, `{"image": "x", "image": "y", "unknown": {"deep": [1]}}`)
	cfg, present, err = Load(path)
	if err != nil || !present {
		t.Fatal(err)
	}
	if cfg.Image == nil || *cfg.Image != "y" {
		t.Errorf("a repeated key keeps its last value, got %#v", cfg.Image)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"\xff\xfe{\"command\": []}": "invalid sandbox config: /w/.opencode-sandbox.json",
		"\xef\xbb\xbf{}":            "invalid sandbox config: /w/.opencode-sandbox.json",
		`{"a": NaN}`:                "invalid sandbox config: /w/.opencode-sandbox.json",
		`{"a": Infinity}`:           "invalid sandbox config: /w/.opencode-sandbox.json",
		`{} {}`:                     "invalid sandbox config: /w/.opencode-sandbox.json",
		`":}`:                       "invalid sandbox config: /w/.opencode-sandbox.json",
		``:                          "invalid sandbox config: /w/.opencode-sandbox.json",
		`{"a": 1,}`:                 "invalid sandbox config: /w/.opencode-sandbox.json",
		`{'a':1}`:                   "invalid sandbox config: /w/.opencode-sandbox.json",
		`[]`:                        "invalid sandbox config: /w/.opencode-sandbox.json",
		`"x"`:                       "invalid sandbox config: /w/.opencode-sandbox.json",
	}
	for text, want := range cases {
		if got := parseErr(t, text); got != want {
			t.Errorf("Parse(%q) = %v, want %s", text, got, want)
		}
	}
}

// TestWrongTypes names the setting and the type it must be.
func TestWrongTypes(t *testing.T) {
	cases := map[string]string{
		`{"image": 1}`:                             "image must be a string",
		`{"image": false}`:                         "image must be a string",
		`{"workspace": []}`:                        "workspace must be a string",
		`{"workdir": 1}`:                           "workdir must be a string",
		`{"network": 2}`:                           "network must be a string",
		`{"seccomp": false}`:                       "seccomp must be a string",
		`{"seccomp": 1}`:                           "seccomp must be a string",
		`{"command": "x"}`:                         "command must be an array",
		`{"command": ["a", 1]}`:                    "command entries must be strings",
		`{"command": [true]}`:                      "command entries must be strings",
		`{"mounts": "x"}`:                          "mounts must be an array",
		`{"mounts": ["x"]}`:                        "mount entries must be objects",
		`{"mounts": [{"source": 5}]}`:              "mounts.source must be a string",
		`{"mounts": [{"target": []}]}`:             "mounts.target must be a string",
		`{"mounts": [{"read_only": "true"}]}`:      "mounts.read_only must be a boolean",
		`{"mounts": [{"create": 1}]}`:              "mounts.create must be a boolean",
		`{"env": []}`:                              "env must be an object",
		`{"env": {"pass": {}}}`:                    "env.pass must be an array",
		`{"env": {"pass": [1]}}`:                   "env.pass entries must be strings",
		`{"env": {"set": []}}`:                     "env.set must be an object",
		`{"env": {"set": {"A": 1}}}`:               "env.set.A must be a string",
		`{"env": {"set": {"A": true}}}`:            "env.set.A must be a string",
		`{"provider_secrets": "x"}`:                "provider_secrets must be an array",
		`{"provider_secrets": [{}]}`:               "provider_secrets entries must be strings",
		`{"persistence": 1}`:                       "persistence must be an object",
		`{"persistence": {"data_volume": []}}`:     "persistence.data_volume must be a string",
		`{"persistence": {"seed_credentials": 1}}`: "persistence.seed_credentials must be a boolean",
		`{"build": []}`:                            "build must be an object",
		`{"build": false}`:                         "build must be an object",
		`{"build": {"containerfile": 1}}`:          "build.containerfile must be a string",
		`{"build": {"context": ["x"]}}`:            "build.context must be a string",
		`{"build": {"args": {"Z": 1}}}`:            "build.args.Z must be a string",
		`{"build": {"ssh_agent": "true"}}`:         "build.ssh_agent must be a boolean",
		`{"build": {"ssh_agent": 1}}`:              "build.ssh_agent must be a boolean",
	}
	for text, wantErr := range cases {
		if got := parseErr(t, text); got != wantErr {
			t.Errorf("Parse(%q) = %v\nwant %s", text, got, wantErr)
		}
	}
}

// TestNullTakesTheDefault asserts null (and absence) mean the default, and
// that last-value wins for repeated keys.
func TestNullTakesTheDefault(t *testing.T) {
	cfg := mustParse(t, `{"schema_version": null, "image": null, "build": null, "workspace": null,
		"workdir": null, "containers": null, "mounts": null, "env": null, "provider_secrets": null,
		"persistence": null, "network": null, "capabilities": null, "seccomp": null,
		"runtime_args": null, "command": null}`)
	if cfg.ContainersMode() != ContainersNested {
		t.Error("null containers must default to nested")
	}
	if cfg.Persistence != nil || cfg.Env != nil || cfg.Build != nil {
		t.Error("null objects must stay unset")
	}
	if err := cfg.CheckSchemaVersion(); err != nil {
		t.Errorf("null schema_version: %v", err)
	}
	if cfg.Image != nil {
		t.Error("null image must be unset")
	}

	// Nulls inside the arrays take their defaults.
	cfg = mustParse(t, `{"mounts": [{"source": "s", "target": null, "read_only": null, "create": null}],
		"env": {"pass": ["A", null], "set": {"X": "1", "Y": null}},
		"provider_secrets": ["a", null], "persistence": {"data_volume": "v", "seed_credentials": null}}`)
	if cfg.Mounts[0].Target != nil || cfg.Mounts[0].ReadOnly || cfg.Mounts[0].Create {
		t.Errorf("null mount fields must default: %+v", cfg.Mounts[0])
	}
	if strings.Join(cfg.Env.Pass, ",") != "A" {
		t.Errorf("a null env.pass entry is dropped: %v", cfg.Env.Pass)
	}
	if len(cfg.Env.Set) != 1 || cfg.Env.Set["X"] != "1" {
		t.Errorf("a null env.set entry is dropped: %#v", cfg.Env.Set)
	}
	if strings.Join(cfg.ProviderSecrets, ",") != "a" {
		t.Errorf("a null provider_secrets entry is dropped: %v", cfg.ProviderSecrets)
	}
	if cfg.Persistence.SeedCredentials != nil {
		t.Error("a null seed_credentials takes its default")
	}
}

func TestSchemaVersion(t *testing.T) {
	cases := map[string]string{
		`{}`: "", `{"schema_version": 1}`: "", `{"schema_version": "1"}`: "",
		`{"schema_version": null}`:  "",
		`{"schema_version": 1.0}`:   "unsupported schema_version: 1.0",
		`{"schema_version": 2}`:     "unsupported schema_version: 2",
		`{"schema_version": true}`:  "unsupported schema_version: true",
		`{"schema_version": 0}`:     "unsupported schema_version: 0",
		`{"schema_version": [1]}`:   "unsupported schema_version: [1]",
		`{"schema_version": ""}`:    `unsupported schema_version: ""`,
		`{"schema_version": false}`: "unsupported schema_version: false",
	}
	for text, want := range cases {
		err := mustParse(t, text).CheckSchemaVersion()
		if (want == "" && err != nil) || (want != "" && errText(err) != want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
}

func TestContainersMode(t *testing.T) {
	cases := []struct {
		text string
		want ContainersMode
	}{
		{`{}`, ContainersNested},
		{`{"containers": null}`, ContainersNested},
		{`{"containers": true}`, ContainersNested},
		{`{"containers": "nested"}`, ContainersNested},
		{`{"containers": false}`, ContainersOff},
		{`{"containers": "host"}`, ContainersHost},
	}
	for _, c := range cases {
		if got := mustParse(t, c.text).ContainersMode(); got != c.want {
			t.Errorf("%s: %q", c.text, got)
		}
	}
	for _, text := range []string{`{"containers": "off"}`, `{"containers": 1}`, `{"containers": 0}`, `{"containers": "Host"}`, `{"containers": []}`, `{"containers": "true"}`, `{"containers": "false"}`} {
		if err := parseErr(t, text); err != `containers must be false, true, "host", or "nested"` {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestExpandHostVariables(t *testing.T) {
	vars := env(map[string]string{"A": "alpha", "EMPTY": "", "B_2": "b"})
	ok := map[string]string{
		"plain":            "plain",
		"${A}":             "alpha",
		"x${A}y${B_2}z":    "xalphaybz",
		"${UNSET:-fb}":     "fb",
		"${EMPTY:-fb}":     "fb",
		"${A:-fb}":         "alpha",
		"${UNSET:-}":       "",
		"${UNSET:-a:-b}":   "a:-b",
		"${UNSET:-x}y}":    "xy}",
		"${UNSET:-{x}":     "{x",
		"cost: $$5":        "cost: $5",
		"$$$$":             "$$",
		"$${A}":            "${A}",
		"}{":               "}{",
		"é${A}":            "éalpha",
		"/mnt/literal$$tg": "/mnt/literal$tg",
	}
	for in, want := range ok {
		got, err := ExpandHostVariables(in, "env.set.TZ", vars)
		if err != nil || got != want {
			t.Errorf("expand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	hint := " (use ${NAME}, ${NAME:-fallback}, or $$ for a literal $)"
	bad := map[string]string{
		"bare $NAME":   `env.set.TZ: malformed variable expansion in "bare $NAME"` + hint,
		"trailing $":   `env.set.TZ: malformed variable expansion in "trailing $"` + hint,
		"${1BAD}":      `env.set.TZ: malformed variable expansion in "${1BAD}"` + hint,
		"${UNCLOSED":   `env.set.TZ: malformed variable expansion in "${UNCLOSED"` + hint,
		"${}":          `env.set.TZ: malformed variable expansion in "${}"` + hint,
		"${A-x}":       `env.set.TZ: malformed variable expansion in "${A-x}"` + hint,
		"${ A}":        `env.set.TZ: malformed variable expansion in "${ A}"` + hint,
		"it's $":       `env.set.TZ: malformed variable expansion in "it's $"` + hint,
		"${A}$":        `env.set.TZ: malformed variable expansion in "${A}$"` + hint,
		"${UNSET}":     "env.set.TZ: ${UNSET} is not set",
		"${EMPTY}":     "env.set.TZ: ${EMPTY} is not set",
		"x${UNSET}${}": "env.set.TZ: ${UNSET} is not set",
	}
	for in, want := range bad {
		_, err := ExpandHostVariables(in, "env.set.TZ", vars)
		if errText(err) != want {
			t.Errorf("expand(%q) = %v, want %s", in, err, want)
		}
	}
}

func TestExpandVariables(t *testing.T) {
	cfg := mustParse(t, `{"mounts": [{"source": ".", "target": "/m/${T:-t}"}, {"source": "o"}],
		"env": {"set": {"Z": "${S}", "B": "$$"}}}`)
	if err := cfg.ExpandVariables(env(map[string]string{"S": "src"})); err != nil {
		t.Fatal(err)
	}
	if cfg.Mounts[0].Target == nil || *cfg.Mounts[0].Target != "/m/t" {
		t.Errorf("mount expansion: %#v", cfg.Mounts[0])
	}
	if cfg.Env.Set["Z"] != "src" || cfg.Env.Set["B"] != "$" {
		t.Errorf("env.set expansion: %#v", cfg.Env.Set)
	}

	cfg = mustParse(t, `{"mounts": [{"source": ".", "target": "/mnt/${1BAD}"}], "env": {"set": {"TZ": "${MISSING}"}}}`)
	err := cfg.ExpandVariables(env(nil))
	if err == nil || !strings.HasPrefix(err.Error(), "mounts[0].target: malformed variable expansion") {
		t.Errorf("mount target error first: %v", err)
	}

	cfg = mustParse(t, `{"mounts": [{"source": "a"}], "env": {"set": {"TZ": "${MISSING}"}}}`)
	if err := cfg.ExpandVariables(env(nil)); errText(err) != "env.set.TZ: ${MISSING} is not set" {
		t.Errorf("env.set error: %v", err)
	}

	cfg = mustParse(t, `{"mounts": [{"source": "d", "target": "/m"}, {"source": "${NOPE}"}]}`)
	if err := cfg.ExpandVariables(env(nil)); errText(err) != "mounts[1].source: ${NOPE} is not set" {
		t.Errorf("merged expansion: %v", err)
	}
}

func TestParseSingleObject(t *testing.T) {
	ok := []string{"{}", " \n{\"a\": 1}\n", "{}\n"}
	for _, text := range ok {
		if _, err := ParseSingleObject([]byte(text), "global aid config", "/p"); err != nil {
			t.Errorf("ParseSingleObject(%q): %v", text, err)
		}
	}
	bad := []string{
		"\xef\xbb\xbf{}", "{ not json\n", "{}\n{}\n", "[]\n", "{}x", "\xff{}", `{"a": NaN}`, "",
		`{"provider": [1]}` + "\n" + "{}",
	}
	for _, text := range bad {
		if _, err := ParseSingleObject([]byte(text), "global aid config", "/p"); errText(err) != "invalid global aid config: /p" {
			t.Errorf("ParseSingleObject(%q) = %v", text, err)
		}
	}
}

func TestLoadLocalMounts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LocalFileName)

	entries, err := LoadLocalMounts(path)
	if err != nil || entries != nil {
		t.Fatalf("absent: %v %v", entries, err)
	}

	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMounts(path); errText(err) != "local sandbox config is not a regular file: "+path {
		t.Errorf("directory: %v", err)
	}
	_ = os.Remove(path)
	if err := os.Symlink(filepath.Join(dir, "nowhere"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMounts(path); errText(err) != "local sandbox config is not a regular file: "+path {
		t.Errorf("dangling symlink: %v", err)
	}
	_ = os.Remove(path)

	load := func(content string) ([]Mount, error) {
		t.Helper()
		writeFile(t, path, content)
		return LoadLocalMounts(path)
	}
	render := func(entries []Mount) string {
		encoded, _ := json.Marshal(entries)
		return string(encoded)
	}
	full := func(source, target string, readOnly, create bool) string {
		targetJSON := "null"
		if target != "" {
			targetJSON = `"` + target + `"`
		}
		return `{"source":"` + source + `","target":` + targetJSON + `,"read_only":` +
			strconv.FormatBool(readOnly) + `,"create":` + strconv.FormatBool(create) + `}`
	}

	good := map[string]string{
		`{}`:                                  `[]`,
		`{"mounts": []}`:                      `[]`,
		`{"mounts": ["src"]}`:                 "[" + full("src", "", false, false) + "]",
		`{"mounts": ["src:"]}`:                "[" + full("src", "", false, false) + "]",
		`{"mounts": ["src::ro"]}`:             "[" + full("src", "", true, false) + "]",
		`{"mounts": ["src:/t:ro,create"]}`:    "[" + full("src", "/t", true, true) + "]",
		`{"mounts": ["src:/t:create,ro"]}`:    "[" + full("src", "/t", true, true) + "]",
		`{"mounts": ["src:/t:,"]}`:            "[" + full("src", "/t", false, false) + "]",
		`{"mounts": ["src:/t:"]}`:             "[" + full("src", "/t", false, false) + "]",
		`{"mounts": ["src:/t:rw"]}`:           "[" + full("src", "/t", false, false) + "]",
		`{"mounts": ["src:/t:ro,ro"]}`:        "[" + full("src", "/t", true, false) + "]",
		`{"mounts": ["${HOME}/x:/t", "a:b"]}`: "[" + full("${HOME}/x", "/t", false, false) + "," + full("a", "b", false, false) + "]",
	}
	for content, want := range good {
		entries, err = load(content)
		if err != nil || render(entries) != want {
			t.Errorf("%s: %s %v; want %s", content, render(entries), err, want)
		}
	}

	bad := map[string]string{
		`{"mounts": ["a:b:c:d"]}`:               `local mounts[0] has too many ":" separators: a:b:c:d`,
		`{"mounts": ["a", ":b"]}`:               `local mounts[1] is missing a source: :b`,
		`{"mounts": [":"]}`:                     `local mounts[0] is missing a source: :`,
		`{"mounts": [""]}`:                      `local mounts[0] must be a "source:target:opts" string`,
		`{"mounts": [1]}`:                       `local mounts[0] must be a "source:target:opts" string`,
		`{"mounts": [null]}`:                    `local mounts[0] must be a "source:target:opts" string`,
		`{"mounts": [{"source": "a"}]}`:         `local mounts[0] must be a "source:target:opts" string`,
		`{"mounts": ["a:/t:ro,rw"]}`:            `local mounts[0] sets both ro and rw: a:/t:ro,rw`,
		`{"mounts": ["a:/t:x"]}`:                `local mounts[0] has an unknown option "x": a:/t:x`,
		`{"mounts": ["a:/t:RO"]}`:               `local mounts[0] has an unknown option "RO": a:/t:RO`,
		`{"mounts": ["a:/t:ro, rw"]}`:           `local mounts[0] has an unknown option " rw": a:/t:ro, rw`,
		`{"mounts": [1, "a:b"]}`:                `local mounts[0] must be a "source:target:opts" string`,
		`{"mounts": "a:/t"}`:                    "local sandbox config mounts must be an array: " + path,
		`{"mounts": false}`:                     "local sandbox config mounts must be an array: " + path,
		`{"mounts": {}}`:                        "local sandbox config mounts must be an array: " + path,
		`{"mounts": [], "zeta": 1, "alpha": 2}`: `local sandbox config only supports "mounts"; unknown: zeta`,
		`{"env": {}}`:                           `local sandbox config only supports "mounts"; unknown: env`,
		`{"mounts": ["a:b:c:d"], "extra": 1}`:   `local sandbox config only supports "mounts"; unknown: extra`,
		`[]`:                                    "invalid local sandbox config: " + path,
		"\xef\xbb\xbf{}":                        "invalid local sandbox config: " + path,
		`{"mounts": []} {}`:                     "invalid local sandbox config: " + path,
	}
	for content, want := range bad {
		_, err := load(content)
		if errText(err) != want {
			t.Errorf("%s: %v, want %s", content, err, want)
		}
	}
}

func TestMergeLocalMounts(t *testing.T) {
	local := []Mount{{Source: "L"}}
	cfg := mustParse(t, `{"mounts": [{"source": "C1"}, {"source": "C2"}]}`)
	cfg.MergeLocalMounts(local)
	if len(cfg.Mounts) != 3 || cfg.Mounts[0].Source != "C1" || cfg.Mounts[2].Source != "L" {
		t.Errorf("merge = %#v", cfg.Mounts)
	}
	// The merged array is a new slice: the committed entries are not aliased.
	before := append([]Mount{}, cfg.Mounts[:2]...)
	cfg.Mounts[1] = Mount{Source: "changed"}
	if before[1].Source != "C2" {
		t.Error("merge aliased the committed slices")
	}
	cfg = mustParse(t, `{"mounts": [{"source": "C"}]}`)
	cfg.MergeLocalMounts(nil)
	if len(cfg.Mounts) != 1 {
		t.Error("an empty overlay changed the config")
	}
}

func TestRewriteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	original := "{\n  \"schema_version\": 1,\n  \"image\": \"opencode2:test\",\n  \"provider_secrets\": [\n" +
		"    \"perplexity-api-key\"\n  ],\n  \"env\": {\n  \"set\":\n    {\n    \"TZ\": \"Zürich\"\n  }\n},\n" +
		"  \"ratio\": 1.50, \"big\": 12345678901234567890, \"z\": {}, \"w\": [],\n" +
		"  \"unknown key <>&\": \"kept\",  \"network\": \"none\"\n}"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	// A messy but valid layout to prove only provider_secrets changes.
	entries, _, err := LoadTopLevel(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, changed, err := ProviderSecretAdd(entries, "together-api-key")
	if err != nil || !changed {
		t.Fatalf("add: %v %v", changed, err)
	}
	if _, changedAgain, err2 := ProviderSecretAdd(entries, "together-api-key"); changedAgain || err2 != nil {
		t.Errorf("second add changed the config: %v %v", changedAgain, err2)
	}
	if err := syscall.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, entries); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want := "{\n  \"schema_version\": 1,\n  \"image\": \"opencode2:test\",\n  \"provider_secrets\": [\n" +
		"    \"perplexity-api-key\",\n    \"together-api-key\"\n  ],\n" +
		"  \"env\": {\n    \"set\": {\n      \"TZ\": \"Zürich\"\n    }\n  },\n" +
		"  \"ratio\": 1.50,\n  \"big\": 12345678901234567890,\n  \"z\": {},\n  \"w\": [],\n" +
		"  \"unknown key <>&\": \"kept\",\n  \"network\": \"none\"\n}\n"
	if string(got) != want {
		t.Errorf("rewrite:\n%s\nwant\n%s", got, want)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, FileName+".*"))
	if len(leftovers) != 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}

	for _, name := range []string{"perplexity-api-key", "together-api-key"} {
		var changedAgain bool
		entries, changedAgain, err = ProviderSecretRemove(entries, name)
		if err != nil || !changedAgain {
			t.Fatalf("remove %s: %v %v", name, err, changedAgain)
		}
	}
	if _, found := lastValue(entries, "provider_secrets"); found {
		t.Error("emptied provider_secrets must be dropped")
	}
	if _, _, err = ProviderSecretRemove(entries, "x"); err != nil {
		t.Error("removing an absent entry changed the config")
	}
}

func TestNewConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	entries := NewTopLevel()
	entries, changed, err := ProviderSecretAdd(entries, "openai-api-key")
	if err != nil || !changed {
		t.Fatal(err)
	}
	old := setUmask(0o022)
	defer setUmask(old)
	if err := Write(path, entries); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "{\n  \"schema_version\": 1,\n  \"provider_secrets\": [\n    \"openai-api-key\"\n  ]\n}\n" {
		t.Errorf("new file = %q", got)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o644 {
		t.Errorf("new file mode = %v", info.Mode().Perm())
	}
}

// TestTopLevelKeepsOrderAndUnknownKeys asserts the rewrite changes only
// provider_secrets and keeps every other key, unknown keys included, in its
// original top-level position.
func TestTopLevelKeepsOrderAndUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	writeFile(t, path, `{"b": {"x": null}, "provider_secrets": null, "a": [1, {"k": "v"}]}`)
	entries, _, err := LoadTopLevel(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, changed, err := ProviderSecretAdd(entries, "a")
	if err != nil || !changed {
		t.Fatal(err)
	}
	body, err := Encode(entries)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"b\": {\n    \"x\": null\n  },\n  \"provider_secrets\": [\n    \"a\"\n  ],\n" +
		"  \"a\": [\n    1,\n    {\n      \"k\": \"v\"\n    }\n  ]\n}\n"
	if string(body) != want {
		t.Errorf("encoded:\n%s\nwant\n%s", body, want)
	}

	// Remove: the first match goes; a non-array list is refused.
	if err := Write(path, entries); err != nil {
		t.Fatal(err)
	}
	entries, _, err = LoadTopLevel(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, changed, err = ProviderSecretRemove(entries, "a")
	if err != nil || !changed {
		t.Fatal(err)
	}
	if _, found := lastValue(entries, "provider_secrets"); found {
		t.Error("emptied provider_secrets must drop its key")
	}
	if _, changed, err2 := ProviderSecretRemove(entries, "nope"); changed || err2 != nil {
		t.Errorf("remove absent: %v %v", changed, err2)
	}
	writeFile(t, path, `{"provider_secrets": false, "keep": 1}`)
	entries, _, err = LoadTopLevel(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := ProviderSecretAdd(entries, "x"); err == nil || changed {
		t.Errorf("false list: %v %v", changed, err)
	}
	if _, changed, err := ProviderSecretRemove(entries, "x"); err == nil || changed {
		t.Errorf("false list: %v %v", changed, err)
	}
}

func setUmask(mask int) int { return syscall.Umask(mask) }

func TestSplitLocalMountSpec(t *testing.T) {
	cases := map[string][]string{
		"src":                         {"src"},
		"src:/t:ro":                   {"src", "/t", "ro"},
		"${HOME}/x:/t":                {"${HOME}/x", "/t"},
		"${CACHE:-/var/cache}:/c:ro":  {"${CACHE:-/var/cache}", "/c", "ro"},
		"${A:-a:b}:${B:-/b:c}:create": {"${A:-a:b}", "${B:-/b:c}", "create"},
		"$${X:-y}:/t":                 {"$${X", "-y}", "/t"},
		"${UNCLOSED:-a:b":             {"${UNCLOSED:-a:b"},
		"a:b:c:d":                     {"a", "b", "c", "d"},
	}
	for spec, want := range cases {
		got := splitLocalMountSpec(spec)
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("splitLocalMountSpec(%q) = %q, want %q", spec, got, want)
		}
	}
}

func TestLocalMountFallbackExpansion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LocalFileName)
	writeFile(t, path, `{"mounts": ["${OVERLAY_SRC:-/srv/data}:${OVERLAY_DST:-/mnt/data}:ro"]}`)
	mounts, err := LoadLocalMounts(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(mounts) != 1 || mounts[0].Source != "${OVERLAY_SRC:-/srv/data}" ||
		mounts[0].Target == nil || *mounts[0].Target != "${OVERLAY_DST:-/mnt/data}" || !mounts[0].ReadOnly {
		t.Fatalf("unexpected overlay entry: %+v", mounts)
	}
}
