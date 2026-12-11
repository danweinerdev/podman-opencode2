package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMountTargetTraversal ports _mount_target_traversal.
func TestMountTargetTraversal(t *testing.T) {
	s := newSuite(t)
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/mnt/../opt/opencode"},
	}})
	s.fails(s.workspace, "launcher accepted a mount target that traverses into a baked path", nil, opts{},
		"shadows a baked config/plugin path")
}

// TestMountTargetSystemPaths ports _mount_target_system_paths.
func TestMountTargetSystemPaths(t *testing.T) {
	s := newSuite(t)
	targets := []string{"/usr", "/usr/local/libexec", "/etc/hosts", "/bin/sh",
		"/sbin", "/lib", "/lib64",
		// Reserved beyond SYSTEM_ROOTS: the kernel's virtual filesystems and
		// the paths the image symlinks into /run or /usr. The host need not
		// have the same symlinks, so the target as written is checked too.
		"/sys", "/proc", "/dev", "/var/lock", "/var/lib/rpm"}

	refuse := func(workspace string, env map[string]string, mode string) {
		cfg := filepath.Join(workspace, ".opencode-sandbox.json")
		for _, target := range targets {
			s.setConfig(cfg, map[string]any{"mounts": []any{
				map[string]any{"source": ".", "target": target},
			}})
			s.fails(workspace, fmt.Sprintf("%s accepted a mount target shadowing %s", mode, target),
				nil, opts{env: env}, "shadows a container system path")
		}
	}

	off := s.mkdir("system-target-off")
	s.writeJSON(filepath.Join(off, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"},
	})
	refuse(off, nil, "engine-free mode")

	host := s.mkdir("system-target-host")
	hostRuntime := s.mkdir("system-target-host-runtime")
	makeUnixSocket(t, filepath.Join(hostRuntime, "podman", "podman.sock"))
	s.writeJSON(filepath.Join(host, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": "host", "command": []any{"/bin/true"},
	})
	refuse(host, map[string]string{"XDG_RUNTIME_DIR": hostRuntime}, `containers "host"`)

	nested := s.mkdir("system-target-nested")
	s.writeJSON(filepath.Join(nested, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": "nested", "command": []any{"/bin/true"},
	})
	refuse(nested, map[string]string{"PODMAN_IMAGE_NESTED_PODMAN": "1"}, "nested mode")

	// /var/run is the image's symlink into /run. On a host where that symlink
	// exists the resolved target already contains the baked /run/opencode, so
	// either guard may be the one that refuses it; on a host without the
	// symlink only the reserved literal catches it.
	offCfg := filepath.Join(off, ".opencode-sandbox.json")
	s.setConfig(offCfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/var/run"},
	}})
	s.fails(off, "engine-free mode accepted a mount target at /var/run", nil, opts{}, "shadows a")
	s.setConfig(offCfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/var/run/x"},
	}})
	s.fails(off, "engine-free mode accepted a mount target below /var/run", nil, opts{}, "shadows a")

	// A non-system target in the same slot still launches.
	s.setConfig(offCfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/mnt/data"},
	}})
	s.ok(off, nil, opts{})
}

// TestWorkspaceReservedTargets ports _workspace_reserved_targets.
func TestWorkspaceReservedTargets(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("reserved-workspace-targets")
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	cases := []struct{ name, target, needle string }{
		{"baked", "/opt", "shadows a baked config/plugin path"},
		{"usr", "/usr", "shadows a container system path"},
		{"etc", "/etc", "shadows a"},
		{"proc", "/proc", "shadows a container system path"},
	}
	for _, item := range cases {
		if !exists(item.target) {
			continue
		}
		link := filepath.Join(s.tmp, "reserved-"+item.name+"-link")
		if err := os.Symlink(item.target, link); err != nil {
			t.Fatal(err)
		}
		s.writeJSON(cfg, map[string]any{
			"image": "opencode2:test", "workspace": link, "containers": false,
			"command": []any{"/bin/true"},
		})
		s.fails(workspace, "launcher accepted a workspace at "+item.target, nil, opts{},
			"workspace", item.needle)
	}
}

