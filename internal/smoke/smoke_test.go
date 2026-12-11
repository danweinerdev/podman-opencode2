//go:build smoke

// Live smoke test for the sandbox image and the launcher's nested mode.
// Unlike the contract tests, it drives the real launcher against a real
// Podman and the image built from this repository, so it runs only where
// podman is on PATH and localhost/opencode2:latest exists (make build);
// otherwise it prints a skip line and passes.
//
// Each case runs in a scratch git workspace under the test's temporary
// directory. The workspace, the images it builds, and the volumes its runs
// create are removed afterwards; volumes created by anything else are left
// alone.

package smoke

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	imageName  = "localhost/opencode2:latest"
	smallImage = "docker.io/library/alpine:latest"
	configName = ".opencode-sandbox.json"

	netRaw   uint64 = 1 << 13
	sysAdmin uint64 = 1 << 21
)

var (
	setuidHelpers = []string{"/usr/bin/newgidmap", "/usr/bin/newuidmap"}

	capLineRE    = regexp.MustCompile(`(?m)^Cap(Eff|Prm|Inh|Amb|Bnd|Inh):\s+([0-9a-fA-F]+)$`)
	capBndLineRE = regexp.MustCompile(`(?m)^CapBnd:\s+([0-9a-fA-F]+)$`)

	// Set by TestMain: launcher is the built (or OPENCODE_CONTAINER-supplied)
	// binary the sandboxes drive, podmanPath the engine on PATH, and
	// skipReason the preflight verdict that turns the test into a skip.
	launcher   string
	podmanPath string
	skipReason string
)

func TestMain(m *testing.M) {
	os.Exit(testMain(m))
}

// testMain runs the preflight before its cases: it needs podman on PATH and
// the repository image, and otherwise prints a skip line and lets the test
// report itself skipped. A skip never prints PASS.
func testMain(m *testing.M) int {
	var err error
	podmanPath, err = exec.LookPath("podman")
	switch {
	case err != nil:
		skipReason = "podman is not installed"
	default:
		probe, runErr := runCommand("", podmanPath, "image", "exists", imageName)
		switch {
		case runErr != nil:
			skipReason = "unable to run podman: " + runErr.Error()
		case probe.code != 0:
			skipReason = imageName + " is not built (run `make build`)"
		}
	}
	if skipReason != "" {
		fmt.Printf("nested-smoke: skipped: %s\n", skipReason)
		return m.Run()
	}

	launcher = os.Getenv("OPENCODE_CONTAINER")
	if launcher == "" {
		directory, err := os.MkdirTemp("", "nested-smoke-launcher.")
		if err != nil {
			fmt.Fprintf(os.Stderr, "nested-smoke: unable to create the launcher's temporary directory: %v\n", err)
			return 1
		}
		defer func() { _ = os.RemoveAll(directory) }()
		launcher = filepath.Join(directory, "opencode-container")
		build, buildErr := runCommand("", "go", "build", "-o", launcher,
			"github.com/danweinerdev/podman-opencode2/cmd/opencode-container")
		switch {
		case buildErr != nil:
			fmt.Fprintf(os.Stderr, "nested-smoke: unable to build the launcher: %v\n", buildErr)
			return 1
		case build.code != 0:
			fmt.Fprintf(os.Stderr, "nested-smoke: unable to build the launcher:\n%s%s\n",
				build.stdout, build.stderr)
			return 1
		}
	}

	code := m.Run()
	if code == 0 && skipReason == "" {
		fmt.Println("nested-smoke: PASS: nested identity, capabilities, cgroup limits, " +
			"image policy, environment delivery, and the shell path")
	}
	return code
}

// result is one finished child process, in the shape of
// subprocess.CompletedProcess.
type result struct {
	stdout string
	stderr string
	code   int
}

// runCommand runs argv with dir as its working directory ("" inherits) and
// returns its streams and exit code. A process that never started is an
// error; a non-zero exit is not.
func runCommand(dir string, argv ...string) (result, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := result{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		return out, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		out.code = exit.ExitCode()
		return out, nil
	}
	return out, err
}

