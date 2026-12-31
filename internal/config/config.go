// Package config loads and edits the workspace sandbox config
// (.opencode-sandbox.json) and its uncommitted local mounts overlay, decodes
// the strict single-object host JSON files the launcher reads from the host
// (global aid.json and the local provider catalog), expands ${VAR} host
// variables, and resolves the containers mode.
//
// Every file is decoded by encoding/json into types that mirror its schema:
// one UTF-8 top-level object with no trailing data, a byte order mark or
// NaN/Infinity refused as "invalid <label>: <path>", a repeated key last
// wins, and null or absent taking the default. A wrong type is refused naming
// the setting and the type it must be. Unknown keys are ignored in the
// sandbox config and refused in the overlay.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"unicode/utf8"
)

// FileName is the workspace sandbox config's name.
const FileName = ".opencode-sandbox.json"

// LocalFileName is the uncommitted, machine-local overlay next to the sandbox
// config.
const LocalFileName = ".opencode-sandbox.local.json"

// Config mirrors the sandbox config's schema. A missing or null setting
// leaves the field's zero value, which means its default.
type Config struct {
	SchemaVersion   json.RawMessage `json:"schema_version"`
	Image           *string         `json:"image"`
	Build           *Build          `json:"build"`
	Workspace       *string         `json:"workspace"`
	Workdir         *string         `json:"workdir"`
	Containers      Containers      `json:"containers"`
	Mounts          []Mount         `json:"mounts"`
	Env             *Env            `json:"env"`
	ProviderSecrets []string        `json:"provider_secrets"`
	Persistence     *Persistence    `json:"persistence"`
	Network         *string         `json:"network"`
	Capabilities    []string        `json:"capabilities"`
	Seccomp         *string         `json:"seccomp"`
	RuntimeArgs     []string        `json:"runtime_args"`
	Command         CommandList     `json:"command"`
}

// Build is the build block: which Containerfile and context build the image,
// the string-valued --build-arg settings, and whether the workspace opts in to
// SSH agent builds, which the user must also authorize with build --ssh-agent.
type Build struct {
	Containerfile *string `json:"containerfile"`
	Context       *string `json:"context"`
	Args          argMap  `json:"args"`
	SSHAgent      *bool   `json:"ssh_agent"`
}

// UnmarshalJSON decodes a build block. encoding/json decodes a repeated
// "build" into the value the earlier one left, so ssh_agent is cleared first:
// a last block without it means the default, off.
func (b *Build) UnmarshalJSON(data []byte) error {
	type fields Build // without this method
	b.SSHAgent = nil
	return json.Unmarshal(data, (*fields)(b))
}

// argMap is build.args: --build-arg names and values. A wrong type is refused
// naming the entry.
type argMap map[string]string

func (a *argMap) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.New("build.args must be an object")
	}
	out := make(argMap, len(raw))
	for key, value := range raw {
		if string(value) == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return fmt.Errorf("build.args.%s must be a string", key)
		}
		out[key] = text
	}
	*a = out
	return nil
}

// CommandList is the command setting: the container command's arguments,
// kept exactly, empty strings included. null takes the default; a null
// element is a wrong type, not a dropped entry.
type CommandList []string

func (c *CommandList) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*c = nil
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return errors.New("command must be an array")
	}
	out := make(CommandList, 0, len(items))
	for _, item := range items {
		var arg *string
		if err := json.Unmarshal(item, &arg); err != nil || arg == nil {
			return errors.New("command entries must be strings")
		}
		out = append(out, *arg)
	}
	*c = out
	return nil
}

// Mount is one extra bind mount.
type Mount struct {
	Source   string  `json:"source"`
	Target   *string `json:"target"`
	ReadOnly bool    `json:"read_only"`
	Create   bool    `json:"create"`
}

// Env is the project's environment: pass forwards host variables by name,
// set gives literal values (after ${VAR} expansion).
type Env struct {
	Pass []string `json:"pass"`
	Set  envSet   `json:"set"`
}

// envSet is env.set: a map of names to literal values. A null value takes its
// default of not setting the variable; a wrong type is refused naming the
// entry.
type envSet map[string]string

func (s *envSet) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.New("env.set must be an object")
	}
	out := make(envSet, len(raw))
	for key, value := range raw {
		if string(value) == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return fmt.Errorf("env.set.%s must be a string", key)
		}
		out[key] = text
	}
	*s = out
	return nil
}

// Persistence is the saved-state block: which data volume to use and whether
// host credentials are seeded into it.
type Persistence struct {
	DataVolume      *string `json:"data_volume"`
	SeedCredentials *bool   `json:"seed_credentials"`
}

// ContainersMode is how the sandbox reaches a container engine.
type ContainersMode string

// The containers modes.
const (
	ContainersNested ContainersMode = "nested"
	ContainersHost   ContainersMode = "host"
	ContainersOff    ContainersMode = "off"
)

// Containers is the containers setting: null or absent and true mean nested,
// false means no engine, "nested" and "host" are the string forms. Anything
// else is refused.
type Containers struct {
	Mode ContainersMode
}

func (c *Containers) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "null", "true":
		c.Mode = ContainersNested
	case "false":
		c.Mode = ContainersOff
	default:
		var mode string
		if err := json.Unmarshal(data, &mode); err != nil ||
			(mode != "nested" && mode != "host") {
			return errors.New(`containers must be false, true, "host", or "nested"`)
		}
		c.Mode = ContainersMode(mode)
	}
	return nil
}

