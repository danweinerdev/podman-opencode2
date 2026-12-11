package run

import (
	"errors"
	"os"
	"strings"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

// worktree validates a linked worktree's or submodule's .git pointer file and
// mounts a git common directory that lies outside the workspace at its own
// path, after refusing one that reaches a protected or reserved path.
func (l *Launch) worktree() error {
	gitFile := l.Workspace + "/.git"
	info, err := os.Stat(gitFile)
	gitFilePresent := err == nil && info.Mode().IsRegular()
	if gitFilePresent {
		raw, err := os.ReadFile(gitFile)
		if err != nil {
			return errors.New("unable to read linked-worktree git file: " + gitFile)
		}
		entry := strings.TrimRight(string(raw), "\n")
		entry = strings.TrimSuffix(entry, "\r")
		if strings.Contains(entry, "\n") || !strings.HasPrefix(entry, "gitdir: ") {
			return errors.New("malformed linked-worktree git file: " + gitFile)
		}
		ref := strings.TrimPrefix(entry, "gitdir: ")
		if ref == "" {
			return errors.New("linked-worktree git file has an empty gitdir: " + gitFile)
		}
		path := ref
		if !strings.HasPrefix(ref, "/") {
			path = l.Workspace + "/" + ref
		}
		if !exists(path) {
			return errors.New("linked-worktree gitdir does not exist: " + ref)
		}
		path = host.Realpath(path)
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			return errors.New("linked-worktree gitdir is not a directory: " + ref)
		}
	}

	commonDir := ""
	if ref, ok := host.Git(l.Workspace, "rev-parse", "--git-common-dir"); ok {
		ref = strings.TrimRight(ref, "\n")
		path := ref
		if !strings.HasPrefix(ref, "/") {
			path = l.Workspace + "/" + ref
		}
		if exists(path) {
			commonDir = host.Realpath(path)
		}
	} else if gitFilePresent {
		return errors.New("unable to resolve linked-worktree common directory from " + gitFile)
	}

	if commonDir == "" || commonDir == l.Workspace || strings.HasPrefix(commonDir, l.Workspace+"/") {
		return nil
	}
	if err := l.guardHostPaths("git metadata directory", commonDir); err != nil {
		return err
	}
	prefix := "git metadata directory " + commonDir + " "
	switch {
	case policy.PathsOverlap(commonDir, policy.BakedRoots...):
		return errors.New(prefix + "shadows a baked config/plugin path")
	case policy.PathsOverlap(commonDir, policy.SystemRoots...):
		return errors.New(prefix + "shadows a container system path")
	case policy.PathsOverlap(commonDir, l.Workspace):
		return errors.New(prefix + "overlaps the workspace")
	case l.dataVolume != "" && policy.PathsOverlap(commonDir, policy.OpencodeDataMount):
		return errors.New(prefix + "overlaps the OpenCode data mount")
	case l.hostEngine() && policy.PathsOverlap(commonDir, policy.ContainerSocketTarget):
		return errors.New(prefix + "shadows the managed container-engine socket")
	case l.nested() && policy.PathsOverlap(commonDir, policy.NestedStorageMount):
		return errors.New(prefix + "shadows the nested engine's storage volume")
	}
	l.add("-v", commonDir+":"+commonDir)
	return nil
}

// command selects the container command: bash -l for shell; otherwise the
// run arguments, the configured command, or opencode2 --standalone.
func (l *Launch) command(cmd *cli.Command) ([]string, error) {
	configured := l.Cfg.Command
	if cmd.Subcommand == cli.Shell {
		return append([]string{}, policy.ShellCommand...), nil
	}
	if len(cmd.CommandArgs) > 0 {
		return append([]string{}, cmd.CommandArgs...), nil
	}
	if len(configured) > 0 {
		return append([]string{}, configured...), nil
	}
	return append([]string{}, policy.DefaultCommand...), nil
}
