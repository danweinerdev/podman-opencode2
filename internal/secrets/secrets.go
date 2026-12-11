// Package secrets is the secrets subcommand: it creates and removes the
// Podman provider secrets the launcher can inject, and keeps the current
// workspace's provider_secrets opt-in in step. A secret value never appears
// in a process argument list.
package secrets

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Run carries out `secrets add` or `secrets remove`.
func Run(podman *host.Podman, cmd *cli.Command) error {
	name, err := policy.CanonicalSecretName(cmd.SecretName)
	if err != nil {
		return err
	}
	if cmd.Action == cli.SecretsAdd {
		return add(podman, name, cmd.Input)
	}
	return remove(podman, name)
}

// configPath is the current workspace's sandbox config: secrets are
// workspace-scoped like everything else the launcher does.
// afterLoad, when set by a test, runs between reading and writing the config.
var afterLoad func()

func configPath() (string, error) {
	cwd, err := host.Getwd()
	if err != nil {
		return "", errors.New("unable to resolve the current working directory")
	}
	return cwd + "/" + config.FileName, nil
}

func add(podman *host.Podman, name string, input *string) error {
	// Refuse a taken name before asking for a value that would be rejected.
	if podman.Quiet("secret", "exists", name) {
		return errors.New("Podman secret " + name + " already exists; run '" + policy.Prog +
			" secrets remove " + name + "' first to replace it")
	}
	value, err := readValue(name, input)
	if err != nil {
		return err
	}
	// The opt-in is written before the secret is created: a failed create
	// leaves a config naming a missing secret, which the launcher reports, and
	// re-running secrets add retries cleanly.
	path, err := configPath()
	if err != nil {
		return err
	}
	// Hold the config lock from read to write, so a concurrent secrets
	// command in this workspace cannot overwrite this edit.
	unlock, err := config.Lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	entries, present, err := config.LoadTopLevel(path)
	if err != nil {
		return err
	}
	if afterLoad != nil {
		afterLoad()
	}
	if !present {
		entries = config.NewTopLevel()
	}
	entries, hooked, err := config.ProviderSecretAdd(entries, name)
	if err != nil {
		return err
	}
	if hooked {
		if err := config.Write(path, entries); err != nil {
			return err
		}
	}
	if err := podmanSecret(podman, "create", name, value); err != nil {
		return err
	}
	ui.Status("created Podman secret " + name)
	if hooked {
		ui.Status("added " + name + " to provider_secrets in " + path)
	} else {
		ui.Status(name + " was already listed in provider_secrets")
	}
	return nil
}

func remove(podman *host.Podman, name string) error {
	existed := podman.Quiet("secret", "exists", name)
	// Drop the opt-in first: if the removal then fails, the secret is simply
	// not injected, and re-running secrets remove finishes the job.
	path, err := configPath()
	if err != nil {
		return err
	}
	// Hold the config lock from read to write, so a concurrent secrets
	// command in this workspace cannot overwrite this edit.
	unlock, err := config.Lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	entries, _, err := config.LoadTopLevel(path)
	if err != nil {
		return err
	}
	if afterLoad != nil {
		afterLoad()
	}
	entries, unhooked, err := config.ProviderSecretRemove(entries, name)
	if err != nil {
		return err
	}
	if unhooked {
		if err := config.Write(path, entries); err != nil {
			return err
		}
	}
	if existed {
		if err := podmanSecret(podman, "rm", name, nil); err != nil {
			return err
		}
	}
	switch {
	case !existed && !unhooked:
		ui.Status("nothing to remove for " + name + " (no Podman secret, no provider_secrets entry)")
	default:
		if unhooked {
			ui.Status("removed " + name + " from provider_secrets in " + path)
		}
		if existed {
			ui.Status("removed Podman secret " + name)
		}
	}
	return nil
}

// podmanSecret runs `podman secret create NAME -` (value on stdin) or
// `podman secret rm NAME`.
func podmanSecret(podman *host.Podman, verb, name string, value []byte) error {
	args := []string{"secret", verb, name}
	if verb == "create" {
		args = append(args, "-")
	}
	cmd := exec.Command(podman.Path, args...)
	if value != nil {
		cmd.Stdin = bytes.NewReader(value)
	} else {
		cmd.Stdin = os.Stdin
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := ui.Run(cmd); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return err
		}
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = name
		}
		return errors.New("podman secret " + verb + " failed: " + detail)
	}
	return nil
}

// readValue reads the secret from --in FILE, stdin (--in -), or a no-echo
// terminal prompt. One trailing newline is dropped; the value must be
// non-empty UTF-8.
func readValue(name string, input *string) ([]byte, error) {
	var raw []byte
	switch {
	case input == nil:
		if !host.IsTerminal(os.Stdin.Fd()) {
			return nil, errors.New("no terminal is available for the interactive secret prompt; " +
				"pass the value with --in FILE or pipe it with --in -")
		}
		line, err := host.ReadPassword("Secret value for " + name + ": ")
		if errors.Is(err, host.ErrInputCancelled) {
			return nil, errors.New("secret input was cancelled")
		}
		if err != nil {
			return nil, errors.New("unable to prompt for the secret: " + err.Error())
		}
		raw = line
	case *input == "-":
		if host.IsTerminal(os.Stdin.Fd()) {
			return nil, errors.New("--in - reads the value from stdin, but stdin is a terminal; " +
				"pass a file or omit --in to type the value")
		}
		data, err := readAll(os.Stdin)
		if err != nil {
			return nil, errors.New("unable to read the secret from stdin: " + err.Error())
		}
		raw = data
	default:
		path := *input
		if !strings.HasPrefix(path, "/") {
			cwd, err := host.Getwd()
			if err != nil {
				return nil, errors.New("unable to resolve the current working directory")
			}
			path = cwd + "/" + path
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("--in path is not a regular file: " + path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("unable to read --in file: " + path)
		}
		raw = data
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("the secret value must be valid UTF-8")
	}
	value := bytes.TrimSuffix(raw, []byte("\r\n"))
	value = bytes.TrimSuffix(value, []byte("\n"))
	if len(value) == 0 {
		return nil, errors.New("the secret value for " + name + " must not be empty")
	}
	return value, nil
}

func readAll(f *os.File) ([]byte, error) {
	return io.ReadAll(f)
}