// TestMountTargetWorkspace ports _mount_target_workspace.
func TestMountTargetWorkspace(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("mount-over-workspace")
	if err := os.Mkdir(filepath.Join(workspace, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	runtime := s.mkdir("mount-over-workspace-runtime")
	makeUnixSocket(t, filepath.Join(runtime, "podman", "podman.sock"))
	modes := []struct {
		mode any
		env  map[string]string
	}{
		{false, nil},
		{"nested", map[string]string{"PODMAN_IMAGE_NESTED_PODMAN": "1"}},
		{"host", map[string]string{"XDG_RUNTIME_DIR": runtime}},
	}
	for _, item := range modes {
		s.writeJSON(cfg, map[string]any{
			"image": "opencode2:test", "containers": item.mode,
			"mounts": []any{map[string]any{
				"source": ".", "target": filepath.Join(workspace, "subdir"),
			}},
			"command": []any{"/bin/true"},
		})
		s.fails(workspace, fmt.Sprintf("mode %#v accepted a mount over the workspace", item.mode),
			nil, opts{env: item.env}, "overlaps the workspace")
	}
}

// TestWorkspaceContainsProtectedState ports _workspace_contains_protected_state.
func TestWorkspaceContainsProtectedState(t *testing.T) {
	s := newSuite(t)
	hostHome := s.mkdir("host-home")
	if err := os.MkdirAll(filepath.Join(hostHome, ".config", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.deriveConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"),
		filepath.Join(hostHome, ".opencode-sandbox.json"),
		map[string]any{"workspace": hostHome, "mounts": []any{}})
	s.fails(hostHome, "launcher accepted a workspace containing protected host state", nil,
		opts{env: map[string]string{"HOME": hostHome}},
		"overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestMountSourceContainsProtectedState ports _mount_source_contains_protected_state.
func TestMountSourceContainsProtectedState(t *testing.T) {
	s := newSuite(t)
	mountHome := s.mkdir("mount-home")
	if err := os.MkdirAll(filepath.Join(mountHome, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{
		"workspace": ".",
		"mounts": []any{map[string]any{
			"source": mountHome, "target": "/mnt/host-home",
		}},
	})
	s.fails(s.workspace, "launcher accepted a mount source containing protected host state", nil,
		opts{env: map[string]string{"HOME": mountHome}},
		"overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestRootAsMountSource ports _root_as_mount_source.
func TestRootAsMountSource(t *testing.T) {
	s := newSuite(t)
	rootHome := s.mkdir("root-home")
	if err := os.MkdirAll(filepath.Join(rootHome, ".config", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{
		"workspace": ".",
		"mounts": []any{map[string]any{
			"source": "/", "target": "/mnt/host-root",
		}},
	})
	s.fails(s.workspace, "launcher accepted the host root as a mount source", nil,
		opts{env: map[string]string{"HOME": rootHome}},
		"overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestSymlinkedHostState ports _symlinked_host_state.
func TestSymlinkedHostState(t *testing.T) {
	s := newSuite(t)
	symlinkHome := s.mkdir("symlink-home")
	sensitive := s.mkdir("sensitive-target")
	if err := os.Symlink(sensitive, filepath.Join(symlinkHome, ".agents")); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{
		"workspace": ".",
		"mounts": []any{map[string]any{
			"source": sensitive, "target": "/mnt/sensitive",
		}},
	})
	s.fails(s.workspace, "launcher accepted the resolved target of symlinked host state", nil,
		opts{env: map[string]string{"HOME": symlinkHome}},
		"overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestMissingWorkspace ports _missing_workspace.
func TestMissingWorkspace(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("missing-workspace")
	s.deriveConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"),
		filepath.Join(workspace, ".opencode-sandbox.json"),
		map[string]any{
			"workspace": filepath.Join(s.tmp, "missing-workspace-target"),
			"mounts":    []any{},
		})
	s.fails(workspace, "launcher accepted a non-existent workspace", nil, opts{},
		"workspace", "does not exist")
}

// TestMissingMountSource ports _missing_mount_source.
func TestMissingMountSource(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("missing-mount-source")
	s.deriveConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"),
		filepath.Join(workspace, ".opencode-sandbox.json"),
		map[string]any{
			"workspace": ".",
			"mounts": []any{map[string]any{
				"source": "no-such-dir", "target": "/mnt/missing",
			}},
		})
	s.fails(workspace, "launcher accepted a non-existent mount source", nil, opts{},
		"mount source", "does not exist")
}

// TestHostVariableExpansion ports _host_variable_expansion.
func TestHostVariableExpansion(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("host-vars-workspace")
	if err := os.MkdirAll(filepath.Join(workspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	s.writeJSON(cfg, map[string]any{
		"image": "opencode2:test", "workspace": ".", "containers": false,
		"mounts": []any{}, "env": map[string]any{"set": map[string]any{"TZ": "UTC"}},
		"command": []any{"/bin/true"},
	})
	external := s.mkdir("host-vars-external")

	// ${NAME} in a source, a target, and an env.set value.
	s.setConfig(cfg, map[string]any{
		"mounts": []any{map[string]any{
			"source": "${EXPAND_SOURCE}", "target": "${EXPAND_TARGET}",
		}},
		"env": map[string]any{"set": map[string]any{
			"TZ":       "UTC",
			"GREETING": "hello ${EXPAND_VALUE}",
		}},
	})
	s.ok(workspace, nil, opts{env: map[string]string{
		"EXPAND_SOURCE": external,
		"EXPAND_TARGET": "/mnt/expanded-target",
		"EXPAND_VALUE":  "world",
	}})
	argv := s.argv()
	s.hasLine(argv, external+":/mnt/expanded-target", "argv")
	s.hasLine(argv, "GREETING=hello world", "argv")

	// A fallback applies when the variable is unset, and a relative fallback
	// resolves against the workspace like any other source.
	s.setConfig(cfg, map[string]any{
		"mounts": []any{map[string]any{
			"source": "${EXPAND_UNSET:-data}", "target": "/mnt/fallback",
		}},
		"env": map[string]any{"set": map[string]any{"TZ": "${EXPAND_UNSET:-fallback-tz}"}},
	})
	s.ok(workspace, nil, opts{})
	argv = s.argv()
	s.hasLine(argv, filepath.Join(workspace, "data")+":/mnt/fallback", "argv")
	s.hasLine(argv, "TZ=fallback-tz", "argv")

	// :- also falls back when the variable is set but empty.
	s.setConfig(cfg, map[string]any{
		"mounts": []any{map[string]any{
			"source": "data", "target": "/mnt/${EXPAND_EMPTY:-empty-target}",
		}},
		"env": map[string]any{"set": map[string]any{"TZ": "${EXPAND_EMPTY:-from-fallback}"}},
	})
	s.ok(workspace, nil, opts{env: map[string]string{"EXPAND_EMPTY": ""}})
	argv = s.argv()
	s.hasLine(argv, filepath.Join(workspace, "data")+":/mnt/empty-target", "argv")
	s.hasLine(argv, "TZ=from-fallback", "argv")

	// $$ is one literal $, in a value and in a target.
	s.setConfig(cfg, map[string]any{
		"mounts": []any{map[string]any{
			"source": "data", "target": "/mnt/literal$$target",
		}},
		"env": map[string]any{"set": map[string]any{"TZ": "cost: $$5"}},
	})
	s.ok(workspace, nil, opts{})
	argv = s.argv()
	s.hasLine(argv, filepath.Join(workspace, "data")+":/mnt/literal$target", "argv")
	s.hasLine(argv, "TZ=cost: $5", "argv")

	// A $ that starts no well-formed ${...} is refused, naming the field.
	for _, value := range []string{"bare $NAME", "trailing $", "${1BAD}", "${UNCLOSED"} {
		s.setConfig(cfg, map[string]any{
			"mounts": []any{},
			"env":    map[string]any{"set": map[string]any{"TZ": value}},
		})
		s.fails(workspace, fmt.Sprintf("launcher accepted malformed env.set value %q", value), nil, opts{},
			"env.set.TZ", "malformed variable expansion")
	}
	s.setConfig(cfg, map[string]any{
		"mounts": []any{map[string]any{"source": ".", "target": "/mnt/${1BAD}"}},
		"env":    map[string]any{"set": map[string]any{"TZ": "UTC"}},
	})
	s.fails(workspace, "launcher accepted a malformed mount target", nil, opts{},
		"mounts[0].target", "malformed variable expansion")

	// An unset variable without a fallback stops the launch, naming both the
	// variable and the field.
	s.setConfig(cfg, map[string]any{
		"mounts": []any{map[string]any{"source": "${EXPAND_MISSING}", "target": "/mnt/x"}},
		"env":    map[string]any{"set": map[string]any{"TZ": "UTC"}},
	})
	s.fails(workspace, "launcher accepted an unset mount source variable", nil,
		opts{env: map[string]string{"EXPAND_MISSING": ""}},
		"mounts[0].source", "EXPAND_MISSING", "not set")
	s.setConfig(cfg, map[string]any{
		"mounts": []any{},
		"env":    map[string]any{"set": map[string]any{"TZ": "${EXPAND_MISSING}"}},
	})
	s.fails(workspace, "launcher accepted an unset env.set variable", nil,
		opts{env: map[string]string{"EXPAND_MISSING": ""}},
		"env.set.TZ", "EXPAND_MISSING", "not set")
}

// TestMountCreate ports _mount_create.
func TestMountCreate(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("mount-create-workspace")
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	s.writeJSON(cfg, map[string]any{
		"image": "opencode2:test", "workspace": ".", "containers": false,
		"mounts": []any{}, "env": map[string]any{"set": map[string]any{"TZ": "UTC"}},
		"command": []any{"/bin/true"},
	})

	s.setConfig(cfg, map[string]any{"mounts": []any{map[string]any{
		"source": "created/deep", "target": "/mnt/created", "create": true,
	}}})
	// The leaf is created like mkdir -p with mode 0o755, subject to umask.
	expectedMode := expectedDirMode(t, s.tmp)
	s.ok(workspace, nil, opts{})
	created := filepath.Join(workspace, "created", "deep")
	info, err := os.Stat(created)
	if err != nil || !info.IsDir() {
		t.Fatalf("create did not make the missing mount source: %v", err)
	}
	if info.Mode().Perm() != expectedMode {
		t.Fatalf("created mount source mode %#o != %#o", info.Mode().Perm(), expectedMode)
	}
	s.hasLine(s.argv(), created+":/mnt/created", "argv")

	// An existing source that is not a directory is left alone.
	sourceFile := filepath.Join(s.tmp, "mount-create-file")
	if err := os.WriteFile(sourceFile, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.setConfig(cfg, map[string]any{"mounts": []any{map[string]any{
		"source": sourceFile, "target": "/mnt/created-file", "create": true,
	}}})
	s.ok(workspace, nil, opts{})
	s.hasLine(s.argv(), sourceFile+":/mnt/created-file", "argv")
	if raw, err := os.ReadFile(sourceFile); err != nil || string(raw) != "keep\n" {
		t.Fatalf("create changed an existing non-directory source: %q %v", raw, err)
	}

	// A refused target creates nothing.
	s.setConfig(cfg, map[string]any{"mounts": []any{map[string]any{
		"source": "refused-target", "target": "/usr", "create": true,
	}}})
	s.fails(workspace, "launcher accepted a created mount shadowing a system path", nil, opts{},
		"shadows a container system path")
	if exists(filepath.Join(workspace, "refused-target")) {
		t.Fatal("a refused mount target still created its source")
	}

	// A source that overlaps host state is refused and creates nothing.
	protectedHome := s.mkdir("mount-create-home")
	if err := os.MkdirAll(filepath.Join(protectedHome, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.setConfig(cfg, map[string]any{"mounts": []any{map[string]any{
		"source": filepath.Join(protectedHome, ".agents", "child"),
		"target": "/mnt/protected-child", "create": true,
	}}})
	s.fails(workspace, "launcher accepted a created mount overlapping host state", nil,
		opts{env: map[string]string{"HOME": protectedHome}}, "overlaps host OpenCode")
	if exists(filepath.Join(protectedHome, ".agents", "child")) {
		t.Fatal("a refused mount source was created anyway")
	}

	// Without create a missing source still fails; null and false are the
	// same as absent.
	for _, item := range []struct {
		set   bool
		value any
	}{{false, nil}, {true, nil}, {true, false}} {
		mount := map[string]any{"source": "missing-no-create", "target": "/mnt/missing"}
		if item.set {
			mount["create"] = item.value
		}
		s.setConfig(cfg, map[string]any{"mounts": []any{mount}})
		s.fails(workspace, fmt.Sprintf("launcher accepted a missing source with create %#v", item.value),
			nil, opts{}, "mount source", "does not exist", "missing-no-create")
		if exists(filepath.Join(workspace, "missing-no-create")) {
			t.Fatalf("create %#v created a missing mount source", item.value)
		}
	}

	// Any other create value is a config error.
	for _, value := range []any{"true", 1, []any{"x"}} {
		s.setConfig(cfg, map[string]any{"mounts": []any{map[string]any{
			"source": ".", "target": "/mnt/invalid-create", "create": value,
		}}})
		s.fails(workspace, fmt.Sprintf("launcher accepted create value %#v", value), nil, opts{},
			"create", "boolean")
	}
}

// TestGitLinkedWorktree ports _git_linked_worktree.
func TestGitLinkedWorktree(t *testing.T) {
	s := newSuite(t)
	source := s.dir("git-source")
	worktree := s.dir("git-linked-worktree")
	gitRun(t, "init", "-q", "--initial-branch=main", source)
	gitRun(t, "-C", source, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"commit", "-qm", "initial", "--allow-empty")
	gitRun(t, "-C", source, "worktree", "add", "-q", "--detach", worktree, "HEAD")
	s.writeJSON(filepath.Join(worktree, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "command": []any{"/bin/true"},
	})
	gitDir := gitRun(t, "-C", worktree, "rev-parse", "--git-dir")
	commonDir := gitRun(t, "-C", worktree, "rev-parse", "--git-common-dir")
	configPath := filepath.Join(worktree, ".opencode-sandbox.json")
	s.ok(worktree, nil, opts{})
	s.hasLine(s.argv(), commonDir+":"+commonDir, "argv")

	// The workspace and its external Git metadata are mounted at their host
	// paths in every container-access mode, so the pointer resolves inside
	// the sandbox regardless of the engine.
	runtime := s.mkdir("git-linked-worktree-runtime")
	makeUnixSocket(t, filepath.Join(runtime, "podman", "podman.sock"))
	modes := []struct {
		mode any
		env  map[string]string
	}{
		{false, nil},
		{"host", map[string]string{"XDG_RUNTIME_DIR": runtime}},
	}
	for _, item := range modes {
		s.writeJSON(configPath, map[string]any{
			"image": "opencode2:test", "containers": item.mode, "command": []any{"/bin/true"},
		})
		s.ok(worktree, nil, opts{env: item.env})
		argv := s.argv()
		s.hasLine(argv, commonDir+":"+commonDir, "argv")
		s.hasLine(argv, worktree+":"+worktree, "argv")
		s.hasLine(argv, worktree, "argv")
	}
	s.writeJSON(configPath, map[string]any{
		"image": "opencode2:test", "command": []any{"/bin/true"},
	})

	relative, err := filepath.Rel(worktree, gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+relative+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.ok(worktree, nil, opts{})
	s.hasLine(s.argv(), commonDir+":"+commonDir, "argv")

	// A stale .git pointer is an actionable error rather than a silent
	// omission.
	if err := os.WriteFile(filepath.Join(worktree, ".git"),
		[]byte("gitdir: ../missing-worktree-metadata\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.fails(worktree, "launcher accepted a stale linked-worktree gitdir pointer", nil, opts{},
		"linked-worktree", "gitdir", "does not exist")

	// Linked worktree support must apply the same protection to the external
	// Git metadata root before mounting it into the container.
	gitHome := s.dir("git-home")
	protectedRepo := filepath.Join(gitHome, ".agents", "main")
	protectedWorktree := s.dir("git-worktree")
	gitRun(t, "init", "-q", "--initial-branch=main", protectedRepo)
	gitRun(t, "-C", protectedRepo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"commit", "-qm", "initial", "--allow-empty")
	gitRun(t, "-C", protectedRepo, "worktree", "add", "-q", "-b", "smoke", protectedWorktree)
	s.deriveConfig(filepath.Join(s.workspace, ".opencode-sandbox.json"),
		filepath.Join(protectedWorktree, ".opencode-sandbox.json"),
		map[string]any{"workspace": ".", "mounts": []any{}})
	s.fails(protectedWorktree, "launcher accepted a protected linked-worktree common directory", nil,
		opts{env: map[string]string{"HOME": gitHome}},
		"git metadata directory", "overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestCustomXDGState ports _custom_xdg_state.
func TestCustomXDGState(t *testing.T) {
	s := newSuite(t)
	xdgHome := s.mkdir("xdg-home")
	customXDG := s.mkdir("custom-xdg-data")
	if err := os.MkdirAll(filepath.Join(customXDG, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{
		"workspace": ".",
		"mounts": []any{map[string]any{
			"source": customXDG, "target": "/mnt/xdg-data",
		}},
	})
	s.fails(s.workspace, "launcher accepted an ancestor of custom XDG OpenCode state", nil,
		opts{env: map[string]string{"HOME": xdgHome, "XDG_DATA_HOME": customXDG}},
		"overlaps host OpenCode/.agents/.claude/.mcp state")
}

// TestRelativeMountSource ports _relative_mount_source.
func TestRelativeMountSource(t *testing.T) {
	s := newSuite(t)
	relativeHome := s.mkdir("relative-home")
	relativeWorkspace := s.mkdir("relative-workspace")
	if err := os.MkdirAll(filepath.Join(relativeWorkspace, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(s.workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{
		"workspace": relativeWorkspace,
		"mounts":    []any{map[string]any{"source": "data", "target": "/mnt/data"}},
	})
	s.ok(s.workspace, nil, opts{env: map[string]string{"HOME": relativeHome}})
	s.hasLine(s.argv(), filepath.Join(relativeWorkspace, "data")+":/mnt/data", "argv")
}