// run is runCommand for helpers that fail the test.
func run(t *testing.T, dir string, argv ...string) result {
	t.Helper()
	out, err := runCommand(dir, argv...)
	if err != nil {
		t.Fatalf("unable to run %s: %v", argv[0], err)
	}
	return out
}

func TestNestedSmoke(t *testing.T) {
	if skipReason != "" {
		t.Skip(skipReason)
	}

	uid := imageUID(t, podmanPath)
	tmp := t.TempDir()
	sandboxes := []*sandbox{}
	images := []string{}
	t.Cleanup(func() {
		for _, box := range sandboxes {
			box.cleanup()
		}
		for _, reference := range images {
			_, _ = runCommand("", podmanPath, "rmi", "-f", reference)
		}
	})

	var nested *sandbox
	scenarios := []struct {
		name string
		run  func(*testing.T)
	}{
		{
			name: "nested identity, capabilities, cgroup and setuid policy",
			run: func(t *testing.T) {
				nested = newSandbox(t, filepath.Join(tmp, "nested"), map[string]any{
					"schema_version": 1,
					"image":          imageName,
					"containers":     "nested",
				}, podmanPath)
				sandboxes = append(sandboxes, nested)
				probe := nested.run(t, "id -u\n"+
					"grep -E '^Cap(Eff|Prm|Inh|Amb):' /proc/self/status\n"+
					"cat /proc/self/cgroup\n"+
					"/usr/bin/find / -xdev -type f -perm /6000 2>/dev/null | /usr/bin/sort\n", 0)
				lines := splitLines(probe.stdout)
				if len(lines) == 0 || lines[0] != strconv.Itoa(uid) {
					t.Fatalf("nested run is not the image uid %d:\n%s", uid, probe.stdout)
				}
				caps := capabilities(t, probe.stdout, "nested without capabilities")
				for _, name := range []string{"Eff", "Prm", "Inh", "Amb"} {
					if caps[name] != 0 {
						t.Fatalf("nested mode kept Cap%s with no capabilities configured: %#x",
							name, caps[name])
					}
				}
				if !hasLine(lines, "0::/agent/self") {
					t.Fatalf("the agent is not in its delegated cgroup:\n%s", probe.stdout)
				}
				var setuidFiles []string
				for _, line := range lines {
					if strings.HasPrefix(line, "/") {
						setuidFiles = append(setuidFiles, line)
					}
				}
				if !slices.Equal(setuidFiles, setuidHelpers) {
					t.Fatalf("unexpected setuid/setgid files inside the sandbox: %v", setuidFiles)
				}
			},
		},
		{
			name: "a configured capability survives the drop exactly",
			run: func(t *testing.T) {
				nested.setConfig(t, map[string]any{"capabilities": []string{"NET_RAW"}})
				probe := nested.run(t, "grep -E '^Cap(Eff|Prm|Inh|Amb):' /proc/self/status\n", 0)
				caps := capabilities(t, probe.stdout, "nested with NET_RAW")
				for _, name := range []string{"Eff", "Prm", "Inh", "Amb"} {
					if caps[name] != netRaw {
						t.Fatalf("Cap%s is not exactly NET_RAW with \"capabilities\": "+
							"[\"NET_RAW\"]: %#x", name, caps[name])
					}
				}
			},
		},
		{
			name: "the agent cannot raise its own subtree's limits",
			run: func(t *testing.T) {
				nested.setConfig(t, map[string]any{"capabilities": []string{}})
				probe := nested.run(t, "if printf 1024 > /sys/fs/cgroup/agent/memory.max 2>/dev/null; then\n"+
					"  echo WROTE\n"+
					"else\n"+
					"  echo DENIED\n"+
					"fi\n"+
					"cat /sys/fs/cgroup/agent/memory.max\n", 0)
				lines := splitLines(probe.stdout)
				if len(lines) == 0 || lines[0] != "DENIED" {
					t.Fatalf("the agent wrote /sys/fs/cgroup/agent/memory.max; its own cgroup "+
						"limits must stay out of reach:\n%s", probe.stdout)
				}
				if len(lines) > 0 && lines[len(lines)-1] == "1024" {
					t.Fatalf("the agent's memory.max changed despite the write being denied:\n%s",
						probe.stdout)
				}
			},
		},
		{
			name: "the inner engine enforces an inner memory limit",
			run: func(t *testing.T) {
				nested.setConfig(t, map[string]any{"capabilities": []string{}})
				inner := nested.run(t, "podman image exists "+smallImage+" || podman pull -q "+
					smallImage+"\n"+
					"podman run --rm --memory 64m "+smallImage+" cat /sys/fs/cgroup/memory.max\n", 0)
				lines := splitLines(strings.TrimSpace(inner.stdout))
				if len(lines) == 0 || lines[len(lines)-1] != "67108864" {
					t.Fatalf("an inner container's memory.max is not 67108864:\n%s", inner.stdout)
				}
			},
		},
		{
			name: "a project environment value reaches the agent",
			run: func(t *testing.T) {
				value := "value with = and\nnewlines"
				nested.setConfig(t, map[string]any{
					"env": map[string]any{"set": map[string]any{"SMOKE_VALUE": value}},
				})
				probe := nested.run(t, `printf %s "$SMOKE_VALUE"`, 0)
				if probe.stdout != value {
					t.Fatalf("the agent did not receive its environment value: %q", probe.stdout)
				}
			},
		},
		{
			name: "a derived image cannot opt out of the prelude",
			run: func(t *testing.T) {
				directory := filepath.Join(tmp, "derived-no-entrypoint")
				makeDirectory(t, directory)
				writeContainerfile(t, directory, "FROM "+imageName+"\nENTRYPOINT []\n")
				tag := "localhost/opencode2-smoke-noentry:latest"
				buildImage(t, podmanPath, tag, "Containerfile", directory)
				images = append(images, tag)
				box := newSandbox(t, filepath.Join(tmp, "no-entrypoint"), map[string]any{
					"schema_version": 1,
					"image":          tag,
					"containers":     "nested",
				}, podmanPath)
				sandboxes = append(sandboxes, box)
				probe := box.run(t, "id -u", 0)
				if strings.TrimSpace(probe.stdout) != strconv.Itoa(uid) {
					t.Fatalf("a derived image with ENTRYPOINT [] ran as %s, not the image uid %d",
						strings.TrimSpace(probe.stdout), uid)
				}
			},
		},
		{
			name: "a derived image that adds a setuid file is refused",
			run: func(t *testing.T) {
				directory := filepath.Join(tmp, "derived-setuid")
				makeDirectory(t, directory)
				writeContainerfile(t, directory, "FROM "+imageName+"\n"+
					"USER root\n"+
					"RUN cp /bin/true /usr/local/bin/suid-helper && chmod 4755 /usr/local/bin/suid-helper\n"+
					"USER "+strconv.Itoa(uid)+"\n")
				tag := "localhost/opencode2-smoke-setuid:latest"
				buildImage(t, podmanPath, tag, "Containerfile", directory)
				images = append(images, tag)
				box := newSandbox(t, filepath.Join(tmp, "setuid"), map[string]any{
					"schema_version": 1,
					"image":          tag,
					"containers":     "nested",
				}, podmanPath)
				sandboxes = append(sandboxes, box)
				probe := box.runRefused(t, "true")
				for _, needle := range []string{"unexpected setuid/setgid files",
					"/usr/local/bin/suid-helper"} {
					if !strings.Contains(probe.stderr, needle) {
						t.Fatalf("the setuid refusal does not name %q:\n%s", needle, probe.stderr)
					}
				}
			},
		},
		{
			// /var/tmp is outside the paths an earlier sweep covered. The whole
			// filesystem is checked, and the refusal names the file.
			name: "a file capability anywhere on the image is refused",
			run: func(t *testing.T) {
				tag := buildDerived(t, podmanPath, tmp, "derived-file-cap", "FROM "+imageName+"\n"+
					"USER root\n"+
					"RUN cp /bin/true /var/tmp/cap-helper && chmod 0755 /var/tmp/cap-helper "+
					"&& setcap cap_net_raw+ep /var/tmp/cap-helper\n"+
					"USER "+strconv.Itoa(uid)+"\n", "file-cap")
				images = append(images, tag)
				box := newSandbox(t, filepath.Join(tmp, "file-cap"), map[string]any{
					"schema_version": 1,
					"image":          tag,
					"containers":     "nested",
				}, podmanPath)
				sandboxes = append(sandboxes, box)
				probe := box.runRefused(t, "true")
				for _, needle := range []string{"file capabilities", "/var/tmp/cap-helper"} {
					if !strings.Contains(probe.stderr, needle) {
						t.Fatalf("the file-capability refusal does not name %q:\n%s", needle, probe.stderr)
					}
				}
			},
		},
		{
			// The launcher always passes OPENCODE_AGENT_CAPABILITIES, empty
			// when nothing is configured, so an image that sets it gains
			// nothing.
			name: "an image ENV cannot supply the capability list",
			run: func(t *testing.T) {
				tag := buildDerived(t, podmanPath, tmp, "derived-caps-env",
					"FROM "+imageName+"\nENV OPENCODE_AGENT_CAPABILITIES=sys_admin\n", "caps-env")
				images = append(images, tag)
				box := newSandbox(t, filepath.Join(tmp, "caps-env"), map[string]any{
					"schema_version": 1,
					"image":          tag,
					"containers":     "nested",
				}, podmanPath)
				sandboxes = append(sandboxes, box)
				probe := box.run(t, "grep -E '^Cap(Eff|Prm|Inh|Amb):' /proc/self/status\n", 0)
				caps := capabilities(t, probe.stdout, "an image ENV capability list")
				for _, name := range []string{"Eff", "Prm", "Inh", "Amb"} {
					if caps[name] != 0 {
						t.Fatalf("an image ENV supplied capabilities: Cap%s is %#x with "+
							"nothing configured", name, caps[name])
					}
				}
			},
		},
		{
			// `shell` runs `bash -l`. A login shell reads .bash_profile even
			// without a terminal, so a probe image can prove the launcher's
			// shell path drops to the image user in the delegated cgroup.
			name: "the shell subcommand takes the same nested path",
			run: func(t *testing.T) {
				instructions := "FROM " + imageName + "\n" +
					"USER root\n" +
					"RUN home=$(getent passwd " + strconv.Itoa(uid) + " | cut -d: -f6); " +
					"printf '%s\\n' 'echo SHELL_OK' 'id -u' 'cat /proc/self/cgroup' " +
					"> \"$home/.bash_profile\"\n" +
					"USER " + strconv.Itoa(uid) + "\n"
				tag := buildDerived(t, podmanPath, tmp, "derived-shell", instructions, "shell")
				images = append(images, tag)
				box := newSandbox(t, filepath.Join(tmp, "shell"), map[string]any{
					"schema_version": 1,
					"image":          tag,
					"containers":     "nested",
				}, podmanPath)
				sandboxes = append(sandboxes, box)
				probe := box.runShell(t)
				lines := splitLines(probe.stdout)
				for _, needle := range []string{"SHELL_OK", strconv.Itoa(uid), "0::/agent/self"} {
					if !hasLine(lines, needle) {
						t.Fatalf("launcher shell did not report %q:\n%s%s", needle,
							probe.stdout, probe.stderr)
					}
				}
			},
		},
		{
			name: "engine-free mode: the image user, no SYS_ADMIN in the bounding set",
			run: func(t *testing.T) {
				box := newSandbox(t, filepath.Join(tmp, "off"), map[string]any{
					"schema_version": 1,
					"image":          imageName,
					"containers":     false,
				}, podmanPath)
				sandboxes = append(sandboxes, box)
				probe := box.run(t, "id -u\ngrep -E '^CapBnd:' /proc/self/status\n", 0)
				lines := splitLines(probe.stdout)
				if len(lines) == 0 || lines[0] != strconv.Itoa(uid) {
					t.Fatalf("the engine-free mode is not the image uid %d:\n%s", uid, probe.stdout)
				}
				match := capBndLineRE.FindStringSubmatch(probe.stdout)
				if match == nil {
					t.Fatalf("engine-free mode reported no CapBnd:\n%s", probe.stdout)
				}
				bounding, err := strconv.ParseUint(match[1], 16, 64)
				if err != nil {
					t.Fatalf("engine-free mode reported an unreadable CapBnd %q: %v", match[1], err)
				}
				if bounding&sysAdmin != 0 {
					t.Fatalf("engine-free mode has SYS_ADMIN in its bounding set: %#x", bounding)
				}
			},
		},
	}
	for _, scenario := range scenarios {
		if !t.Run(scenario.name, scenario.run) {
			return
		}
	}
}

