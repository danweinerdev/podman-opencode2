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

// Options describe one image resolution.
type Options struct {
	Podman         *host.Podman
	Image          string   // the image to run
	Tags           []string // every tag a build applies
	Force          bool
	Build          *Build
	LocalProviders *host.LocalProviders // nil without a catalog
}

// Ensure builds the image when it is missing, forced, or was stamped with a
// different provider-catalog digest, and reports whether it built. A failed
// podman build is a *ui.ExitStatus carrying its status.
func Ensure(o Options) (bool, error) {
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
	for _, tag := range o.Tags {
		flags = append(flags, "-t", tag)
	}
	ui.Status("building " + strings.Join(o.Tags, " ") + " (containerfile " + o.Build.Containerfile +
		", context " + o.Build.Context + ")")
	argv := append([]string{"build"}, flags...)
	argv = append(argv, "-f", o.Build.Containerfile, o.Build.Context)
	cmd := exec.Command(o.Podman.Path, argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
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
