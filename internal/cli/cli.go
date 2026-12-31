// Package cli parses the launcher's command line with cobra. No subcommand
// behaves as another: run, shell, build and secrets are distinct commands,
// and options are matched exactly (no abbreviations). Errors are returned
// with their text only; the caller prints them and maps the exit status.
package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Subcommand names.
const (
	Run     = "run"
	Shell   = "shell"
	Build   = "build"
	Secrets = "secrets"
)

// Secrets actions.
const (
	SecretsAdd    = "add"
	SecretsRemove = "remove"
)

// Command is a parsed command line.
type Command struct {
	// Subcommand is run, shell, build or secrets. A bare invocation is run.
	Subcommand string
	// Image is --image FQN for run, shell and build; "" when not given (an
	// empty value counts as not given).
	Image string
	// Force is build --force.
	Force bool
	// SSHAgent is build --ssh-agent. It is never set with GitHubAuth.
	SSHAgent bool
	// GitHubAuth is build --github-auth.
	GitHubAuth bool
	// CommandArgs is everything run was given after its options, verbatim;
	// pflag has already dropped one leading "--". Empty means the configured
	// default.
	CommandArgs []string
	// Action is add or remove for secrets.
	Action string
	// SecretName is the NAME of secrets add/remove, as typed.
	SecretName string
	// Input is secrets add --in; nil when not given.
	Input *string
}

// UsageError is a command-line mistake: exit 2.
type UsageError struct{ Err error }

func (e *UsageError) Error() string { return e.Err.Error() }

func (e *UsageError) Unwrap() error { return e.Err }

// usage builds a usage error: the caller prints it and exits 2.
func usage(format string, args ...any) *UsageError {
	return &UsageError{Err: fmt.Errorf(format, args...)}
}

// imageFlagText explains what --image pins a build to.
const imageFlagText = "fully qualified image name (no tag) to build from the configured build block; " +
	"tagged <FQN>:<git-sha8> and <FQN>:latest, and the hash-pinned reference is built and run"

// ErrHelpRequest marks a command line whose help was printed: the caller exits 0.
var ErrHelpRequest = errors.New("help printed")

// Parse parses args (the arguments after the program name) and returns the
// command to carry out, or one of ErrHelpRequest (help printed, exit 0) or a
// usage error to print with exit 2.
func Parse(args []string) (*Command, error) {
	cmd := &Command{}
	root := newRoot(cmd)
	root.SetOut(ui.Stdout)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		var usageErr *UsageError
		if errors.As(err, &usageErr) {
			return nil, err
		}
		return nil, &UsageError{Err: err}
	}
	// A run never went through any command because cobra handled the request
	// itself: -h, --help or the help command printed its text.
	if cmd.Subcommand == "" {
		return nil, ErrHelpRequest
	}
	return cmd, nil
}

func newRoot(cmd *Command) *cobra.Command {
	root := &cobra.Command{
		Use: "opencode-container [COMMAND]",
		Long: strings.Join([]string{
			"Run the OpenCode2 sandbox container for this workspace under rootless Podman.",
			"",
			`The launcher reads $PWD/.opencode-sandbox.json (and the uncommitted`,
			`$PWD/.opencode-sandbox.local.json mounts overlay), validates them against the`,
			"sandbox policy (docs/SANDBOX.md), builds the configured image when needed, and runs",
			"it with podman run. Without a config it warns and uses the baked defaults: image",
			`opencode2:latest, the current directory as the workspace, and "opencode2 --standalone".`,
			`The containers setting defaults to "nested" (the image's own engine); "host"`,
			"mounts the host engine socket instead, and false turns the engine off.",
			"",
			"With no subcommand, the launcher runs the configured command.",
		}, "\n"),
		RunE: func(c *cobra.Command, args []string) error {
			cmd.Subcommand = Run
			cmd.CommandArgs = []string{}
			return nil
		},
		Args: func(c *cobra.Command, args []string) error {
			if c.ArgsLenAtDash() == 0 {
				return usage("unrecognized arguments: --")
			}
			if len(args) == 0 {
				return nil
			}
			return usage("unknown command %q (choose from %s, %s, %s, %s)",
				args[0], Run, Shell, Build, Secrets)
		},
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &UsageError{Err: err}
	})
	root.AddCommand(newRun(cmd), newShell(cmd), newBuild(cmd), newSecrets(cmd))
	return root
}

func newRun(cmd *Command) *cobra.Command {
	run := &cobra.Command{
		Use:   "run [CMD...]",
		Short: "Build if needed, then run the container (the default action)",
		Long: strings.Join([]string{
			"Build the configured image if needed, then run it with podman run.",
			"",
			"Everything after the first command token belongs to the container command,",
			"including tokens that look like flags; one leading \"--\" is dropped.",
		}, "\n"),
		Example: "  opencode-container run ls -la",
		RunE: func(c *cobra.Command, args []string) error {
			cmd.Subcommand = Run
			cmd.CommandArgs = append([]string{}, args...)
			return nil
		},
	}
	run.Flags().SetInterspersed(false)
	run.Flags().StringVar(&cmd.Image, "image", "", imageFlagText)
	return run
}

