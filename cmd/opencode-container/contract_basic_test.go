package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBasicEnvForwarding ports _basic_env_forwarding.
func TestBasicEnvForwarding(t *testing.T) {
	s := newSuite(t)
	s.ok(s.workspace, nil, opts{env: map[string]string{
		"OPENAI_API_KEY": "launch-secret-sentinel",
		"EMPTY_FORWARD":  "",
	}})
	argv := s.argv()
	s.hasLine(argv, "OPENAI_API_KEY", "argv")
	s.hasLine(argv, "EMPTY_FORWARD", "argv")
	s.hasLine(argv, "TZ=UTC", "argv")
	// Engine-free mode starts as the image user, so there is no pre-drop
	// window: values stay `-e` and no agent environment file is written.
	s.noSubstring(argv, ":/run/opencode/agent-env:ro", "argv")
	s.noSubstring(argv, "OPENCODE_AGENT_CAPABILITIES", "argv")
	key := sha256Short(s.workspace)
	s.hasLine(argv, fmt.Sprintf("opencode2-data-%s:/var/lib/opencode-data:U", key), "argv")
	s.hasLine(argv, "XDG_DATA_HOME=/var/lib/opencode-data", "argv")
	s.hasLine(argv, "XDG_STATE_HOME=/var/lib/opencode-data/state", "argv")
	s.hasLine(argv, fmt.Sprintf("%s:%s", s.workspace, s.workspace), "argv")
	s.hasLine(argv, s.workspace, "argv")
	s.noSubstring(argv, "/workspace/", "argv")
	s.noSubstring(argv, ":/src", "argv")
	s.noSubstring(argv, "/run/opencode-container-engine.sock", "argv")
	if got := s.count(argv, "OPENAI_API_KEY"); got != 1 {
		t.Fatalf("OPENAI_API_KEY was forwarded %d times, not once", got)
	}
	s.noSubstring(argv, "launch-secret-sentinel", "argv")
	env := s.envLines()
	s.hasLine(env, "OPENAI_API_KEY=launch-secret-sentinel", "env")
	s.hasLine(env, "EMPTY_FORWARD_SET=x", "env")
	s.hasLine(env, "EMPTY_FORWARD=", "env")
}

