// Package image resolves which image a launch uses and builds it when it is
// missing, forced, or stale: the configured image and build block, --image
// FQN pinning to <FQN>:<sha8>, the local-provider provenance label, and the
// podman build itself.
package image

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Configured returns the config's image, or the default image.
func Configured(cfg *config.Config) string {
	if cfg.Image != nil {
		return *cfg.Image
	}
	return policy.DefaultImage
}

// Build is the config's optional build block, with paths resolved against
// the invocation directory.
type Build struct {
	Configured    bool
	Containerfile string
	Context       string
	Args          map[string]string
	SSHAgent      bool // the workspace opts in to SSH agent builds; Options.SSHAgent authorizes one
}

// ParseBuild reads the build block. An absent or null block is no block;
// containerfile defaults to "Containerfile" and context to the
// containerfile's directory, both relative to invocationRoot.
func ParseBuild(cfg *config.Config, invocationRoot string) *Build {
	b := &Build{}
	block := cfg.Build
	if block != nil {
		b.Configured = true
		b.Args = block.Args
		b.SSHAgent = block.SSHAgent != nil && *block.SSHAgent
	}
	containerfile := "Containerfile"
	context := ""
	if block != nil {
		if block.Containerfile != nil {
			containerfile = *block.Containerfile
		}
		if block.Context != nil {
			context = *block.Context
		}
	}
	if context == "" {
		context = filepath.Dir(containerfile)
	}
	if !filepath.IsAbs(containerfile) {
		containerfile = invocationRoot + "/" + containerfile
	}
	if !filepath.IsAbs(context) {
		context = invocationRoot + "/" + context
	}
	b.Containerfile, b.Context = containerfile, context
	return b
}

// ResolveFQN validates --image (a fully qualified name without a tag) and
// pins it to the build context's HEAD: it returns <fqn>:<sha8> as the image
// and that plus <fqn>:latest as the tags.
func ResolveFQN(fqn, context string) (string, []string, error) {
	if strings.IndexFunc(fqn, unicode.IsSpace) >= 0 {
		return "", nil, errors.New("--image contains whitespace: " + fqn)
	}
	if strings.Contains(fqn[strings.LastIndexByte(fqn, '/')+1:], ":") {
		return "", nil, errors.New("--image must be a fully qualified name without a tag (got " + fqn +
			"); the launcher tags <name>:<git-sha> and <name>:latest")
	}
	sha, ok := host.Git(context, "rev-parse", "--verify", "HEAD")
	if !ok {
		return "", nil, errors.New("--image requires the build context to be a git repository with at least one commit: " + context)
	}
	sha = strings.TrimSpace(sha)
	if runes := []rune(sha); len(runes) > 8 {
		sha = string(runes[:8])
	}
	image := fqn + ":" + sha
	return image, []string{image, fqn + ":latest"}, nil
}

// errSSHNotAuthorized refuses a due build whose workspace opts in to the SSH
// agent when the user has not chosen a credential for it. The config and the
// Containerfile are workspace content, so they cannot forward the agent alone.
var errSSHNotAuthorized = errors.New("the image needs building and build.ssh_agent is true, but the SSH agent " +
	"is only forwarded when you authorize it: run opencode-container build --ssh-agent, or use a GitHub token " +
	"with opencode-container build --github-auth (repeat any --image or --force)")

// checkSSHAgent refuses an authorized SSH build when
// SSH_AUTH_SOCK, the variable podman's --ssh default reads, names no socket.
// It checks the node type, not that an agent answers. The refusals leave the
// variable's value out.
func checkSSHAgent() error {
	const prefix = "--ssh-agent: SSH_AUTH_SOCK "
	const hint = "; start an SSH agent and retry"
	socket := host.Getenv("SSH_AUTH_SOCK")
	if socket == "" {
		return errors.New(prefix + "is not set" + hint)
	}
	info, err := os.Stat(socket)
	if err != nil {
		return errors.New(prefix + "does not name an accessible socket" + hint)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New(prefix + "is not a socket" + hint)
	}
	return nil
}

// The build secret GitHubAuth offers: the id a Containerfile mounts, and the
// variable that carries the token to podman build, in that process's
// environment only. OPENCODE_* names are reserved, so no config forwards it.
const (
	githubSecretID  = "github_token"
	githubSecretVar = "OPENCODE_CONTAINER_BUILD_GITHUB_TOKEN"
)

// githubToken gets the github.com token from the host's GitHub CLI, once
// podman is known to be local.
func githubToken(podman *host.Podman, invocationRoot string) (string, error) {
	if err := podman.RequireLocalForGitHubAuth(); err != nil {
		return "", err
	}
	cli, err := host.GitHubCLI(invocationRoot)
	if err != nil {
		return "", err
	}
	return host.GitHubToken(cli)
}

