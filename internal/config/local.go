package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

var localMountOptions = map[string]bool{"ro": true, "rw": true, "create": true}

// localOverlay is the overlay's shape: its only key is mounts, a list of
// source[:target[:opts]] strings. The list and its entries are kept raw: an
// absent list means no entries while null is refused as a wrong type, and a
// non-string or empty entry is refused naming its index.
type localOverlay struct {
	Mounts json.RawMessage `json:"mounts"`
}

// LoadLocalMounts reads the local overlay at path and returns its mounts as
// ordinary config entries, so every mount check applies to them. A missing
// file yields no entries. Unknown keys are refused, as strictly as aid.json.
func LoadLocalMounts(path string) ([]Mount, error) {
	if !lexists(path) {
		return nil, nil
	}
	if !isFile(path) {
		return nil, errors.New("local sandbox config is not a regular file: " + path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("unable to read local sandbox config: " + path)
	}
	object, err := singleObject(raw, "local sandbox config", path)
	if err != nil {
		return nil, err
	}
	var overlay localOverlay
	dec := json.NewDecoder(bytes.NewReader(object))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&overlay); err != nil {
		if key, ok := unknownFieldName(err); ok {
			return nil, fmt.Errorf("local sandbox config only supports %q; unknown: %s", "mounts", key)
		}
		return nil, errors.New("invalid local sandbox config: " + path)
	}
	if overlay.Mounts == nil {
		return []Mount{}, nil
	}
	var items []json.RawMessage
	if string(overlay.Mounts) == "null" || json.Unmarshal(overlay.Mounts, &items) != nil {
		return nil, errors.New("local sandbox config mounts must be an array: " + path)
	}
	entries := make([]Mount, 0, len(items))
	for index, item := range items {
		entry, err := parseLocalMount(item, "local mounts["+strconv.Itoa(index)+"]")
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// unknownFieldName extracts the key from DisallowUnknownFields' refusal.
func unknownFieldName(err error) (string, bool) {
	const prefix = `json: unknown field "`
	text := err.Error()
	if !strings.HasPrefix(text, prefix) || len(text) < len(prefix)+1 {
		return "", false
	}
	text = text[len(prefix):]
	return strings.TrimSuffix(text, `"`), true
}

func parseLocalMount(item json.RawMessage, label string) (Mount, error) {
	var spec string
	if err := json.Unmarshal(item, &spec); err != nil || spec == "" {
		return Mount{}, errors.New(label + ` must be a "source:target:opts" string`)
	}
	parts := splitLocalMountSpec(spec)
	if len(parts) > 3 {
		return Mount{}, errors.New(label + ` has too many ":" separators: ` + spec)
	}
	if parts[0] == "" {
		return Mount{}, errors.New(label + " is missing a source: " + spec)
	}
	entry := Mount{Source: parts[0]}
	if len(parts) > 1 && parts[1] != "" {
		entry.Target = new(string)
		*entry.Target = parts[1]
	}
	if len(parts) > 2 {
		var options []string
		for _, option := range strings.Split(parts[2], ",") {
			if option != "" {
				options = append(options, option)
			}
		}
		has := map[string]bool{}
		for _, option := range options {
			if !localMountOptions[option] {
				return Mount{}, errors.New(label + " has an unknown option " + strconv.Quote(option) + ": " + spec)
			}
			has[option] = true
		}
		if has["ro"] && has["rw"] {
			return Mount{}, errors.New(label + " sets both ro and rw: " + spec)
		}
		if has["ro"] {
			entry.ReadOnly = true
		}
		if has["create"] {
			entry.Create = true
		}
	}
	return entry, nil
}

// splitLocalMountSpec splits an overlay entry on ":" separators that sit
// outside ${...} expansions, so "${NAME:-fallback}" stays one field. "$$" is a
// literal "$" and never opens an expansion; an unclosed "${" keeps the rest of
// the entry in one field and the expansion step reports it.
func splitLocalMountSpec(spec string) []string {
	var parts []string
	start, inside := 0, false
	for i := 0; i < len(spec); i++ {
		switch {
		case inside:
			if spec[i] == '}' {
				inside = false
			}
		case spec[i] == '$' && i+1 < len(spec) && spec[i+1] == '$':
			i++
		case spec[i] == '$' && i+1 < len(spec) && spec[i+1] == '{':
			inside = true
			i++
		case spec[i] == ':':
			parts = append(parts, spec[start:i])
			start = i + 1
		}
	}
	return append(parts, spec[start:])
}

// MergeLocalMounts appends the overlay's mounts after the configured ones. An
// overlay with no entries leaves the config untouched. Call it after the
// schema_version check and before ExpandVariables.
func (c *Config) MergeLocalMounts(local []Mount) {
	if len(local) == 0 {
		return
	}
	merged := make([]Mount, 0, len(c.Mounts)+len(local))
	merged = append(merged, c.Mounts...)
	merged = append(merged, local...)
	c.Mounts = merged
}