// TestSeccompConfig ports _seccomp_config.
func TestSeccompConfig(t *testing.T) {
	s := newSuite(t)
	workspace := func(name string, seccomp any, set bool) string {
		root := s.mkdir("seccomp-" + name)
		config := map[string]any{
			"image":     "opencode2:test",
			"workspace": ".",
			"command":   []any{"/bin/true"},
		}
		if set {
			config["seccomp"] = seccomp
		}
		s.writeJSON(filepath.Join(root, ".opencode-sandbox.json"), config)
		return root
	}

	// Missing and null retain the engine's default seccomp policy: the
	// launcher's existing label security option is the only one emitted.
	for _, item := range []struct {
		name string
		set  bool
		val  any
	}{{"missing", false, nil}, {"null", true, nil}} {
		root := workspace(item.name, item.val, item.set)
		s.ok(root, nil, opts{})
		s.noSubstring(s.argv(), "seccomp=", "argv")
	}

	root := workspace("unconfined", "unconfined", true)
	s.ok(root, nil, opts{})
	s.hasLine(s.argv(), "seccomp=unconfined", "argv")

	// A relative profile is rooted at the invocation/config directory, not at
	// any configured workspace redirect, and Podman gets its real path.
	root = workspace("relative", "profiles/filter.json", true)
	profile := filepath.Join(root, "profiles", "filter.json")
	if err := os.Mkdir(filepath.Join(root, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	redirected := s.mkdir("seccomp-redirected-workspace")
	s.setConfig(filepath.Join(root, ".opencode-sandbox.json"), map[string]any{"workspace": redirected})
	s.ok(root, nil, opts{})
	s.hasLine(s.argv(), "seccomp="+realpath(t, profile), "argv")

	absoluteProfile := filepath.Join(s.tmp, "absolute-seccomp.json")
	if err := os.WriteFile(absoluteProfile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	absoluteLink := filepath.Join(s.tmp, "absolute-seccomp-link.json")
	if err := os.Symlink(absoluteProfile, absoluteLink); err != nil {
		t.Fatal(err)
	}
	root = workspace("absolute", absoluteLink, true)
	s.ok(root, nil, opts{})
	s.hasLine(s.argv(), "seccomp="+realpath(t, absoluteProfile), "argv")

	invalid := []struct {
		name string
		val  any
	}{
		{"boolean", false},
		{"number", 1},
		{"array", []any{"profile.json"}},
		{"object", map[string]any{"profile": "profile.json"}},
	}
	for _, item := range invalid {
		root := workspace("invalid-"+item.name, item.val, true)
		s.fails(root, "launcher accepted "+item.name+" seccomp value", nil, opts{},
			"seccomp", "string")
	}

	for _, item := range []struct{ name, text string }{{"empty", ""}, {"whitespace", " \t\n"}} {
		root := workspace(item.name, item.text, true)
		s.fails(root, "launcher accepted "+item.name+" seccomp value", nil, opts{},
			"seccomp", "empty")
	}

	root = workspace("missing-profile", "profiles/missing.json", true)
	s.fails(root, "launcher accepted a missing seccomp profile", nil, opts{},
		"seccomp", "exist")

	root = workspace("directory-profile", "profiles", true)
	if err := os.Mkdir(filepath.Join(root, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.fails(root, "launcher accepted a directory as a seccomp profile", nil, opts{},
		"seccomp", "regular file")

	// The dedicated field does not widen runtime_args: generic security
	// options remain outside its intentionally narrow pass-through list.
	root = workspace("runtime-arg", nil, false)
	s.setConfig(filepath.Join(root, ".opencode-sandbox.json"), map[string]any{
		"runtime_args": []any{"--security-opt=seccomp=unconfined"},
	})
	s.fails(root, "launcher accepted a generic security option in runtime_args", nil, opts{},
		"runtime_args", "not allowed")
}

// TestContainersSocketSelection ports _containers_socket_selection.
func TestContainersSocketSelection(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("containers-workspace")
	if err := os.Mkdir(filepath.Join(workspace, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	runtime := s.mkdir("containers-runtime")
	makeUnixSocket(t, filepath.Join(runtime, "podman", "podman.sock"))
	makeUnixSocket(t, filepath.Join(runtime, "docker.sock"))
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image":      "opencode2:test",
		"containers": "host",
		"workdir":    "subdir",
		"env": map[string]any{
			"set": map[string]any{
				"CONTAINER_HOST": "tcp://must-not-win.invalid",
				"DOCKER_HOST":    "tcp://must-not-win.invalid",
			},
		},
		"command": []any{"/bin/true"},
	})
	env := map[string]string{"XDG_RUNTIME_DIR": runtime}
	s.ok(workspace, nil, opts{env: env})
	argv := s.argv()
	s.hasLine(argv, fmt.Sprintf("%s/podman/podman.sock:/run/opencode-container-engine.sock", runtime), "argv")
	s.noSubstring(argv, fmt.Sprintf("%s/docker.sock:/run/opencode-container-engine.sock", runtime), "argv")
	s.hasLine(argv, fmt.Sprintf("%s:%s", workspace, workspace), "argv")
	s.hasLine(argv, fmt.Sprintf("%s/subdir", workspace), "argv")
	s.hasLine(argv, "CONTAINER_HOST=unix:///run/opencode-container-engine.sock", "argv")
	s.hasLine(argv, "DOCKER_HOST=unix:///run/opencode-container-engine.sock", "argv")
	s.noSubstring(argv, "must-not-win.invalid", "argv")
	s.noSubstring(argv, "/workspace/", "argv")
	s.noSubstring(argv, ":/src", "argv")

	// Workdirs and additional mounts may not escape or shadow the workspace
	// whose host path nested container bind mounts rely on.
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	s.setConfig(cfg, map[string]any{"workdir": "../outside"})
	s.fails(workspace, `containers "host" accepted a workdir outside the workspace`, nil, opts{env: env},
		"workdir", "workspace")
	s.setConfig(cfg, map[string]any{
		"workdir": ".",
		"mounts": []any{map[string]any{
			"source": ".", "target": filepath.Join(workspace, "subdir"),
		}},
	})
	s.fails(workspace, `containers "host" accepted a mount overlapping the workspace`, nil, opts{env: env},
		"overlaps the workspace")
}

// TestContainersRootlessDocker ports _containers_rootless_docker.
func TestContainersRootlessDocker(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("docker-workspace")
	runtime := s.mkdir("docker-runtime")
	makeUnixSocket(t, filepath.Join(runtime, "docker.sock"))
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": "host", "command": []any{"/bin/true"},
	})
	s.ok(workspace, nil, opts{env: map[string]string{
		"XDG_RUNTIME_DIR": runtime,
		"FAKE_UID":        "424242",
	}})
	argv := s.argv()
	s.hasLine(argv, fmt.Sprintf("%s/docker.sock:/run/opencode-container-engine.sock", runtime), "argv")
	s.noLine(argv, "keep-groups", "argv")
}

// TestContainersInvalidMode ports _containers_invalid_mode.
func TestContainersInvalidMode(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("containers-invalid")
	values := []any{"true", "false", "Nested", "", 1, []any{"nested"}, map[string]any{"mode": "nested"}}
	for _, value := range values {
		s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{"containers": value})
		_ = os.Remove(s.argvLog)
		s.fails(workspace, fmt.Sprintf("launcher accepted containers value %#v", value), nil, opts{},
			"containers", "host", "nested")
		if exists(s.argvLog) {
			t.Fatalf("containers value %#v reached podman run", value)
		}
	}
}

// TestContainersHostSocket ports _containers_host_socket.
func TestContainersHostSocket(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("containers-host")
	runtime := s.mkdir("containers-host-runtime")
	makeUnixSocket(t, filepath.Join(runtime, "podman", "podman.sock"))
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": "host",
		"env":     map[string]any{"set": map[string]any{"HOST_MODE_VALUE": "kept as -e"}},
		"command": []any{"/bin/true"},
	})
	s.ok(workspace, nil, opts{env: map[string]string{"XDG_RUNTIME_DIR": runtime}})
	argv := s.argv()
	s.hasLine(argv, fmt.Sprintf("%s/podman/podman.sock:/run/opencode-container-engine.sock", runtime), "argv")
	s.hasLine(argv, "CONTAINER_HOST=unix:///run/opencode-container-engine.sock", "argv")
	s.hasLine(argv, "DOCKER_HOST=unix:///run/opencode-container-engine.sock", "argv")
	// Host mode also starts as the image user: project env stays `-e`.
	s.hasLine(argv, "HOST_MODE_VALUE=kept as -e", "argv")
	s.noSubstring(argv, ":/run/opencode/agent-env:ro", "argv")
	s.hasLine(argv, fmt.Sprintf("%s:%s", workspace, workspace), "argv")
	s.noLine(argv, "SYS_ADMIN", "argv")
	s.noLine(argv, "--entrypoint", "argv")
	s.noSubstring(argv, "/var/lib/opencode-containers", "argv")
}