// Options describe one image resolution.
type Options struct {
	Podman         *host.Podman
	Image          string   // the image to run
	Tags           []string // every tag a build applies
	Force          bool
	SSHAgent       bool   // the user authorizes the SSH agent for this build
	GitHubAuth     bool   // offer the GitHub CLI's token to the build, not the SSH agent
	InvocationRoot string // where the launcher was run
	Build          *Build
	LocalProviders *host.LocalProviders // nil without a catalog
}

// Ensure builds the image when it is missing, forced, or was stamped with a
// different provider-catalog digest, and reports whether it built. A failed
// podman build is a *ui.ExitStatus carrying its status.
func Ensure(o Options) (bool, error) {
	if o.SSHAgent && !o.Build.SSHAgent {
		return false, errors.New("--ssh-agent needs build.ssh_agent to be true in " + config.FileName)
	}
	exists := o.Podman.Quiet("image", "exists", o.Image)
	digest := "absent"
	if o.LocalProviders != nil {
		digest = o.LocalProviders.SHA256
	}
	if exists && o.Build.Configured && o.LocalProviders != nil {
		// Only a digest the launcher stamped carries the comparison; anything
		// else means the image was built elsewhere and is not rebuilt.
		recorded, ok := o.Podman.ImageLabel(o.Image, policy.LocalProvidersLabel)
		if !ok || !policy.IsProviderDigest(recorded) {
			ui.Warn("image " + o.Image + " records no provider-catalog digest: it was built outside the " +
				"launcher, so its catalog provenance is unverified and no rebuild is due")
		} else if recorded != digest {
			exists = false
		}
	}
	if !o.Force && exists {
		return false, nil
	}
	if !o.Build.Configured {
		if exists {
			return false, errors.New("no build block is configured to rebuild image " + o.Image)
		}
		return false, errors.New("image " + o.Image + " is missing and no build block is configured")
	}
	if info, err := os.Stat(o.Build.Containerfile); err != nil || !info.Mode().IsRegular() {
		return false, errors.New("containerfile not found: " + o.Build.Containerfile)
	}
	// One credential at most, and no fallback from one to the other.
	var token string
	var err error
	switch {
	case o.GitHubAuth:
		token, err = githubToken(o.Podman, o.InvocationRoot)
	case o.SSHAgent:
		err = checkSSHAgent()
	case o.Build.SSHAgent:
		err = errSSHNotAuthorized
	}
	if err != nil {
		return false, err
	}
	var ids [3]string
	for i, flag := range []string{"-u", "-g", "-un"} {
		id, err := host.ID(flag)
		if err != nil {
			return false, err
		}
		ids[i] = id
	}
	flags := []string{
		"--build-arg", "USER_UID=" + ids[0],
		"--build-arg", "USER_GID=" + ids[1],
		"--build-arg", "USERNAME=" + ids[2],
	}
	for _, name := range slices.Sorted(maps.Keys(o.Build.Args)) {
		flags = append(flags, "--build-arg", name+"="+o.Build.Args[name])
	}
	flags = append(flags,
		"--build-arg", "LOCAL_PROVIDERS_SHA256="+digest,
		"--label", policy.LocalProvidersLabel+"="+digest,
	)
	switch {
	case o.GitHubAuth:
		flags = append(flags, "--secret", "id="+githubSecretID+",env="+githubSecretVar)
	case o.SSHAgent:
		flags = append(flags, "--ssh", "default")
	}
	for _, tag := range o.Tags {
		flags = append(flags, "-t", tag)
	}
	ui.Status("building " + strings.Join(o.Tags, " ") + " (containerfile " + o.Build.Containerfile +
		", context " + o.Build.Context + ")")
	argv := append([]string{"build"}, flags...)
	if o.GitHubAuth {
		// Hold the build to the engine just checked. This overrides podman's
		// remote environment variables only, so it does not replace the check.
		argv = append([]string{"--remote=false"}, argv...)
	}
	argv = append(argv, "-f", o.Build.Containerfile, o.Build.Context)
	cmd := exec.Command(o.Podman.Path, argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if o.GitHubAuth {
		// The last entry wins over one the host already had.
		cmd.Env = append(os.Environ(), githubSecretVar+"="+token)
	}
	if code := RunStatus(cmd); code != 0 {
		return false, &ui.ExitStatus{Code: code}
	}
	return true, nil
}

// RunStatus runs cmd as a tracked child (ui.Run) and returns its exit status,
// 128+n when a signal n killed it, or 1 when it could not start.
func RunStatus(cmd *exec.Cmd) int {
	if err := ui.Run(cmd); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			ui.Warn(err.Error())
			return 1
		}
	}
	return host.ExitCode(cmd.ProcessState)
}
