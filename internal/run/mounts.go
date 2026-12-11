package run

import (
	"errors"
	"os"
	"strings"

	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

// mounts adds the configured mounts (the local overlay's already merged in).
// Relative sources resolve against the workspace; an omitted target mirrors
// the canonical source. A create: true source is made only after every check
// on its entry passed.
func (l *Launch) mounts() error {
	for index := range l.Cfg.Mounts {
		entry := &l.Cfg.Mounts[index]
		if entry.Source == "" {
			return errors.New(`mount entry missing "source"`)
		}
		sourcePath := entry.Source
		if !strings.HasPrefix(sourcePath, "/") {
			sourcePath = l.Workspace + "/" + sourcePath
		}
		if !exists(sourcePath) && !entry.Create {
			return errors.New("mount source does not exist: " + entry.Source)
		}
		absSource := host.Realpath(sourcePath)
		if err := l.guardHostPaths("mount source", absSource); err != nil {
			return err
		}

		target := absSource
		if entry.Target != nil {
			target = *entry.Target
			if !strings.HasPrefix(target, "/") {
				return errors.New("mount target must be absolute: " + target)
			}
		}
		literal := target
		target = host.Realpath(target)
		switch {
		case policy.PathsOverlap(target, policy.BakedRoots...):
			return errors.New("mount target " + target + " shadows a baked config/plugin path")
		case policy.PathsOverlap(target, policy.SystemRoots...):
			return errors.New("mount target " + target + " shadows a container system path")
		case policy.PathsOverlap(target, l.Workspace):
			return errors.New("mount target " + target + " overlaps the workspace " + l.Workspace)
		case l.hostEngine() && policy.PathsOverlap(target, policy.ContainerSocketTarget):
			return errors.New("mount target " + target + " shadows the managed container-engine socket")
		case l.nested() && policy.PathsOverlap(target, policy.NestedStorageMount):
			return errors.New("mount target " + target + " shadows the nested engine's storage volume")
		}
		for _, reserved := range []string{target, literal} {
			if policy.PathsOverlap(reserved, policy.MountTargetReservedRoots...) {
				return errors.New("mount target " + literal + " shadows a container system path")
			}
		}

		if entry.Create && !exists(sourcePath) {
			if err := os.MkdirAll(absSource, 0o755); err != nil {
				return errors.New("unable to create mount source " + absSource + ": " + err.Error())
			}
		}

		flag := absSource + ":" + target
		if entry.ReadOnly {
			flag += ":ro"
		}
		l.add("-v", flag)
	}
	return nil
}