// sandbox is a scratch git workspace with a sandbox config and its own
// volumes.
type sandbox struct {
	root       string
	podman     string
	projectKey string
}

// newSandbox creates the workspace, writes its sandbox config, commits it,
// and derives the project key the launcher would: the first 16 hex characters
// of the sha256 of the canonical workspace path.
func newSandbox(t *testing.T, root string, config map[string]any, podman string) *sandbox {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("unable to create the scratch workspace %s: %v", root, err)
	}
	writeConfig(t, filepath.Join(root, configName), config)
	for _, argv := range [][]string{
		{"git", "init", "-q"},
		{"git", "add", configName},
		{"git", "-c", "user.name=smoke", "-c", "user.email=smoke@example.invalid",
			"commit", "-qm", "smoke"},
	} {
		if out := run(t, root, argv...); out.code != 0 {
			t.Fatalf("scratch workspace %s failed:\n%s", argv[0], out.stderr)
		}
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("unable to resolve the scratch workspace %s: %v", root, err)
	}
	sum := sha256.Sum256([]byte(real))
	return &sandbox{
		root:       root,
		podman:     podman,
		projectKey: hex.EncodeToString(sum[:])[:16],
	}
}

// setConfig merges changes into the workspace config, like a dict union, and
// rewrites the file.
func (s *sandbox) setConfig(t *testing.T, changes map[string]any) {
	t.Helper()
	path := filepath.Join(s.root, configName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("unable to read %s: %v", path, err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("unable to decode %s: %v", path, err)
	}
	for key, value := range changes {
		config[key] = value
	}
	writeConfig(t, path, config)
}

func (s *sandbox) run(t *testing.T, script string, expect int) result {
	t.Helper()
	probe := run(t, s.root, launcher, "run", "--", "sh", "-c", script)
	if probe.code != expect {
		t.Fatalf("launcher run exited %d, expected %d (%s):\n%s%s",
			probe.code, expect, s.root, probe.stdout, probe.stderr)
	}
	return probe
}

func (s *sandbox) runRefused(t *testing.T, script string) result {
	t.Helper()
	probe := run(t, s.root, launcher, "run", "--", "sh", "-c", script)
	if probe.code == 0 {
		t.Fatalf("the launcher accepted a run it must refuse (%s)", s.root)
	}
	return probe
}

func (s *sandbox) runShell(t *testing.T) result {
	t.Helper()
	probe := run(t, s.root, launcher, "shell")
	if probe.code != 0 {
		t.Fatalf("launcher shell exited %d (%s):\n%s%s",
			probe.code, s.root, probe.stdout, probe.stderr)
	}
	return probe
}

func (s *sandbox) cleanup() {
	for _, volume := range []string{
		"opencode2-data-" + s.projectKey,
		"opencode2-containers-" + s.projectKey,
	} {
		_, _ = runCommand("", s.podman, "volume", "rm", "-f", volume)
	}
	_ = os.RemoveAll(s.root)
}

// imageUID reads the user the image runs as, without the launcher's user
// mapping, and checks that the image's uid and gid labels name that user: the
// launcher maps the host user onto them, so every identity check below holds
// whatever the host uid is.
func imageUID(t *testing.T, podman string) int {
	t.Helper()
	probe := run(t, "", podman, "run", "--rm", "--entrypoint", "/usr/bin/id", imageName, "-u")
	if probe.code != 0 {
		t.Fatalf("unable to read the image's user:\n%s", probe.stderr)
	}
	uid, err := strconv.Atoi(strings.TrimSpace(probe.stdout))
	if err != nil {
		t.Fatalf("unable to read the image's user %q: %v", strings.TrimSpace(probe.stdout), err)
	}
	gidProbe := run(t, "", podman, "run", "--rm", "--entrypoint", "/usr/bin/id", imageName, "-g")
	if gidProbe.code != 0 {
		t.Fatalf("unable to read the image's group:\n%s", gidProbe.stderr)
	}
	for _, label := range []struct{ name, want string }{
		{"io.opencode.image-uid", strconv.Itoa(uid)},
		{"io.opencode.image-gid", strings.TrimSpace(gidProbe.stdout)},
	} {
		inspect := run(t, "", podman, "image", "inspect", "--format",
			`{{index .Labels "`+label.name+`"}}`, imageName)
		if got := strings.TrimSpace(inspect.stdout); inspect.code != 0 || got != label.want {
			t.Fatalf("image label %s = %q, want %s (the image user):\n%s", label.name, got, label.want, inspect.stderr)
		}
	}
	return uid
}

// capabilities parses the CapEff/CapPrm/CapInh/CapAmb lines out of output and
// fails when one is missing.
func capabilities(t *testing.T, output, label string) map[string]uint64 {
	t.Helper()
	found := map[string]uint64{}
	for _, match := range capLineRE.FindAllStringSubmatch(output, -1) {
		bits, err := strconv.ParseUint(match[2], 16, 64)
		if err != nil {
			t.Fatalf("%s: unable to parse Cap%s %q: %v", label, match[1], match[2], err)
		}
		found[match[1]] = bits
	}
	for _, required := range []string{"Eff", "Prm", "Inh", "Amb"} {
		if _, ok := found[required]; !ok {
			t.Fatalf("%s: no Cap%s in:\n%s", label, required, output)
		}
	}
	return found
}

func buildImage(t *testing.T, podman, tag, containerfile, context string) {
	t.Helper()
	probe := run(t, "", podman, "build", "-q", "-t", tag,
		"-f", filepath.Join(context, containerfile), context)
	if probe.code != 0 {
		t.Fatalf("unable to build %s:\n%s%s", tag, probe.stdout, probe.stderr)
	}
}

// buildDerived builds a throwaway image from instructions and returns its
// reference.
func buildDerived(t *testing.T, podman, tmp, name, instructions, tag string) string {
	t.Helper()
	directory := filepath.Join(tmp, name)
	makeDirectory(t, directory)
	writeContainerfile(t, directory, instructions)
	reference := "localhost/opencode2-smoke-" + tag + ":latest"
	buildImage(t, podman, reference, "Containerfile", directory)
	return reference
}

func makeDirectory(t *testing.T, directory string) {
	t.Helper()
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatalf("unable to create %s: %v", directory, err)
	}
}

func writeContainerfile(t *testing.T, directory, instructions string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, "Containerfile"), []byte(instructions), 0o644); err != nil {
		t.Fatalf("unable to write %s's Containerfile: %v", directory, err)
	}
}

func writeConfig(t *testing.T, path string, config map[string]any) {
	t.Helper()
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		t.Fatalf("unable to encode %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatalf("unable to write %s: %v", path, err)
	}
}

// splitLines splits command output into lines, without the empty element
// the final newline would add.
func splitLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func hasLine(lines []string, want string) bool {
	return slices.Contains(lines, want)
}
