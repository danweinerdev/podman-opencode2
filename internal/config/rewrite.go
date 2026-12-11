package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Entry is one top-level key of the sandbox config and its raw JSON value,
// in the order the file holds them.
type Entry struct {
	Key   string
	Value json.RawMessage
}

var errProviderSecretsType = errors.New("provider_secrets must be an array in .opencode-sandbox.json")

// LoadTopLevel reads the sandbox config at path as its top-level entries,
// keeping every key and value, unknown keys included, verbatim and in file
// order. A missing file, or a dangling symlink there, yields no entries and
// present == false.
func LoadTopLevel(path string) ([]Entry, bool, error) {
	if !lexists(path) {
		return nil, false, nil
	}
	if !isFile(path) {
		return nil, true, errors.New("sandbox config is not a regular file: " + path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, true, errors.New("unable to read sandbox config: " + path)
	}
	object, err := singleObject(raw, "sandbox config", path)
	if err != nil {
		return nil, true, err
	}
	dec := json.NewDecoder(bytes.NewReader(object))
	if _, err := dec.Token(); err != nil { // the opening {
		return nil, true, errors.New("sandbox config must be a JSON object: " + path)
	}
	var entries []Entry
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, true, errors.New("sandbox config must be a JSON object: " + path)
		}
		key, _ := keyToken.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, true, errors.New("sandbox config must be a JSON object: " + path)
		}
		entries = append(entries, Entry{Key: key, Value: value})
	}
	return entries, true, nil
}

// NewTopLevel is the sandbox config `secrets add` writes when none exists.
func NewTopLevel() []Entry {
	return []Entry{{Key: "schema_version", Value: json.RawMessage("1")}}
}

// ProviderSecretAdd appends name to the entries' provider_secrets, creating
// the list when the key is missing or null, and reports whether anything
// changed. A non-array list is an error. With a repeated key it works on the
// last one, the one the launcher reads (see setProviderSecrets).
func ProviderSecretAdd(entries []Entry, name string) ([]Entry, bool, error) {
	value, found := lastValue(entries, providerSecretsKey)
	if !found {
		return append(entries, Entry{Key: providerSecretsKey, Value: secretList(name)}), true, nil
	}
	if string(bytes.TrimSpace(value)) == "null" {
		return setProviderSecrets(entries, secretList(name)), true, nil
	}
	items, err := decodeRawArray(value)
	if err != nil {
		return entries, false, errProviderSecretsType
	}
	if indexOfSecret(items, name) >= 0 {
		return entries, false, nil
	}
	items = append(items, quoteSecret(name))
	return setProviderSecrets(entries, rawArray(items)), true, nil
}

// ProviderSecretRemove drops the first name from the entries'
// provider_secrets, deleting the key when that empties the list, and reports
// whether anything changed: removing a name that is not listed changes
// nothing. With a repeated key it works on the last one, as Add does.
func ProviderSecretRemove(entries []Entry, name string) ([]Entry, bool, error) {
	value, found := lastValue(entries, providerSecretsKey)
	if !found || string(bytes.TrimSpace(value)) == "null" {
		return entries, false, nil
	}
	items, err := decodeRawArray(value)
	if err != nil {
		return entries, false, errProviderSecretsType
	}
	position := indexOfSecret(items, name)
	if position < 0 {
		return entries, false, nil
	}
	items = append(items[:position], items[position+1:]...)
	if len(items) == 0 {
		return setProviderSecrets(entries, nil), true, nil
	}
	return setProviderSecrets(entries, rawArray(items)), true, nil
}

const providerSecretsKey = "provider_secrets"

// sameKey reports whether the decoder reads name as key: encoding/json
// matches object keys to struct fields case-insensitively, with the same
// folding as strings.EqualFold, so "Provider_Secrets" sets provider_secrets.
func sameKey(name, key string) bool { return strings.EqualFold(name, key) }

// lastValue is the value of the key's last occurrence, in any case variant:
// when a key repeats, the last value is the one the launcher's decoder keeps.
func lastValue(entries []Entry, key string) (json.RawMessage, bool) {
	for index := len(entries) - 1; index >= 0; index-- {
		if sameKey(entries[index].Key, key) {
			return entries[index].Value, true
		}
	}
	return nil, false
}

