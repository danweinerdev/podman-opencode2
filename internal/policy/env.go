package policy

import (
	"errors"
	"strings"
)

// bashReadonlyEnvVars are the variables the image's bash declares readonly
// (`readonly -p` in bash 5.3); the loader could not export them.
var bashReadonlyEnvVars = map[string]bool{
	"BASHOPTS":      true,
	"BASH_VERSINFO": true,
	"EUID":          true,
	"PPID":          true,
	"SHELLOPTS":     true,
	"UID":           true,
}

// BashReadonlyEnvVars returns the readonly bash variable names, sorted.
func BashReadonlyEnvVars() []string {
	return []string{"BASHOPTS", "BASH_VERSINFO", "EUID", "PPID", "SHELLOPTS", "UID"}
}

func isASCIILetter(c byte) bool { return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') }

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// ValidEnvName is a full match of [A-Za-z_][A-Za-z0-9_]* (ASCII only; a
// trailing newline does not match).
func ValidEnvName(name string) bool {
	if name == "" || (!isASCIILetter(name[0]) && name[0] != '_') {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '_' {
			return false
		}
	}
	return true
}

// ValidVolumeName is a full match of [A-Za-z0-9][A-Za-z0-9_.-]*.
func ValidVolumeName(name string) bool {
	if name == "" || (!isASCIILetter(name[0]) && !isASCIIDigit(name[0])) {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// IsProviderDigest is a full match of [0-9a-f]{64}: a catalog digest the
// launcher stamped on an image.
func IsProviderDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIIDigit(c) && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// IsReservedEnvName reports the names a project may not set or pass: HOME,
// PATH, GIT_CONFIG_GLOBAL, the XDG directories the sandbox itself sets
// (XDG_CONFIG_HOME points at the baked config and plugins; XDG_DATA_HOME and
// XDG_STATE_HOME at the persistent data volume), and every OPENCODE_* name.
// Other XDG names, such as XDG_RUNTIME_DIR or XDG_CACHE_HOME, are the
// project's to choose.
func IsReservedEnvName(name string) bool {
	switch name {
	case "HOME", "PATH", "GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME":
		return true
	}
	return strings.HasPrefix(name, "OPENCODE_")
}

// IsBashReadonlyEnvName reports a name bash declares readonly.
func IsBashReadonlyEnvName(name string) bool { return bashReadonlyEnvVars[name] }

// CheckBashReadonlyEnv refuses a name the image's bash declares readonly.
func CheckBashReadonlyEnv(name string) error {
	if IsBashReadonlyEnvName(name) {
		return errors.New("environment variable " + name +
			" is readonly in the image's bash and cannot be set for the agent")
	}
	return nil
}