func newShell(cmd *Command) *cobra.Command {
	shell := &cobra.Command{
		Use:   "shell",
		Short: "Build if needed, then drop into bash instead",
		Long: strings.Join([]string{
			"Build the configured image if needed, then drop into bash -l instead of",
			"the configured command.",
		}, "\n"),
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			cmd.Subcommand = Shell
			return nil
		},
	}
	shell.Flags().StringVar(&cmd.Image, "image", "", imageFlagText)
	return shell
}

func newBuild(cmd *Command) *cobra.Command {
	build := &cobra.Command{
		Use:   "build",
		Short: "Build the image without running a container",
		Long: strings.Join([]string{
			"Build the configured image without running a container. It needs a build",
			"block in the sandbox config; --force rebuilds even when the image exists.",
			"",
			"--ssh-agent lets this build use the host's SSH agent. The sandbox config must",
			"also set build.ssh_agent; neither is enough alone, and no other command",
			"forwards the agent. Only RUN instructions with an SSH mount can reach it; use",
			"it only with a Containerfile you trust.",
			"",
			"--github-auth offers the build the github.com token of the host's GitHub CLI",
			"as the build secret github_token, in place of the SSH agent. Only RUN",
			"instructions that mount that secret can read it; use it only with a",
			"Containerfile you trust. It needs a local Podman engine, not a remote one.",
			"The CLI is gh on PATH, or the executable the",
			"OPENCODE_CONTAINER_GH environment variable names; a relative path starts at",
			"the current directory. See docs/SANDBOX.md.",
		}, "\n"),
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if cmd.SSHAgent && cmd.GitHubAuth {
				return usage("--ssh-agent and --github-auth cannot be used together")
			}
			cmd.Subcommand = Build
			return nil
		},
	}
	build.Flags().StringVar(&cmd.Image, "image", "", imageFlagText)
	build.Flags().BoolVar(&cmd.Force, "force", false, "build even if the image already exists")
	build.Flags().BoolVar(&cmd.SSHAgent, "ssh-agent", false,
		"let this build use the host's SSH agent (needs build.ssh_agent: true)")
	build.Flags().BoolVar(&cmd.GitHubAuth, "github-auth", false,
		"offer the host GitHub CLI's github.com token to the build as the secret github_token")
	return build
}

func newSecrets(cmd *Command) *cobra.Command {
	secrets := &cobra.Command{
		Use: "secrets add|remove",
		Long: strings.Join([]string{
			"Manage the Podman provider secrets this launcher injects. 'add' creates the",
			"secret and lists it in the current workspace's .opencode-sandbox.json",
			"provider_secrets (creating the file when absent); 'remove' deletes the secret",
			"and drops the entry.",
			"",
			"The value is never echoed and never appears in the process argument list.",
			"With no --in, it is prompted for like a password (a terminal is required);",
			"--in FILE reads it from a file and --in - reads it from stdin. A single",
			"trailing newline is dropped.",
			"",
			"Valid names: " + strings.Join(policy.PrimarySecretNames(), ", ") +
				" (openapi-api-key is accepted as an alias for openai-api-key)",
		}, "\n"),
		Args: func(c *cobra.Command, args []string) error {
			if len(args) == 0 {
				return usage("a secrets action is required: add or remove")
			}
			return usage("unknown secrets action %q (choose from %s, %s)", args[0], SecretsAdd, SecretsRemove)
		},
		RunE: func(c *cobra.Command, args []string) error {
			return usage("a secrets action is required: add or remove")
		},
	}
	secrets.AddCommand(newSecretsAdd(cmd), newSecretsRemove(cmd))
	return secrets
}

func newSecretsAdd(cmd *Command) *cobra.Command {
	var input string
	add := &cobra.Command{
		Use:   "add NAME",
		Short: "Create a provider secret and opt in",
		Long: strings.Join([]string{
			"Create a Podman secret from a value read without echo, and list it in the",
			"workspace's .opencode-sandbox.json provider_secrets, creating the file when",
			"it does not exist. The opt-in rewrite changes only provider_secrets: every",
			"other key and value, unknown keys included, keeps its position.",
		}, "\n"),
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			cmd.Subcommand = Secrets
			cmd.Action = SecretsAdd
			cmd.SecretName = args[0]
			if c.Flags().Changed("in") {
				cmd.Input = &input
			}
			return nil
		},
	}
	add.Flags().StringVar(&input, "in", "", "read the secret value from FILE, or from stdin with - (default: prompt without echoing)")
	return add
}

func newSecretsRemove(cmd *Command) *cobra.Command {
	remove := &cobra.Command{
		Use:   "remove NAME",
		Short: "Remove the secret and its opt-in",
		Long: strings.Join([]string{
			"Delete a Podman secret and drop its provider_secrets entry from the",
			"workspace's .opencode-sandbox.json; a clean no-op for a name present in",
			"neither store.",
		}, "\n"),
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			cmd.Subcommand = Secrets
			cmd.Action = SecretsRemove
			cmd.SecretName = args[0]
			return nil
		},
	}
	return remove
}