// setProviderSecrets leaves a single provider_secrets key, under that
// canonical name, holding value, in the position of the first occurrence in
// any case variant, and drops every other variant. A nil value drops every
// occurrence, so an earlier repeat cannot come back into effect.
func setProviderSecrets(entries []Entry, value json.RawMessage) []Entry {
	out := make([]Entry, 0, len(entries))
	placed := false
	for _, entry := range entries {
		if !sameKey(entry.Key, providerSecretsKey) {
			out = append(out, entry)
			continue
		}
		if !placed && value != nil {
			out = append(out, Entry{Key: providerSecretsKey, Value: value})
		}
		placed = true
	}
	return out
}

// indexOfSecret is the position of the first string item equal to name, or
// -1.
func indexOfSecret(items []json.RawMessage, name string) int {
	for position, item := range items {
		var text string
		if json.Unmarshal(item, &text) == nil && text == name {
			return position
		}
	}
	return -1
}

func secretList(name string) json.RawMessage {
	return rawArray([]json.RawMessage{quoteSecret(name)})
}

func quoteSecret(name string) json.RawMessage {
	encoded, _ := json.Marshal(name)
	return encoded
}

func decodeRawArray(value json.RawMessage) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(value, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func rawArray(items []json.RawMessage) json.RawMessage {
	encoded, _ := json.Marshal(items)
	return encoded
}

// Encode renders entries as `secrets add` writes the config: only
// provider_secrets differs from the file it came from, every other key and
// value, unknown keys included, sits in its original position, values are
// re-emitted with json.Indent at two spaces, and a trailing newline ends the
// file.
func Encode(entries []Entry) ([]byte, error) {
	var out bytes.Buffer
	if len(entries) == 0 {
		out.WriteString("{}\n")
		return out.Bytes(), nil
	}
	out.WriteString("{\n")
	for index, entry := range entries {
		encoded, err := marshalValue(entry.Value)
		if err != nil {
			return nil, fmt.Errorf("unable to render sandbox config: %v", err)
		}
		var indented bytes.Buffer
		if err := json.Indent(&indented, encoded, "  ", "  "); err != nil {
			return nil, fmt.Errorf("unable to render sandbox config: %v", err)
		}
		key, err := marshalString(entry.Key)
		if err != nil {
			return nil, fmt.Errorf("unable to render sandbox config: %v", err)
		}
		out.WriteString("  " + string(key) + ": ")
		out.Write(indented.Bytes())
		if index < len(entries)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("}\n")
	return out.Bytes(), nil
}

// marshalValue compacts one raw JSON value, without HTML escaping so the
// file's text survives as the user wrote it.
func marshalValue(value json.RawMessage) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// marshalString quotes one key the same way.
func marshalString(s string) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// beforeRename runs between writing the temporary file and renaming it into
// place. Tests use it to interrupt the write.
var beforeRename = func() {}

// Write atomically replaces the sandbox config at path, keeping the existing
// file's permission bits (0644 for a new file). When path is a symlink, the
// file it resolves to is replaced instead, from a temporary file in that
// file's directory, so the link, and a config shared through it, stay
// intact. A dangling symlink is refused.
func Write(path string, entries []Entry) error {
	body, err := Encode(entries)
	if err != nil {
		return errors.New("unable to write sandbox config: " + path)
	}
	target, err := writeTarget(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	// The temporary file is removed on return, and by the exit cleanups if a
	// signal ends the launcher while it exists; it is created with its
	// cleanup inside ui.Critical so no signal falls between the two.
	var tmp *os.File
	cancel := func() {}
	ui.Critical(func() {
		tmp, err = os.CreateTemp(filepath.Dir(target), filepath.Base(target)+".*")
		if err == nil {
			name := tmp.Name()
			cancel = ui.AtExit(func() { _ = os.Remove(name) })
		}
	})
	if err != nil {
		return errors.New("unable to write sandbox config: " + path)
	}
	tmpPath := tmp.Name()
	removeTmp := func() { _ = os.Remove(tmpPath) }
	defer func() {
		cancel()
		removeTmp()
	}()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return errors.New("unable to write sandbox config: " + path)
	}
	if err := tmp.Close(); err != nil {
		return errors.New("unable to write sandbox config: " + path)
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return errors.New("unable to write sandbox config: " + path)
	}
	beforeRename()
	if err := os.Rename(tmpPath, target); err != nil {
		return errors.New("unable to write sandbox config: " + path)
	}
	return nil
}

// writeTarget is the file Write replaces for path: path itself, or the file
// a symlink at path resolves to through any chain of links.
func writeTarget(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return path, nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("sandbox config is a dangling symlink: " + path)
	}
	if err != nil {
		return "", errors.New("unable to resolve the sandbox config symlink: " + path)
	}
	return resolved, nil
}