// TestContainersDefaultIsNested ports _containers_default_is_nested.
func TestContainersDefaultIsNested(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("containers-default")
	if err := os.Mkdir(filepath.Join(workspace, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	runtime := s.mkdir("containers-default-runtime")
	// A reachable host socket must still not be mounted by default.
	makeUnixSocket(t, filepath.Join(runtime, "podman", "podman.sock"))
	base := map[string]any{
		"image": "opencode2:test", "workspace": ".", "workdir": "subdir",
		"command": []any{"/bin/true"},
	}
	comparable := func(lines []string) []string {
		out := make([]string, len(lines))
		for index, arg := range lines {
			if strings.HasSuffix(arg, ":/run/opencode/agent-env:ro") {
				out[index] = "<agent-env>:/run/opencode/agent-env:ro"
			} else {
				out[index] = arg
			}
		}
		return out
	}
	var argvs [][]string
	var labels []any
	for _, value := range []any{nil, true, "nested"} {
		document := map[string]any{}
		for key, item := range base {
			document[key] = item
		}
		if value != nil {
			document["containers"] = value
		}
		s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), document)
		s.ok(workspace, nil, opts{env: map[string]string{"XDG_RUNTIME_DIR": runtime}})
		argvs = append(argvs, s.argv())
		labels = append(labels, value)
	}
	for index := 1; index < len(argvs); index++ {
		if !sameStrings(comparable(argvs[index]), comparable(argvs[0])) {
			t.Fatalf("containers %#v differs from the unset default:\n%s\n---\n%s",
				labels[index], strings.Join(argvs[0], "\n"), strings.Join(argvs[index], "\n"))
		}
	}

	argv := argvs[0]
	key := sha256Short(workspace)
	for _, pair := range [][2]string{
		{"--user", "0"},
		{"--entrypoint", "/usr/local/libexec/opencode-entrypoint"},
		{"--cap-add", "SYS_ADMIN"},
		{"--security-opt", "systempaths=unconfined"},
		{"--device", "/dev/net/tun"},
		{"-v", fmt.Sprintf("opencode2-containers-%s:/var/lib/opencode-containers", key)},
	} {
		if !hasPair(argv, pair[0], pair[1]) {
			t.Fatalf("default nested argv lacks %s %s:\n%s", pair[0], pair[1], strings.Join(argv, "\n"))
		}
	}
	// Starting as root, :U would chown the user's data volume to root.
	s.hasLine(argv, fmt.Sprintf("opencode2-data-%s:/var/lib/opencode-data", key), "argv")
	s.noSubstring(argv, "opencode-data:U", "argv")
	s.hasLine(argv, fmt.Sprintf("%s:%s", workspace, workspace), "argv")
	s.hasLine(argv, fmt.Sprintf("%s/subdir", workspace), "argv")
	// No host engine: no socket and no client variables.
	s.noSubstring(argv, "/run/opencode-container-engine.sock", "argv")
	s.noSubstring(argv, "CONTAINER_HOST", "argv")
	s.noSubstring(argv, "DOCKER_HOST", "argv")
	s.noSubstring(argv, "/workspace/", "argv")
	s.noSubstring(argv, ":/src", "argv")
}

