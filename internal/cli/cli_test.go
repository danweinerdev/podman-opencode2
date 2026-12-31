package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func strp(s string) *string { return &s }

func TestParseCommands(t *testing.T) {
	cases := []struct {
		args []string
		want Command
	}{
		{nil, Command{Subcommand: Run, CommandArgs: []string{}}},
		{[]string{"run"}, Command{Subcommand: Run, CommandArgs: []string{}}},
		{[]string{"run", "--"}, Command{Subcommand: Run, CommandArgs: []string{}}},
		{[]string{"run", "ls", "-la"}, Command{Subcommand: Run, CommandArgs: []string{"ls", "-la"}}},
		{[]string{"run", "ls", "-h"}, Command{Subcommand: Run, CommandArgs: []string{"ls", "-h"}}},
		{[]string{"run", "--", "-dash-cmd"}, Command{Subcommand: Run, CommandArgs: []string{"-dash-cmd"}}},
		{[]string{"run", "--", "--", "x"}, Command{Subcommand: Run, CommandArgs: []string{"--", "x"}}},
		{[]string{"run", "-", "x"}, Command{Subcommand: Run, CommandArgs: []string{"-", "x"}}},
		{[]string{"run", "ls", "--image", "x"}, Command{Subcommand: Run, CommandArgs: []string{"ls", "--image", "x"}}},
		{[]string{"run", "--image", "a", "--image", "b", "ls"}, Command{Subcommand: Run, Image: "b", CommandArgs: []string{"ls"}}},
		{[]string{"run", "--image=reg:5000/x", "--", "x"}, Command{Subcommand: Run, Image: "reg:5000/x", CommandArgs: []string{"x"}}},
		{[]string{"run", "--", "secrets", "add", "openai-api-key"}, Command{Subcommand: Run, CommandArgs: []string{"secrets", "add", "openai-api-key"}}},
		{[]string{"shell"}, Command{Subcommand: Shell}},
		{[]string{"shell", "--image", "-"}, Command{Subcommand: Shell, Image: "-"}},
		{[]string{"build", "--force", "--force"}, Command{Subcommand: Build, Force: true}},
		{[]string{"build", "--image=", "--force"}, Command{Subcommand: Build, Force: true}},
		{[]string{"build", "--ssh-agent"}, Command{Subcommand: Build, SSHAgent: true}},
		{[]string{"build", "--github-auth"}, Command{Subcommand: Build, GitHubAuth: true}},
		{[]string{"build", "--image=a=b"}, Command{Subcommand: Build, Image: "a=b"}},
		{[]string{"secrets", "add", "openai-api-key"}, Command{Subcommand: Secrets, Action: SecretsAdd, SecretName: "openai-api-key"}},
		{[]string{"secrets", "add", "--in=-", "n"}, Command{Subcommand: Secrets, Action: SecretsAdd, SecretName: "n", Input: strp("-")}},
		{[]string{"secrets", "add", "n", "--in", "-"}, Command{Subcommand: Secrets, Action: SecretsAdd, SecretName: "n", Input: strp("-")}},
		{[]string{"secrets", "add", "n", "--in=a", "--in=b"}, Command{Subcommand: Secrets, Action: SecretsAdd, SecretName: "n", Input: strp("b")}},
		{[]string{"secrets", "add", "n", "--in="}, Command{Subcommand: Secrets, Action: SecretsAdd, SecretName: "n", Input: strp("")}},
		{[]string{"secrets", "add", "--", "-n"}, Command{Subcommand: Secrets, Action: SecretsAdd, SecretName: "-n"}},
	}
	for _, c := range cases {
		got, err := Parse(c.args)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.args, err)
			continue
		}
		if !reflect.DeepEqual(*got, c.want) {
			t.Errorf("Parse(%q) = %+v, want %+v", c.args, *got, c.want)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	cases := map[string]string{
		"frobnicate":                      "unknown command",
		"--":                              "unrecognized arguments: --",
		"--image x":                       "unknown flag: --image",
		"--foo":                           "unknown flag: --foo",
		"-x":                              "unknown shorthand flag",
		"run -x":                          "unknown shorthand flag",
		"run --force":                     "unknown flag: --force",
		"run --github-auth":               "unknown flag: --github-auth",
		"shell --github-auth":             "unknown flag: --github-auth",
		"--github-auth":                   "unknown flag: --github-auth",
		"run --ssh-agent":                 "unknown flag: --ssh-agent",
		"shell --ssh-agent":               "unknown flag: --ssh-agent",
		"--ssh-agent":                     "unknown flag: --ssh-agent",
		"build --ssh-agent --github-auth": "--ssh-agent and --github-auth cannot be used together",
		"build --github-auth --ssh-agent": "--ssh-agent and --github-auth cannot be used together",
		"run --ima x":                     "unknown flag: --ima",
		"build --forc":                    "unknown flag: --forc",
		"build --force x":                 "unknown command",
		"build -f":                        "unknown shorthand flag",
		"shell x":                         "unknown command",
		"secrets add a b":                 "accepts 1 arg(s)",
		"secrets remove a b c":            "accepts 1 arg(s)",
		"--rebuild secrets add openai-api-key --in key": "unknown flag: --rebuild",
		"-y run -x":               "unknown shorthand flag",
		"run --image":             "flag needs an argument: --image",
		"build --image":           "flag needs an argument: --image",
		"build --image a --image": "flag needs an argument: --image",
		"shell --image":           "flag needs an argument: --image",
		"secrets":                 "a secrets action is required: add or remove",
		"secrets -x":              "unknown shorthand flag",
		"secrets foo":             "unknown secrets action",
		"secrets add":             "accepts 1 arg(s), received 0",
		"secrets add --in":        "flag needs an argument: --in",
		"secrets remove":          "accepts 1 arg(s), received 0",
		"secrets remove -n":       "unknown shorthand flag",
	}
	for line, want := range cases {
		_, err := Parse(strings.Fields(line))
		var usage *UsageError
		if !errors.As(err, &usage) {
			t.Errorf("Parse(%q) = %v, want a usage error", line, err)
			continue
		}
		if !strings.Contains(usage.Error(), want) {
			t.Errorf("Parse(%q):\n%s\nwant it to contain %q", line, usage.Error(), want)
		}
	}
}

