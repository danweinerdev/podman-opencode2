// Command tag-image tags the local opencode2:latest image into a registry path
// under both the 8-character git hash of HEAD and "latest", optionally pushing
// both. It is the publishing companion to opencode-container, which builds and
// runs the image locally.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

const (
	// prog is the name usage and error messages carry.
	prog = "tag-image"
	// localImage is the image the tags are made from, as podman knows it.
	localImage = "opencode2:latest"
	// imageName is the segment a repository ends in.
	imageName = "opencode2"
	// shortHash is how many characters of HEAD's hash a tag carries.
	shortHash = 8
)

func main() {
	os.Exit(run(os.Args[1:], os.Environ(), os.Stdout, os.Stderr))
}

// options is a parsed command line.
type options struct {
	registry string // the REGISTRY_PATH argument, as typed
	push     bool
	ran      bool // RunE ran: a tagging request, not a help request
}

// newRoot builds the command: one positional registry path and --push, matched
// exactly (no abbreviations) and accepted before or after the path. The parsed
// values land in opts.
func newRoot(opts *options) *cobra.Command {
	root := &cobra.Command{
		Use:   "tag-image REGISTRY_PATH [--push]",
		Short: "Tag the local image for publishing",
		Long: strings.Join([]string{
			"Tag the local " + localImage + " image into a registry path under both the",
			"8-character git hash of HEAD and 'latest', optionally pushing both.",
			"",
			"The path may be a bare registry path (host:port/team is allowed) or a full",
			"<path>/opencode2:<tag>; a trailing tag is ignored and the path becomes",
			"<path>/opencode2.",
		}, "\n"),
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			opts.registry = args[0]
			opts.ran = true
			return nil
		},
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.Flags().BoolVar(&opts.push, "push", false, "push both tags after tagging")
	return root
}

// registryRepo is the repository both tags are made under: the argument with
// trailing slashes, a trailing tag and a trailing /opencode2 removed, then
// "/opencode2" appended. It is "" when no registry path remains.
//
// A registry port survives. Only the last segment can carry a tag, so a colon
// in the first segment of a multi-segment path (the registry host's port) is
// never examined. A colon in the only segment of a one-segment path is a port
// when digits follow it (registry.example.com:5000) and a tag otherwise.
func registryRepo(arg string) string {
	base := strings.TrimRight(arg, "/")
	last := lastSegment(base)
	if name, rest, ok := strings.Cut(last, ":"); ok && (last != base || !digits(rest)) {
		base = base[:len(base)-len(last)] + name
	}
	if last := lastSegment(base); last == imageName {
		if i := strings.LastIndexByte(base, '/'); i >= 0 {
			base = base[:i]
		} else {
			base = ""
		}
	}
	if base == "" {
		return ""
	}
	return base + "/" + imageName
}

// lastSegment is the part of path after its last "/", or path itself.
func lastSegment(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// digits reports whether s is one or more ASCII digits.
func digits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// commandError is a command that failed or could not be started: its message
// names it and carries its stderr, trimmed.
type commandError struct {
	cmd    []string
	stderr string
}

func (e *commandError) Error() string {
	return "error: " + strings.Join(e.cmd, " ") + " failed:\n" + e.stderr
}

// runCommand runs name with args, returning its stdout trimmed of surrounding
// whitespace. A non-zero exit or a command that cannot be started is a
// *commandError. env is the child's environment; nil inherits the current one.
func runCommand(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", &commandError{cmd: append([]string{name}, args...), stderr: msg}
	}
	return strings.TrimSpace(stdout.String()), nil
}

// run is the command's body: it returns the exit code and writes to stdout and
// stderr. env is the environment its commands run with; nil inherits the
// current one.
func run(args []string, env []string, stdout, stderr io.Writer) int {
	opts := &options{}
	cmd := newRoot(opts)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		// Every error cobra reports here is a usage error: a wrong argument
		// count or an unknown flag.
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", prog, err)
		_, _ = fmt.Fprintf(stderr, "%s: run '%s --help' for usage\n", prog, prog)
		return 2
	}
	if !opts.ran {
		// Cobra handled the request itself: -h or --help printed the help text
		// to stdout.
		return 0
	}
	repo := registryRepo(opts.registry)
	if repo == "" {
		_, _ = io.WriteString(stderr, "error: could not determine a registry path from the argument\n")
		return 1
	}

	imageID, err := runCommand(env, "podman", "image", "inspect", "--format", "{{.Id}}", localImage)
	if err != nil {
		return fail(stderr, err)
	}
	hash, err := runCommand(env, "git", "rev-parse", "HEAD")
	if err != nil {
		return fail(stderr, err)
	}
	// The launcher truncates the full hash itself, so git is asked for it
	// untruncated.
	if len(hash) > shortHash {
		hash = hash[:shortHash]
	}

	targets := []string{repo + ":" + hash, repo + ":latest"}
	for _, target := range targets {
		if _, err := runCommand(env, "podman", "tag", imageID, target); err != nil {
			return fail(stderr, err)
		}
		_, _ = fmt.Fprintf(stdout, "tagged %s\n", target)
	}
	if opts.push {
		for _, target := range targets {
			if _, err := runCommand(env, "podman", "push", target); err != nil {
				return fail(stderr, err)
			}
			_, _ = fmt.Fprintf(stdout, "pushed %s\n", target)
		}
	}

	_, _ = io.WriteString(stdout, "\nimages created:\n")
	for _, target := range targets {
		_, _ = fmt.Fprintf(stdout, "  %s\n", target)
	}
	return 0
}

// fail reports a failed command on stderr and yields the exit code.
func fail(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "%s\n", err)
	return 1
}
