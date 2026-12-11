package host

import (
	"os"
	"strings"
	"syscall"
)

// Getwd returns the kernel's view of the working directory, which is
// symlink-free. os.Getwd may return $PWD instead.
func Getwd() (string, error) {
	return syscall.Getwd()
}

// Realpath resolves path the way a non-strict realpath does: symlinks are
// resolved for the part of the path that exists, the rest is normalised
// lexically ("." dropped, ".." removes the previous component), and a symlink
// loop leaves the looping link unresolved. A relative path is resolved
// against the working directory. It never fails. Overlap guards need this
// for paths that do not exist yet, which filepath.EvalSymlinks cannot give.
func Realpath(path string) string {
	type part struct {
		name   string
		marker bool // a resolved-symlink marker: the next entry is its path
	}
	var rest []part
	pieces := strings.Split(path, "/")
	for i := len(pieces) - 1; i >= 0; i-- {
		rest = append(rest, part{name: pieces[i]})
	}
	partCount := len(pieces)

	resolved := "/"
	if !strings.HasPrefix(path, "/") {
		if cwd, err := Getwd(); err == nil {
			resolved = cwd
		}
	}
	// seen maps a symlink path to its fully resolved target, or to nil while
	// it is still being resolved (a second visit then is a loop).
	seen := map[string]*string{}

	pop := func() part {
		p := rest[len(rest)-1]
		rest = rest[:len(rest)-1]
		return p
	}
	for partCount > 0 {
		p := pop()
		if p.marker {
			linkPath := pop().name
			target := resolved
			seen[linkPath] = &target
			continue
		}
		partCount--
		name := p.name
		if name == "" || name == "." {
			continue
		}
		if name == ".." {
			resolved = resolved[:strings.LastIndexByte(resolved, '/')]
			if resolved == "" {
				resolved = "/"
			}
			continue
		}
		var next string
		if resolved == "/" {
			next = "/" + name
		} else {
			next = resolved + "/" + name
		}
		info, err := os.Lstat(next)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			resolved = next
			continue
		}
		if target, ok := seen[next]; ok {
			if target != nil {
				resolved = *target
				continue
			}
			resolved = next // a symlink loop
			continue
		}
		link, err := os.Readlink(next)
		if err != nil {
			resolved = next
			continue
		}
		if strings.HasPrefix(link, "/") {
			resolved = "/"
		}
		seen[next] = nil
		rest = append(rest, part{name: next}, part{marker: true})
		targetParts := strings.Split(link, "/")
		for i := len(targetParts) - 1; i >= 0; i-- {
			rest = append(rest, part{name: targetParts[i]})
		}
		partCount += len(targetParts)
	}
	return resolved
}