func TestHelp(t *testing.T) {
	// help and -h print help and stop the launch with success: Parse reports
	// ErrHelpRequest; the contract suite exercises the printed text on the
	// binary. (Help wins wherever it appears among the options.)
	for _, line := range []string{"-h", "--help", "foo -h", "run -h", "run --image x -h",
		"shell --help", "build -h", "secrets -h", "secrets add -h", "secrets add n -h",
		"secrets remove --help", "help", "help run"} {
		if _, err := Parse(strings.Fields(line)); !errors.Is(err, ErrHelpRequest) {
			t.Errorf("Parse(%q) = %v, want help", line, err)
		}
	}
	for _, line := range []string{"run x -h", "run -- -h"} {
		cmd, err := Parse(strings.Fields(line))
		if err != nil || cmd.Subcommand != Run {
			t.Errorf("Parse(%q) = %v; -h after the command belongs to it", line, err)
		}
	}
}

// TestImageIsASubcommandFlag documents that --image given before the
// subcommand is forwarded to it, with pflag's interspersing rules.
func TestImageIsASubcommandFlag(t *testing.T) {
	got, err := Parse([]string{"--image", "x", "run"})
	if err != nil || got.Image != "x" {
		t.Errorf("--image x run = %+v, %v", got, err)
	}
}

// TestShellDashIsAccepted keeps the option separator with nothing behind it
// the plain shell command.
func TestShellDashIsAccepted(t *testing.T) {
	got, err := Parse([]string{"shell", "--"})
	if err != nil || got.Subcommand != Shell {
		t.Errorf("shell -- = %+v, %v", got, err)
	}
}
