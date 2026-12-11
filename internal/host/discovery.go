package host

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"syscall"

	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// access(2) modes.
const (
	accessRead  = 0x4
	accessWrite = 0x2
)

// lexists is os.path.lexists: the path exists, or is a dangling symlink.
func lexists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// isFile is os.path.isfile: the path, through symlinks, is a regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// XDGPath is the effective XDG directory: the variable when it is set and not
// empty, else the default.
func XDGPath(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// Dirs are the host directories the launcher derives from HOME and XDG_*.
type Dirs struct {
	Home, ConfigHome, DataHome, StateHome, CacheHome string
}

// HostDirs reads HOME and the XDG base directories from the environment.
func HostDirs() Dirs {
	home := os.Getenv("HOME")
	return Dirs{
		Home:       home,
		ConfigHome: XDGPath("XDG_CONFIG_HOME", home+"/.config"),
		DataHome:   XDGPath("XDG_DATA_HOME", home+"/.local/share"),
		StateHome:  XDGPath("XDG_STATE_HOME", home+"/.local/state"),
		CacheHome:  XDGPath("XDG_CACHE_HOME", home+"/.cache"),
	}
}

// FindGlobalAidConfig validates <configHome>/opencode/aid.json, the global
// ai-devtools routing config, and returns its canonical path. Only the
// single-object shape is checked. When only the legacy
// <configHome>/opencode2/aid.json exists, it warns and returns false.
func FindGlobalAidConfig(configHome string) (string, bool, error) {
	path := configHome + "/opencode/aid.json"
	if !lexists(path) {
		legacy := configHome + "/opencode2/aid.json"
		if lexists(legacy) {
			ui.Warn("ignoring legacy global aid config " + legacy + "; move it to " + path)
		}
		return "", false, nil
	}
	if !isFile(path) {
		return "", false, errors.New("global aid config is not a regular file: " + path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, errors.New("unable to read global aid config: " + path)
	}
	if _, err := config.ParseSingleObject(raw, "global aid config", path); err != nil {
		return "", false, err
	}
	return Realpath(path), true, nil
}

// FindGlobalGitConfig returns the canonical path of <home>/.gitconfig when it
// exists, refusing one that is not a readable regular file.
func FindGlobalGitConfig(home string) (string, bool, error) {
	path := home + "/.gitconfig"
	if !lexists(path) {
		return "", false, nil
	}
	if !isFile(path) || syscall.Access(path, accessRead) != nil {
		return "", false, errors.New("user-global Git config is not a readable regular file: " + path)
	}
	return Realpath(path), true, nil
}

// HostStateRoots are the canonical host agent-state roots no mount, workspace
// or git metadata directory may reach: OpenCode's XDG directories and
// ~/.agents, ~/.claude and ~/.mcp.
func HostStateRoots(d Dirs) []string {
	candidates := []string{
		d.ConfigHome + "/opencode",
		d.DataHome + "/opencode",
		d.StateHome + "/opencode",
		d.CacheHome + "/opencode",
		d.Home + "/.agents",
		d.Home + "/.claude",
		d.Home + "/.mcp",
	}
	roots := make([]string, len(candidates))
	for i, candidate := range candidates {
		roots[i] = Realpath(candidate)
	}
	return roots
}

// LocalProviders is a validated local provider catalog.
type LocalProviders struct {
	Path   string // canonical host path
	SHA256 string // hex digest of the file's bytes
}

// FindLocalProviders validates <configHome>/opencode2/local-providers.json
// and returns its canonical path and content digest.
func FindLocalProviders(configHome string) (*LocalProviders, error) {
	path := configHome + "/opencode2/local-providers.json"
	if !lexists(path) {
		return nil, nil
	}
	if !isFile(path) {
		return nil, errors.New("local provider catalog is not a regular file: " + path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("unable to read local provider catalog: " + path)
	}
	object, err := config.ParseSingleObject(raw, "local provider catalog", path)
	if err != nil {
		return nil, err
	}
	var catalog policy.LocalCatalog
	if err := json.Unmarshal(object, &catalog); err != nil ||
		!policy.LocalCatalogValid(catalog) || policy.HasCredentialKey(object) {
		return nil, errors.New("invalid local provider catalog: " + path)
	}
	sum := sha256.Sum256(raw)
	return &LocalProviders{Path: Realpath(path), SHA256: hex.EncodeToString(sum[:])}, nil
}

// Owner is a file's owner, group and permission bits, as decimal ids so
// they compare with id's output.
type Owner struct {
	UID, GID string
	Mode     uint32 // permission bits, including setuid/setgid/sticky
}

// StatOwner stats path, following symlinks.
func StatOwner(path string) (Owner, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Owner{}, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Owner{}, errors.New("no ownership information: " + path)
	}
	return Owner{
		UID:  strconv.FormatUint(uint64(st.Uid), 10),
		GID:  strconv.FormatUint(uint64(st.Gid), 10),
		Mode: st.Mode & 0o7777,
	}, nil
}
