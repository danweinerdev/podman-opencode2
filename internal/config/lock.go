package config

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Lock takes an exclusive advisory lock that serialises edits of the sandbox
// config at path, and returns the function that releases it. Two secrets
// commands in one workspace would otherwise both read the config and the
// later write would drop the earlier opt-in.
//
// The lock is an flock on the directory that holds the config, or the
// directory of its target when path is a symlink, so no lock file appears in
// the workspace and workspaces sharing one config through symlinks lock the
// same place. The kernel releases it if the process exits without unlocking.
func Lock(path string) (func(), error) {
	dir := filepath.Dir(path)
	if target, err := filepath.EvalSymlinks(path); err == nil {
		dir = filepath.Dir(target)
	}
	handle, err := os.Open(dir)
	if err != nil {
		return nil, errors.New("unable to lock the sandbox config directory: " + dir)
	}
	for {
		err = syscall.Flock(int(handle.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = handle.Close()
		return nil, errors.New("unable to lock the sandbox config directory: " + dir)
	}
	return func() { _ = handle.Close() }, nil
}
