// Command opencode-container runs the OpenCode2 sandbox container for the
// current workspace under rootless Podman. It reads $PWD/.opencode-sandbox.json
// (and the uncommitted $PWD/.opencode-sandbox.local.json mounts overlay),
// validates them against the sandbox policy, builds the image when needed,
// and runs it with podman run. See docs/SANDBOX.md.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/image"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/run"
	"github.com/danweinerdev/podman-opencode2/internal/secrets"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

func main() {
	ui.HandleSignals()
	ui.Exit(launch(os.Args[1:]))
}

// check ends the launch on err: a *ui.ExitStatus exits with its code, any
// other error is a refusal.
func check(err error) {
	if err == nil {
		return
	}
	var status *ui.ExitStatus
	if errors.As(err, &status) {
		ui.Exit(status.Code)
	}
	ui.DieErr(err)
}

// launch runs the launcher and returns its exit status. Refusals exit from
// inside, through ui.
func launch(args []string) int {
	cmd, err := cli.Parse(args)
	if errors.Is(err, cli.ErrHelpRequest) {
		// The help text went to stdout; a help request exits successfully.
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprint(ui.Stderr, "opencode-container: "+err.Error()+"\n")
		_, _ = fmt.Fprint(ui.Stderr, "opencode-container: run 'opencode-container --help' for usage\n")
		return 2
	}

	podman, err := host.RequireTools()
	check(err)

	// The secrets subcommand is host-side only: no container, and none of
	// the workspace run configuration.
	if cmd.Subcommand == cli.Secrets {
		check(secrets.Run(podman, cmd))
		return 0
	}

	cwd, err := host.Getwd()
	if err != nil {
		check(errors.New("unable to resolve the current working directory"))
	}
	invocationRoot := host.Realpath(cwd)

	dirs := host.HostDirs()
	globalAid, _, err := host.FindGlobalAidConfig(dirs.ConfigHome)
	check(err)
	globalGit, _, err := host.FindGlobalGitConfig(dirs.Home)
	check(err)
	localProviders, err := host.FindLocalProviders(dirs.ConfigHome)
	check(err)
	hostState := host.HostStateRoots(dirs)

	cfg, present, err := config.Load(invocationRoot + "/" + config.FileName)
	check(err)
	if !present {
		ui.Warn("no .opencode-sandbox.json found; using image " + policy.DefaultImage +
			" and workspace " + invocationRoot)
	}
	check(cfg.CheckSchemaVersion())

	// The uncommitted overlay's mounts follow the committed ones and are
	// expanded and checked like them.
	localMounts, err := config.LoadLocalMounts(invocationRoot + "/" + config.LocalFileName)
	check(err)
	cfg.MergeLocalMounts(localMounts)
	check(cfg.ExpandVariables(host.Getenv))

	mode := cfg.ContainersMode()
	img := image.Configured(cfg)
	build := image.ParseBuild(cfg, invocationRoot)

	l := &run.Launch{
		Podman:         podman,
		Cfg:            cfg,
		InvocationRoot: invocationRoot,
		Mode:           mode,
		GlobalAid:      globalAid,
		GlobalGit:      globalGit,
		LocalProviders: localProviders,
		HostState:      hostState,
	}
	check(l.ResolveWorkspace())
	check(l.ResolveWorkdir())

	// The build runs before any run-only state (engine socket, mounts,
	// environment, worktree metadata) is looked at.
	tags := []string{img}
	if cmd.Image != "" {
		img, tags, err = image.ResolveFQN(cmd.Image, build.Context)
		check(err)
	}
	built, err := image.Ensure(image.Options{
		Podman:         podman,
		Image:          img,
		Tags:           tags,
		Force:          cmd.Force,
		SSHAgent:       cmd.SSHAgent,
		GitHubAuth:     cmd.GitHubAuth,
		InvocationRoot: invocationRoot,
		Build:          build,
		LocalProviders: localProviders,
	})
	check(err)
	if cmd.Subcommand == cli.Build {
		if built {
			ui.Status("built " + strings.Join(tags, " "))
		} else {
			ui.Status("image " + img + " already exists; pass --force to rebuild")
		}
		return 0
	}

	l.Image = img
	command, err := l.Assemble(cmd)
	check(err)
	return l.Execute(command)
}
