package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

// ExpandHostVariables expands ${NAME} and ${NAME:-fallback} in value from
// getenv. NAME must be a valid environment name; the fallback is literal text
// up to the first '}'. An unset or empty NAME takes the fallback, or is an
// error without one. "$$" is a literal '$'; any other '$' that does not start
// a well-formed ${...} is an error naming field.
func ExpandHostVariables(value, field string, getenv func(string) string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(value); {
		c := value[i]
		if c != '$' {
			out.WriteByte(c)
			i++
			continue
		}
		if i+1 < len(value) && value[i+1] == '$' {
			out.WriteByte('$')
			i += 2
			continue
		}
		if i+1 < len(value) && value[i+1] == '{' {
			if end := strings.IndexByte(value[i+2:], '}'); end >= 0 {
				closeAt := i + 2 + end
				name, fallback, hasFallback := strings.Cut(value[i+2:closeAt], ":-")
				if policy.ValidEnvName(name) {
					current := getenv(name)
					switch {
					case current != "":
						out.WriteString(current)
					case hasFallback:
						out.WriteString(fallback)
					default:
						return "", errors.New(field + ": ${" + name + "} is not set")
					}
					i = closeAt + 1
					continue
				}
			}
		}
		return "", errors.New(field + ": malformed variable expansion in " + strconv.Quote(value) +
			" (use ${NAME}, ${NAME:-fallback}, or $$ for a literal $)")
	}
	return out.String(), nil
}

// ExpandVariables expands host variables, in place, in the only fields that
// name host values: each mount's source and string target, then each
// env.set string value. It runs before any other processing, so every later
// check sees the expanded text. env.set values are expanded in sorted key
// order.
func (c *Config) ExpandVariables(getenv func(string) string) error {
	for i := range c.Mounts {
		mount := &c.Mounts[i]
		expanded, err := ExpandHostVariables(mount.Source, fmt.Sprintf("mounts[%d].source", i), getenv)
		if err != nil {
			return err
		}
		mount.Source = expanded
		if mount.Target != nil {
			expanded, err := ExpandHostVariables(*mount.Target, fmt.Sprintf("mounts[%d].target", i), getenv)
			if err != nil {
				return err
			}
			*mount.Target = expanded
		}
	}
	if c.Env == nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(c.Env.Set)) {
		expanded, err := ExpandHostVariables(c.Env.Set[name], "env.set."+name, getenv)
		if err != nil {
			return err
		}
		c.Env.Set[name] = expanded
	}
	return nil
}