// ContainersMode resolves the containers setting to the engine mode it
// selects; the default is nested.
func (c *Config) ContainersMode() ContainersMode {
	if c.Containers.Mode == "" {
		return ContainersNested
	}
	return c.Containers.Mode
}

// CheckSchemaVersion refuses any schema_version but 1; null or absent takes
// the default. The refused value is named.
func (c *Config) CheckSchemaVersion() error {
	version := bytes.Trim(c.SchemaVersion, " \t\n\r")
	if len(version) == 0 || string(version) == "null" ||
		string(version) == "1" || string(version) == `"1"` {
		return nil
	}
	return errors.New("unsupported schema_version: " + string(version))
}

// The entry-level refusals a field path alone cannot carry: the wrong type is
// in an element of the configured lists, which read better as entries.
var entryWrongType = map[string]string{
	"provider_secrets": "provider_secrets entries must be strings",
	"capabilities":     "capabilities entries must be strings",
	"runtime_args":     "runtime_args entries must be strings",
	"env.pass":         "env.pass entries must be strings",
}

var mountType = reflect.TypeOf(Mount{})

// wrongTypeMessage renders one decode type error as the launcher's refusal: a
// field path that names the setting and the type the schema requires.
func wrongTypeMessage(err error) error {
	var te *json.UnmarshalTypeError
	if !errors.As(err, &te) {
		return err
	}
	field := te.Field
	switch {
	case field == "mounts.source", field == "mounts.target":
		return errors.New(field + " must be a string")
	case field == "mounts.create", field == "mounts.read_only":
		return errors.New(field + " must be a boolean")
	case field == "mounts" && te.Type == mountType:
		return errors.New("mount entries must be objects")
	case field == "mounts":
		return errors.New("mounts must be an array")
	}
	if te.Type.Kind() == reflect.String {
		if phrase, ok := entryWrongType[field]; ok {
			return errors.New(phrase)
		}
	}
	return errors.New(field + " must be " + kindName(te.Type.Kind()))
}

// kindName is how a refusal words the type a setting must be.
func kindName(kind reflect.Kind) string {
	switch kind {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Struct, reflect.Map:
		return "an object"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "a number"
	}
	return kind.String()
}

// lexists is the path exists, or is a dangling symlink.
func lexists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// isFile is the path, followed through symlinks, is a regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// singleObject returns the one top-level JSON object raw holds, refusing
// anything else as "invalid <label>: <path>": invalid UTF-8, a byte order
// mark, NaN or Infinity, a top-level value that is not an object (null
// included), or any data after the object, such as a stray closing brace or
// a second value. Callers decode the returned bytes into their schema's type,
// so the check and the decode read the same object.
func singleObject(raw []byte, label, path string) (json.RawMessage, error) {
	invalid := errors.New("invalid " + label + ": " + path)
	if !utf8.Valid(raw) {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var object json.RawMessage
	if err := dec.Decode(&object); err != nil {
		return nil, invalid
	}
	if trimmed := bytes.TrimLeft(object, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, invalid
	}
	// Only whitespace may follow: a stray '}' or ']' is a token error and a
	// second value is a token, either way not io.EOF.
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalid
	}
	return object, nil
}

// Load reads the sandbox config at path. A missing file, or a dangling
// symlink there, yields an empty config and present == false, which the
// launcher runs as its defaults.
func Load(path string) (cfg *Config, present bool, err error) {
	if !lexists(path) {
		return &Config{}, false, nil
	}
	if !isFile(path) {
		return nil, true, errors.New("sandbox config is not a regular file: " + path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, true, errors.New("unable to read sandbox config: " + path)
	}
	cfg, err = Parse(raw, path)
	return cfg, true, err
}

// Parse decodes sandbox config bytes read from path.
func Parse(raw []byte, path string) (*Config, error) {
	object, err := singleObject(raw, "sandbox config", path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(object, &cfg); err != nil {
		return nil, wrongTypeMessage(err)
	}
	cfg.normalize()
	return &cfg, nil
}

// normalize drops the list entries a null decodes to, which are no entry:
// null takes the default of not listing anything there. command is not
// touched: an empty string there is a real (empty) argument.
func (c *Config) normalize() {
	c.ProviderSecrets = nonEmptyEntries(c.ProviderSecrets)
	c.Capabilities = nonEmptyEntries(c.Capabilities)
	c.RuntimeArgs = nonEmptyEntries(c.RuntimeArgs)
	if c.Env != nil {
		c.Env.Pass = nonEmptyEntries(c.Env.Pass)
	}
}

// nonEmptyEntries returns items without the empty strings a null element
// decodes to.
func nonEmptyEntries(items []string) []string {
	if !slices.Contains(items, "") {
		return items
	}
	out := items[:0]
	for _, item := range items {
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

// ParseSingleObject returns the one top-level object a host JSON file holds
// (global aid.json, the local provider catalog), for the caller to decode
// into its schema's type. Every failure is "invalid <label>: <path>"; a
// repeated key keeps its last value when decoded.
func ParseSingleObject(raw []byte, label, path string) (json.RawMessage, error) {
	return singleObject(raw, label, path)
}