// TestContainersFalseHasNoEngine ports _containers_false_has_no_engine.
func TestContainersFalseHasNoEngine(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("containers-off")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "containers": false, "command": []any{"/bin/true"},
	})
	s.ok(workspace, nil, opts{})
	argv := s.argv()
	key := sha256Short(workspace)
	for _, absent := range []string{"--user", "--entrypoint", "--cap-add", "--device",
		"systempaths=unconfined", "SYS_ADMIN", "/dev/net/tun"} {
		s.noLine(argv, absent, "argv")
	}
	s.noSubstring(argv, "/run/opencode-container-engine.sock", "argv")
	s.noSubstring(argv, "CONTAINER_HOST", "argv")
	s.noSubstring(argv, "/var/lib/opencode-containers", "argv")
	s.hasLine(argv, fmt.Sprintf("opencode2-data-%s:/var/lib/opencode-data:U", key), "argv")
	s.hasLine(argv, fmt.Sprintf("%s:%s", workspace, workspace), "argv")
	s.noSubstring(argv, "/workspace/", "argv")
	s.noSubstring(argv, ":/src", "argv")
}

// TestContainersNested ports _containers_nested.
func TestContainersNested(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("containers-nested")
	if err := os.Mkdir(filepath.Join(workspace, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	runtime := s.mkdir("containers-nested-runtime")
	// A reachable host socket must still not be mounted in nested mode.
	makeUnixSocket(t, filepath.Join(runtime, "podman", "podman.sock"))
	cfg := filepath.Join(workspace, ".opencode-sandbox.json")
	s.writeJSON(cfg, map[string]any{
		"image": "opencode2:test", "containers": "nested", "workdir": "subdir",
		"command": []any{"/bin/true"},
	})
	nestedEnv := map[string]string{"XDG_RUNTIME_DIR": runtime, "PODMAN_IMAGE_NESTED_PODMAN": "1"}
	s.ok(workspace, nil, opts{env: nestedEnv})
	argv := s.argv()
	key := sha256Short(workspace)
	for _, pair := range [][2]string{
		{"--user", "0"},
		{"--entrypoint", "/usr/local/libexec/opencode-entrypoint"},
		{"--cap-add", "SYS_ADMIN"},
		{"--security-opt", "systempaths=unconfined"},
		{"--security-opt", "label=disable"},
		{"--device", "/dev/net/tun"},
		{"-v", fmt.Sprintf("opencode2-containers-%s:/var/lib/opencode-containers", key)},
	} {
		if !hasPair(argv, pair[0], pair[1]) {
			t.Fatalf("nested argv lacks %s %s:\n%s", pair[0], pair[1], strings.Join(argv, "\n"))
		}
	}
	// The capability variable is always passed, empty when nothing is
	// configured, so an image ENV cannot supply the list.
	s.hasLine(argv, "OPENCODE_AGENT_CAPABILITIES=", "argv")
	if got := s.count(argv, "OPENCODE_AGENT_CAPABILITIES="); got != 1 {
		t.Fatalf("nested mode passed the capability variable %d times", got)
	}
	s.hasLine(argv, "--userns=keep-id", "argv")
	s.noLine(argv, "/dev/fuse", "argv")
	s.noLine(argv, "--privileged", "argv")
	// Starting as root, :U would chown the user's data volume to root.
	s.hasLine(argv, fmt.Sprintf("opencode2-data-%s:/var/lib/opencode-data", key), "argv")
	s.noSubstring(argv, "opencode-data:U", "argv")
	s.hasLine(argv, "OPENCODE_DATA_MOUNT=/var/lib/opencode-data", "argv")
	s.hasLine(argv, fmt.Sprintf("OPENCODE_DATA_VOLUME=opencode2-data-%s", key), "argv")
	// No host engine: no socket and no client variables.
	s.noSubstring(argv, "/run/opencode-container-engine.sock", "argv")
	s.noSubstring(argv, "CONTAINER_HOST", "argv")
	s.noSubstring(argv, "DOCKER_HOST", "argv")
	s.noLine(argv, "keep-groups", "argv")
	s.hasLine(argv, fmt.Sprintf("%s:%s", workspace, workspace), "argv")
	s.hasLine(argv, fmt.Sprintf("%s/subdir", workspace), "argv")
	if tail := argv[len(argv)-2:]; !sameStrings(tail, []string{"opencode2:test", "/bin/true"}) {
		t.Fatalf("nested argv must end with the image and command: %v", tail)
	}

	// Mounts may not shadow the inner engine's store.
	s.setConfig(cfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/var/lib/opencode-containers/x"},
	}})
	s.fails(workspace, "nested mode accepted a mount shadowing the engine store", nil, opts{env: nestedEnv},
		"shadows the nested engine's storage volume")
	s.setConfig(cfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/var/lib"},
	}})
	s.fails(workspace, "nested mode accepted a mount containing the engine store", nil, opts{env: nestedEnv},
		"shadows the nested engine's storage volume")
	// The baked-path guards still hold.
	s.setConfig(cfg, map[string]any{"mounts": []any{
		map[string]any{"source": ".", "target": "/opt/opencode/elsewhere"},
	}})
	s.fails(workspace, "nested mode accepted a mount shadowing /opt/opencode", nil, opts{env: nestedEnv},
		"shadows a baked config/plugin path")
	s.setConfig(cfg, map[string]any{"mounts": []any{}})

	// Refusals: an image without the engine, and a host whose subordinate
	// ranges cannot hold the inner engine's id maps. Nested is the default,
	// so an unset or true setting is refused exactly like the explicit
	// spelling, and every message says how to proceed.
	nested := s.readJSON(cfg).(map[string]any)
	unset := map[string]any{}
	for key, value := range nested {
		if key != "containers" {
			unset[key] = value
		}
	}
	trueDoc := map[string]any{}
	for key, value := range nested {
		trueDoc[key] = value
	}
	trueDoc["containers"] = true
	forms := []struct {
		label    string
		document map[string]any
	}{
		{"unset", unset},
		{"true", trueDoc},
		{`"nested"`, nested},
	}
	refusals := []struct {
		what    string
		needles []string
		env     map[string]string
	}{
		{"an image with no nested label",
			[]string{"io.opencode.nested-podman", "nested", "containers"},
			map[string]string{"PODMAN_IMAGE_NESTED_PODMAN": ""}},
		{"an image whose nested label is 0",
			[]string{"io.opencode.nested-podman", "nested", "containers"},
			map[string]string{"PODMAN_IMAGE_NESTED_PODMAN": "0"}},
		{"an image that predates project-env delivery",
			[]string{"predates project-env delivery", "rebuild", "containers"},
			map[string]string{"PODMAN_IMAGE_AGENT_ENV": ""}},
		{"a 65535-id subuid range",
			[]string{"65536", "uid", "containers"},
			map[string]string{"FAKE_SUBUID_COUNT": "65535"}},
		{"a 1000-id subgid range",
			[]string{"65536", "gid", "containers"},
			map[string]string{"FAKE_SUBGID_COUNT": "1000"}},
		{"a user with no subuid range",
			[]string{"uid", "found 0", "containers"},
			map[string]string{"FAKE_SUBUID_COUNT": "missing"}},
	}
	for _, refusal := range refusals {
		for _, form := range forms {
			s.writeJSON(cfg, form.document)
			_ = os.Remove(s.argvLog)
			env := map[string]string{}
			for key, value := range nestedEnv {
				env[key] = value
			}
			for key, value := range refusal.env {
				env[key] = value
			}
			s.fails(workspace, fmt.Sprintf("nested mode accepted %s with containers %s", refusal.what, form.label),
				nil, opts{env: env}, refusal.needles...)
			if exists(s.argvLog) {
				t.Fatalf("containers %s: podman run ran with %s", form.label, refusal.what)
			}
		}
	}

	// build never needs the engine checks: it runs no container, so an
	// unsupported host or image must not refuse a build either.
	for _, form := range forms {
		s.writeJSON(cfg, form.document)
		s.ok(workspace, []string{"build"}, opts{env: map[string]string{
			"XDG_RUNTIME_DIR":            runtime,
			"PODMAN_IMAGE_NESTED_PODMAN": "",
			"FAKE_SUBUID_COUNT":          "1",
		}})
	}
}
