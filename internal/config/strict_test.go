package config

import (
	"path/filepath"
	"reflect"
	"testing"
)

// Every JSON file must hold exactly one top-level object: a top-level null
// or other non-object value, and any data after the object (a stray closing
// brace included), is "invalid <label>: <path>".
var notOneObject = []string{
	"null", " null\n", "1", `"x"`, "true", "[]",
	`{"mounts": []}}`, `{"mounts": []}]`, `{}}`, "{}\n}\n", `{} null`, `{}{}`,
}

func TestSandboxConfigMustBeOneObject(t *testing.T) {
	path := "/w/" + FileName
	for _, text := range notOneObject {
		if _, err := Parse([]byte(text), path); errText(err) != "invalid sandbox config: "+path {
			t.Errorf("Parse(%q) = %v", text, err)
		}
	}
}

func TestTopLevelMustBeOneObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	for _, text := range notOneObject {
		writeFile(t, path, text)
		if _, _, err := LoadTopLevel(path); errText(err) != "invalid sandbox config: "+path {
			t.Errorf("LoadTopLevel(%q) = %v", text, err)
		}
	}
}

func TestLocalOverlayMustBeOneObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), LocalFileName)
	for _, text := range notOneObject {
		writeFile(t, path, text)
		if _, err := LoadLocalMounts(path); errText(err) != "invalid local sandbox config: "+path {
			t.Errorf("LoadLocalMounts(%q) = %v", text, err)
		}
	}
}

func TestHostFileMustBeOneObject(t *testing.T) {
	for _, text := range notOneObject {
		if _, err := ParseSingleObject([]byte(text), "global aid config", "/p"); errText(err) != "invalid global aid config: /p" {
			t.Errorf("ParseSingleObject(%q) = %v", text, err)
		}
	}
}

// The overlay's mounts is an array: null is a wrong type, unlike an absent
// key, which means no entries.
func TestLocalOverlayMountsNull(t *testing.T) {
	path := filepath.Join(t.TempDir(), LocalFileName)
	writeFile(t, path, `{"mounts": null}`)
	if _, err := LoadLocalMounts(path); errText(err) != "local sandbox config mounts must be an array: "+path {
		t.Errorf("mounts null: %v", err)
	}
	writeFile(t, path, `{}`)
	if entries, err := LoadLocalMounts(path); err != nil || len(entries) != 0 {
		t.Errorf("absent mounts: %v %v", entries, err)
	}
}

// command keeps empty arguments; a null element is a wrong type. The other
// string lists still drop empty entries.
func TestCommandKeepsEmptyArguments(t *testing.T) {
	cfg := mustParse(t, `{"command": ["printf", "<%s><%s>", "", "end"], "capabilities": ["", "CHOWN"]}`)
	if want := []string{"printf", "<%s><%s>", "", "end"}; !reflect.DeepEqual([]string(cfg.Command), want) {
		t.Errorf("command = %q, want %q", cfg.Command, want)
	}
	if want := []string{"CHOWN"}; !reflect.DeepEqual(cfg.Capabilities, want) {
		t.Errorf("capabilities = %q, want %q", cfg.Capabilities, want)
	}
	for _, text := range []string{`{"command": ["a", null]}`, `{"command": [null]}`} {
		if got := parseErr(t, text); got != "command entries must be strings" {
			t.Errorf("%s: %s", text, got)
		}
	}
	if cfg := mustParse(t, `{"command": null}`); cfg.Command != nil {
		t.Errorf("command null = %q, want the default", cfg.Command)
	}
}
