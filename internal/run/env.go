package run

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// envMap is the agent environment: insertion-ordered, a later value for a
// name keeps the name's first position.
type envMap struct {
	names  []string
	values map[string]string
	pass   map[string]bool // forwarded by name from the launcher's environment
}

func (e *envMap) set(name, value string, pass bool) {
	if _, ok := e.values[name]; !ok {
		e.names = append(e.names, name)
	}
	e.values[name] = value
	e.pass[name] = pass
}

// AgentEnvPayload is the agent-env file's content: NAME=VALUE entries, each
// ending in NUL, with no escaping. NUL is the one byte a value cannot hold.
func AgentEnvPayload(names []string, values map[string]string) []byte {
	var out []byte
	for _, name := range names {
		out = append(out, name...)
		out = append(out, '=')
		out = append(out, values[name]...)
		out = append(out, 0)
	}
	return out
}

// environment adds the opted-in provider secrets and the agent environment:
// set host provider variables, env.pass, and the host-engine variables
// (provider secrets win over a same-named host value). Nested mode delivers
// the environment in a read-only file the image's loader applies after the
// privilege drop; other modes use -e.
func (l *Launch) environment() error {
	// User-global Podman secrets are injected only when the config opts in by
	// a known name.
	secretTargets := map[string]bool{}
	for _, requested := range l.Cfg.ProviderSecrets {
		if requested == "" {
			continue
		}
		target, known := policy.SecretEnvTarget(requested)
		if !known {
			return errors.New("unknown provider_secrets entry: " + requested)
		}
		if secretTargets[target] {
			return errors.New("multiple provider secrets target " + target)
		}
		if !l.Podman.Quiet("secret", "exists", requested) {
			return errors.New("configured Podman secret does not exist: " + requested)
		}
		l.add("--secret", requested+",type=env,target="+target)
		secretTargets[target] = true
	}

	env := &envMap{values: map[string]string{}, pass: map[string]bool{}}
	add := func(name, value string, pass bool) error {
		if !policy.ValidEnvName(name) {
			return errors.New("invalid environment variable name: " + name)
		}
		if policy.IsReservedEnvName(name) {
			return errors.New("reserved environment variable: " + name)
		}
		if err := policy.CheckBashReadonlyEnv(name); err != nil {
			return err
		}
		// A Podman secret is the less exposed source and wins.
		if !secretTargets[name] {
			env.set(name, value, pass)
		}
		return nil
	}

	for _, name := range policy.ProviderEnvVars {
		if value, ok := os.LookupEnv(name); ok {
			if err := add(name, value, true); err != nil {
				return err
			}
		}
	}

	if l.Cfg.Env != nil {
		for _, name := range l.Cfg.Env.Pass {
			if name == "" {
				continue
			}
			if policy.IsReservedEnvName(name) {
				return errors.New("reserved environment variable in env.pass: " + name)
			}
			if err := policy.CheckBashReadonlyEnv(name); err != nil {
				return err
			}
			if value, ok := os.LookupEnv(name); ok {
				if err := add(name, value, true); err != nil {
					return err
				}
			}
		}
		set := l.Cfg.Env.Set
		for _, name := range slices.Sorted(maps.Keys(set)) {
			if err := add(name, set[name], false); err != nil {
				return err
			}
		}
	}

	if l.hostEngine() {
		// The managed socket overrides conflicting env.pass/env.set entries.
		uri := "unix://" + policy.ContainerSocketTarget
		if err := add("CONTAINER_HOST", uri, false); err != nil {
			return err
		}
		if err := add("DOCKER_HOST", uri, false); err != nil {
			return err
		}
	}

	if l.nested() && len(env.names) > 0 {
		path, err := writeAgentEnvFile(AgentEnvPayload(env.names, env.values))
		if err != nil {
			return err
		}
		l.add("-v", path+":"+policy.AgentEnvTarget+":ro")
		return nil
	}
	for _, name := range env.names {
		if env.pass[name] {
			// Podman inherits the value; it stays out of the argument list.
			l.add("-e", name)
		} else {
			l.add("-e", name+"="+env.values[name])
		}
	}
	return nil
}

// writeAgentEnvFile writes the payload to a new 0600 file in a new 0700
// directory under $XDG_RUNTIME_DIR, and registers both for removal at exit.
// When $XDG_RUNTIME_DIR is unset, or the directory cannot be created there (a
// stale value naming a directory that is gone), the system temporary
// directory is used instead. The directory and file are created inside
// ui.Critical with their cleanup, so a signal cannot end the launcher between
// the two and leave them behind.
func writeAgentEnvFile(payload []byte) (path string, err error) {
	ui.Critical(func() { path, err = createAgentEnvFile(payload) })
	return path, err
}

func createAgentEnvFile(payload []byte) (string, error) {
	var dir string
	err := os.ErrNotExist
	if runtime := os.Getenv("XDG_RUNTIME_DIR"); runtime != "" {
		dir, err = os.MkdirTemp(runtime, "opencode-container.")
	}
	if err != nil {
		dir, err = os.MkdirTemp("", "opencode-container.")
	}
	if err != nil {
		return "", errors.New("unable to create a private directory for the agent environment file")
	}
	path := filepath.Join(dir, "agent-env")
	ui.AtExit(func() {
		_ = os.Remove(path)
		_ = os.Remove(dir)
	})
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", errors.New("unable to create the agent environment file")
	}
	if _, err := file.Write(payload); err != nil {
		_ = file.Close()
		return "", errors.New("unable to write the agent environment file")
	}
	if err := file.Close(); err != nil {
		return "", errors.New("unable to write the agent environment file")
	}
	return path, nil
}
