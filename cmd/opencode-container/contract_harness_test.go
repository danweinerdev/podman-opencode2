package main

// Black-box contract tests for the launcher. TestMain builds the launcher once
// and installs this test binary under the mock tool names, so every host
// command the launcher runs is the mock in this file.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	mockBin      string // podman, id, git, getsubids, gh and opencode-container
	launcherPath string // the built launcher
	testExec     string // this test binary, the mock implementations
	packageDir   string
	rootDir      string
)

// mockNames are the basenames that turn this test binary into a mock tool.
var mockNames = map[string]bool{
	"podman": true, "id": true, "git": true, "getsubids": true,
	"opencode2": true, "opencode": true, "gh": true,
}

func TestMain(m *testing.M) {
	if name := filepath.Base(os.Args[0]); mockNames[name] {
		os.Exit(runMock(name))
	}

	dir, err := os.MkdirTemp("", "opencode-container-contract-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "contract tests:", err)
		os.Exit(1)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		fmt.Fprintln(os.Stderr, "contract tests:", err)
		os.Exit(1)
	}
	mockBin = filepath.Join(dir, "bin")
	launcherPath = filepath.Join(dir, "opencode-container")
	if err := os.Mkdir(mockBin, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "contract tests:", err)
		os.Exit(1)
	}
	packageDir, err = os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "contract tests:", err)
		os.Exit(1)
	}
	if rootDir, err = findRoot(packageDir); err != nil {
		fmt.Fprintln(os.Stderr, "contract tests:", err)
		os.Exit(1)
	}
	build := exec.Command("go", "build", "-o", launcherPath, ".")
	build.Dir = packageDir
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "contract tests: building the launcher:", err)
		os.Exit(1)
	}
	// The mocks are this package's test binary, built once more without the
	// race detector: a race-instrumented binary sleeps a second at exit so
	// late race reports can print, and the launcher runs several mocks per
	// launch, which under go test -race made the suite take tens of minutes.
	testExec = filepath.Join(dir, "mocks")
	mocks := exec.Command("go", "test", "-c", "-o", testExec, ".")
	mocks.Dir = packageDir
	mocks.Stdout, mocks.Stderr = os.Stderr, os.Stderr
	if err := mocks.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "contract tests: building the mocks:", err)
		os.Exit(1)
	}
	for _, name := range []string{"podman", "id", "git", "getsubids", "gh"} {
		if err := os.Symlink(testExec, filepath.Join(mockBin, name)); err != nil {
			fmt.Fprintln(os.Stderr, "contract tests:", err)
			os.Exit(1)
		}
	}
	if err := os.Symlink(launcherPath, filepath.Join(mockBin, "opencode-container")); err != nil {
		fmt.Fprintln(os.Stderr, "contract tests:", err)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func findRoot(start string) (string, error) {
	for dir := start; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			return "", errors.New("go.mod not found above " + start)
		}
	}
}

// --- mocks -----------------------------------------------------------------

func appendLine(path, line string) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if _, err := file.WriteString(line + "\n"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = file.Close()
}

func writeLines(path string, lines []string) {
	var out strings.Builder
	for _, line := range lines {
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func exitCodeOf(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

func runMock(name string) int {
	args := os.Args[1:]
	switch name {
	case "podman":
		return mockPodman(args)
	case "getsubids":
		return mockGetSubids(args)
	case "id":
		if uid := os.Getenv("FAKE_UID"); uid != "" && len(args) >= 1 && args[0] == "-u" {
			fmt.Println(uid)
			return 0
		}
		return delegate("/usr/bin/id", args)
	case "git":
		if sig := os.Getenv("GIT_SIGNAL_PARENT"); sig != "" &&
			contains(args, "rev-parse") && contains(args, "--git-common-dir") {
			return signalParentAndWait(sig)
		}
		if common := os.Getenv("FAKE_GIT_COMMON_DIR"); common != "" &&
			contains(args, "rev-parse") && contains(args, "--git-common-dir") {
			fmt.Println(common)
			return 0
		}
		return delegate("/usr/bin/git", args)
	case "gh":
		cwd, _ := os.Getwd()
		encoded, _ := json.Marshal(append([]string{cwd}, args...))
		appendLine(os.Getenv("GH_LOG"), string(encoded))
		_, _ = os.Stdout.WriteString(os.Getenv("FAKE_GH_STDOUT"))
		_, _ = os.Stderr.WriteString(os.Getenv("FAKE_GH_STDERR"))
		return atoiOr(envDefault("FAKE_GH_RC", "0"), 0)
	case "opencode2", "opencode":
		appendLine(os.Getenv("HOST_CLI_LOG"), strings.Join(args, " "))
		if len(args) == 2 && args[0] == "auth" && args[1] == "export" {
			if ready := os.Getenv("HOST_EXPORT_HOLD"); ready != "" {
				return holdUntilSignalled(ready)
			}
			_, _ = os.Stdout.WriteString(envDefault("HOST_EXPORT_STDOUT", "[]"))
			_, _ = os.Stderr.WriteString(os.Getenv("HOST_EXPORT_STDERR"))
			return atoiOr(envDefault("HOST_EXPORT_RC", "0"), 0)
		}
		return 2
	}
	fmt.Fprintf(os.Stderr, "unknown mock %s\n", name)
	return 1
}

func delegate(path string, args []string) int {
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return exitCodeOf(err)
	}
	return 0
}

func contains(items []string, wanted string) bool {
	for _, item := range items {
		if item == wanted {
			return true
		}
	}
	return false
}

func atoiOr(text string, fallback int) int {
	if n, err := strconv.Atoi(text); err == nil {
		return n
	}
	return fallback
}

func hasSuffixArgs(args []string, suffix []string) bool {
	if len(args) < len(suffix) {
		return false
	}
	return reflect.DeepEqual(args[len(args)-len(suffix):], suffix)
}

func mockPodman(args []string) int {
	lead := args
	if len(args) >= 2 {
		lead = args[:2]
	}
	switch {
	case reflect.DeepEqual(lead, []string{"image", "exists"}):
		if envDefault("PODMAN_IMAGE_EXISTS", "1") == "1" {
			return 0
		}
		return 1
	case reflect.DeepEqual(lead, []string{"image", "inspect"}):
		var value string
		switch {
		case containsAny(args, "io.opencode.nested-podman"):
			value = envDefault("PODMAN_IMAGE_NESTED_PODMAN", "1")
		case containsAny(args, "io.opencode.agent-env"):
			value = envDefault("PODMAN_IMAGE_AGENT_ENV", "1")
		case containsAny(args, "io.opencode.image-uid"):
			value = os.Getenv("PODMAN_IMAGE_UID")
		case containsAny(args, "io.opencode.image-gid"):
			value = os.Getenv("PODMAN_IMAGE_GID")
		default:
			value = os.Getenv("PODMAN_IMAGE_LOCAL_PROVIDERS_SHA256")
		}
		if value == "" {
			return 1
		}
		fmt.Println(value)
		return 0
	case reflect.DeepEqual(lead, []string{"secret", "exists"}):
		name := ""
		if len(args) > 2 {
			name = args[2]
		}
		available := os.Getenv("AVAILABLE_SECRETS")
		if strings.Contains(","+available+",", ","+name+",") {
			return 0
		}
		return 1
	case reflect.DeepEqual(lead, []string{"secret", "create"}):
		if len(args) < 4 || args[3] != "-" {
			fmt.Fprintf(os.Stderr, "unexpected podman invocation: %s\n", strings.Join(args, " "))
			return 1
		}
		appendLine(os.Getenv("SECRET_LOG"), "create "+args[2])
		payload, _ := readAll(os.Stdin)
		if err := os.WriteFile(os.Getenv("SECRET_VALUE_LOG"), payload, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case reflect.DeepEqual(lead, []string{"secret", "rm"}):
		appendLine(os.Getenv("SECRET_LOG"), "rm "+args[2])
		return 0
	}
	if len(args) > 0 && args[0] == "run" {
		return mockPodmanRun(args)
	}
	if len(args) > 0 && args[0] == "info" {
		appendLine(os.Getenv("PODMAN_INFO_LOG"), strings.Join(args, " "))
		_, _ = os.Stdout.WriteString(envDefault("PODMAN_INFO_STDOUT", "false\n"))
		_, _ = os.Stderr.WriteString(os.Getenv("PODMAN_INFO_STDERR"))
		return atoiOr(envDefault("PODMAN_INFO_RC", "0"), 0)
	}
	if len(args) > 0 && args[0] == "build" || len(args) > 1 && args[0] == "--remote=false" && args[1] == "build" {
		writeLines(os.Getenv("BUILD_ARGV_LOG"), args)
		if index := argvIndex(args, "--secret"); index >= 0 && index+1 < len(args) {
			// What podman would mount: the value of the variable env= names.
			_, name, _ := strings.Cut(args[index+1], "env=")
			if err := os.WriteFile(os.Getenv("BUILD_SECRET_LOG"), []byte(os.Getenv(name)), 0o600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		if ready := os.Getenv("PODMAN_BUILD_HOLD"); ready != "" {
			return holdUntilSignalled(ready)
		}
		return 0
	}
	fmt.Fprintf(os.Stderr, "unexpected podman invocation: %s\n", strings.Join(args, " "))
	return 1
}

func containsAny(items []string, wanted string) bool {
	for _, item := range items {
		if strings.Contains(item, wanted) {
			return true
		}
	}
	return false
}

// envDefault is the variable's value when it is set, else fallback. A
// variable set to the empty string yields "", so a test can make a mock print
// nothing.
func envDefault(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func mockPodmanRun(args []string) int {
	if log := os.Getenv("RUN_LOG"); log != "" {
		encoded, _ := json.Marshal(args)
		appendLine(log, string(encoded))
	}
	if hasSuffixArgs(args, []string{"opencode2", "--standalone", "auth", "list", "--format", "json"}) {
		if ready := os.Getenv("PODMAN_LIST_HOLD"); ready != "" {
			return holdUntilSignalled(ready)
		}
		_, _ = os.Stdout.WriteString(envDefault("AUTH_LIST_STDOUT", "[]"))
		_, _ = os.Stderr.WriteString(os.Getenv("AUTH_LIST_STDERR"))
		return atoiOr(envDefault("AUTH_LIST_RC", "0"), 0)
	}
	if hasSuffixArgs(args, []string{"opencode2", "--standalone", "auth", "import"}) {
		if ready := os.Getenv("PODMAN_IMPORT_HOLD"); ready != "" {
			return holdUntilSignalled(ready)
		}
		payload, _ := readAll(os.Stdin)
		if log := os.Getenv("AUTH_IMPORT_STDIN_LOG"); log != "" {
			if err := os.WriteFile(log, payload, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		_, _ = os.Stdout.WriteString(os.Getenv("AUTH_IMPORT_STDOUT"))
		_, _ = os.Stderr.WriteString(envDefault("AUTH_IMPORT_STDERR", "Imported 0 credentials\n"))
		return atoiOr(envDefault("AUTH_IMPORT_RC", "0"), 0)
	}
	writeLines(os.Getenv("ARGV_LOG"), args)
	var env strings.Builder
	env.WriteString("OPENAI_API_KEY=" + os.Getenv("OPENAI_API_KEY") + "\n")
	if _, ok := os.LookupEnv("EMPTY_FORWARD"); ok {
		env.WriteString("EMPTY_FORWARD_SET=x\n")
	} else {
		env.WriteString("EMPTY_FORWARD_SET=\n")
	}
	env.WriteString("EMPTY_FORWARD=" + os.Getenv("EMPTY_FORWARD") + "\n")
	if err := os.WriteFile(os.Getenv("ENV_LOG"), []byte(env.String()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	const agentEnvSuffix = ":/run/opencode/agent-env:ro"
	for index := 0; index+1 < len(args); index++ {
		if args[index] != "-v" {
			continue
		}
		mount := args[index+1]
		if !strings.HasSuffix(mount, agentEnvSuffix) {
			continue
		}
		source := mount[:len(mount)-len(agentEnvSuffix)]
		payload, err := os.ReadFile(source)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := os.WriteFile(os.Getenv("AGENT_ENV_LOG"), payload, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		var meta strings.Builder
		info, err := os.Stat(source)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		meta.WriteString(source + "\n")
		fmt.Fprintf(&meta, "0o%o\n", info.Mode().Perm())
		if err := os.WriteFile(os.Getenv("AGENT_ENV_META_LOG"), []byte(meta.String()), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if ready := os.Getenv("PODMAN_RUN_HOLD"); ready != "" {
		return holdUntilSignalled(ready)
	}
	return 0
}

// mockSignals are the signals the launcher forwards, by the names the mock
// variables use.
var mockSignals = map[string]syscall.Signal{
	"INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP,
}

// signalParentAndWait sends the named signal to the launcher, this mock's
// parent, and waits (up to five seconds) for the launcher to go away, so the
// signal lands while the launcher is waiting for this command.
func signalParentAndWait(name string) int {
	parent := os.Getppid()
	if err := syscall.Kill(parent, mockSignals[name]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if os.Getppid() != parent {
			return 0
		}
		time.Sleep(10 * time.Millisecond)
	}
	return 0
}

// holdUntilSignalled stands in for a long-running child (podman run or
// build, a seeding container, the host CLI's export): it writes its pid to
// the ready file, optionally signals the launcher at once
// (PODMAN_RUN_SIGNAL_PARENT), then waits for SIGINT, SIGTERM or SIGHUP. It
// logs the signal's name to PODMAN_RUN_SIGNAL_LOG and dies by that signal,
// as podman does. With PODMAN_RUN_IGNORE_INT set it ignores SIGINT, like a
// workload that traps it. Without a signal it gives up after 20 seconds and
// exits 99.
func holdUntilSignalled(ready string) int {
	signals := make(chan os.Signal, 1)
	if os.Getenv("PODMAN_RUN_IGNORE_INT") != "" {
		signal.Ignore(syscall.SIGINT)
		signal.Notify(signals, syscall.SIGTERM, syscall.SIGHUP)
	} else {
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	}
	if err := os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if name := os.Getenv("PODMAN_RUN_SIGNAL_PARENT"); name != "" {
		_ = syscall.Kill(os.Getppid(), mockSignals[name])
	}
	select {
	case sig := <-signals:
		for name, known := range mockSignals {
			if known == sig {
				appendLine(os.Getenv("PODMAN_RUN_SIGNAL_LOG"), name)
			}
		}
		signal.Reset()
		_ = syscall.Kill(os.Getpid(), sig.(syscall.Signal))
		time.Sleep(time.Second)
		return 98
	case <-time.After(20 * time.Second):
		return 99
	}
}

func readAll(file *os.File) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(file)
	return buf.Bytes(), err
}

func mockGetSubids(args []string) int {
	groups := len(args) >= 1 && args[0] == "-g"
	name := "FAKE_SUBUID_COUNT"
	if groups {
		name = "FAKE_SUBGID_COUNT"
	}
	count := envDefault(name, "65536")
	if count == "missing" {
		return 1
	}
	user := ""
	if len(args) > 0 {
		user = args[len(args)-1]
	}
	fmt.Printf("0: %s 524288 %s\n", user, count)
	return 0
}

// --- suite -----------------------------------------------------------------

type suite struct {
	t *testing.T

	tmp       string
	bin       string
	hostbin   string
	workspace string
	testHome  string

	argvLog            string
	runLog             string
	envLog             string
	agentEnvLog        string
	agentEnvMetaLog    string
	buildArgvLog       string
	buildSecretLog     string
	ghLog              string
	infoLog            string
	secretLog          string
	secretValueLog     string
	authImportStdinLog string
	hostCliLog         string
}

func newSuite(t *testing.T) *suite {
	t.Helper()
	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	s := &suite{
		t:                  t,
		tmp:                resolved,
		bin:                mockBin,
		hostbin:            filepath.Join(resolved, "hostbin"),
		workspace:          filepath.Join(resolved, "workspace"),
		testHome:           filepath.Join(resolved, "test-home"),
		argvLog:            filepath.Join(resolved, "argv.log"),
		runLog:             filepath.Join(resolved, "run.log"),
		envLog:             filepath.Join(resolved, "env.log"),
		agentEnvLog:        filepath.Join(resolved, "agent-env.bin"),
		agentEnvMetaLog:    filepath.Join(resolved, "agent-env.meta"),
		buildArgvLog:       filepath.Join(resolved, "build-argv.log"),
		buildSecretLog:     filepath.Join(resolved, "build-secret"),
		ghLog:              filepath.Join(resolved, "gh.log"),
		infoLog:            filepath.Join(resolved, "podman-info.log"),
		secretLog:          filepath.Join(resolved, "secret.log"),
		secretValueLog:     filepath.Join(resolved, "secret-value"),
		authImportStdinLog: filepath.Join(resolved, "auth-import.stdin"),
		hostCliLog:         filepath.Join(resolved, "host-cli.log"),
	}
	for _, dir := range []string{s.hostbin, s.workspace, s.testHome} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	s.writeJSON(filepath.Join(s.workspace, ".opencode-sandbox.json"), map[string]any{
		"schema_version": 1,
		"image":          "opencode2:test",
		"workspace":      ".",
		"containers":     false,
		"mounts":         []any{},
		"env": map[string]any{
			"pass": []any{"OPENAI_API_KEY", "EMPTY_FORWARD"},
			"set":  map[string]any{"TZ": "UTC"},
		},
		"network":      "none",
		"capabilities": []any{},
		"runtime_args": []any{},
		"command":      []any{"/bin/true"},
	})
	return s
}

func (s *suite) dir(name string) string { return filepath.Join(s.tmp, name) }

func (s *suite) mkdir(name string) string {
	s.t.Helper()
	path := s.dir(name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		s.t.Fatalf("mkdir %s: %v", path, err)
	}
	return path
}

func (s *suite) writeJSON(path string, value any) {
	s.t.Helper()
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		s.t.Fatalf("encode %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
		s.t.Fatalf("write %s: %v", path, err)
	}
}

func (s *suite) readJSON(path string) any {
	s.t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatalf("read %s: %v", path, err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		s.t.Fatalf("decode %s: %v", path, err)
	}
	return value
}

func (s *suite) configEqual(path string, expected any) {
	s.t.Helper()
	actual := s.readJSON(path)
	encoded, err := json.Marshal(expected)
	if err != nil {
		s.t.Fatalf("encode expected: %v", err)
	}
	var want any
	if err := json.Unmarshal(encoded, &want); err != nil {
		s.t.Fatalf("decode expected: %v", err)
	}
	if !reflect.DeepEqual(actual, want) {
		s.t.Fatalf("%s =\n%s\nwant\n%s", path, renderJSON(actual), renderJSON(want))
	}
}

func renderJSON(value any) string {
	encoded, _ := json.MarshalIndent(value, "", "  ")
	return string(encoded)
}

func (s *suite) setConfig(path string, changes map[string]any) {
	s.t.Helper()
	value, ok := s.readJSON(path).(map[string]any)
	if !ok {
		s.t.Fatalf("%s is not a JSON object", path)
	}
	for key, change := range changes {
		value[key] = change
	}
	s.writeJSON(path, value)
}

func (s *suite) deriveConfig(src, dest string, changes map[string]any) {
	s.t.Helper()
	value, ok := s.readJSON(src).(map[string]any)
	if !ok {
		s.t.Fatalf("%s is not a JSON object", src)
	}
	for key, change := range changes {
		value[key] = change
	}
	s.writeJSON(dest, value)
}

// baseEnv is the harness's base_env over a hermetic environment: the
// test process's environment without the host XDG directories, provider keys,
// or any variable the mocks use, then HOME, a mock-first PATH and the logs.
func (s *suite) baseEnv(extra map[string]string) []string {
	leaked := []string{
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
		"PODMAN_IMAGE_EXISTS", "PODMAN_IMAGE_NESTED_PODMAN", "PODMAN_IMAGE_AGENT_ENV",
		"PODMAN_IMAGE_LOCAL_PROVIDERS_SHA256", "PODMAN_IMAGE_UID", "PODMAN_IMAGE_GID", "AVAILABLE_SECRETS",
		"AUTH_LIST_STDOUT", "AUTH_LIST_STDERR", "AUTH_LIST_RC",
		"AUTH_IMPORT_STDOUT", "AUTH_IMPORT_STDERR", "AUTH_IMPORT_RC",
		"HOST_EXPORT_STDOUT", "HOST_EXPORT_STDERR", "HOST_EXPORT_RC",
		"FAKE_UID", "FAKE_SUBUID_COUNT", "FAKE_SUBGID_COUNT", "FAKE_GIT_COMMON_DIR",
		"GIT_SIGNAL_PARENT", "PODMAN_RUN_HOLD", "PODMAN_RUN_SIGNAL_PARENT", "PODMAN_RUN_SIGNAL_LOG",
		"PODMAN_RUN_IGNORE_INT", "PODMAN_BUILD_HOLD", "PODMAN_LIST_HOLD", "PODMAN_IMPORT_HOLD", "HOST_EXPORT_HOLD",
		"ARGV_LOG", "RUN_LOG", "ENV_LOG", "AGENT_ENV_LOG", "AGENT_ENV_META_LOG",
		"BUILD_ARGV_LOG", "SECRET_LOG", "SECRET_VALUE_LOG", "AUTH_IMPORT_STDIN_LOG", "HOST_CLI_LOG",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "DEEPSEEK_API_KEY", "GROQ_API_KEY",
		"GOOGLE_API_KEY", "GEMINI_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "MISTRAL_API_KEY",
		"XAI_API_KEY", "OPENROUTER_API_KEY", "PERPLEXITY_API_KEY", "COHERE_API_KEY",
		"TOGETHER_API_KEY", "AZURE_OPENAI_API_KEY", "EMPTY_FORWARD", "SSH_AUTH_SOCK",
		"PODMAN_INFO_LOG", "PODMAN_INFO_STDOUT", "PODMAN_INFO_STDERR", "PODMAN_INFO_RC",
		"CONTAINER_HOST", "CONTAINER_CONNECTION",
		"BUILD_SECRET_LOG", "GH_LOG", "FAKE_GH_STDOUT", "FAKE_GH_STDERR", "FAKE_GH_RC", "OPENCODE_CONTAINER_GH",
		"OPENCODE_CONTAINER_BUILD_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN",
	}
	env := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
	}
	for _, key := range leaked {
		delete(env, key)
	}
	env["HOME"] = s.testHome
	env["PATH"] = s.bin + ":/usr/bin:/bin"
	env["ARGV_LOG"] = s.argvLog
	env["RUN_LOG"] = s.runLog
	env["ENV_LOG"] = s.envLog
	env["AGENT_ENV_LOG"] = s.agentEnvLog
	env["AGENT_ENV_META_LOG"] = s.agentEnvMetaLog
	env["BUILD_ARGV_LOG"] = s.buildArgvLog
	env["BUILD_SECRET_LOG"] = s.buildSecretLog
	env["GH_LOG"] = s.ghLog
	env["PODMAN_INFO_LOG"] = s.infoLog
	env["SECRET_LOG"] = s.secretLog
	env["SECRET_VALUE_LOG"] = s.secretValueLog
	env["AUTH_IMPORT_STDIN_LOG"] = s.authImportStdinLog
	env["HOST_CLI_LOG"] = s.hostCliLog
	for key, value := range extra {
		env[key] = value
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}

type opts struct {
	viaPath bool
	env     map[string]string
	input   []byte
}

type runResult struct {
	code   int
	stdout []byte
	stderr []byte
}

func (s *suite) run(cwd string, args []string, o opts) runResult {
	s.t.Helper()
	path := launcherPath
	if o.viaPath {
		path = filepath.Join(mockBin, "opencode-container")
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = cwd
	cmd.Env = s.baseEnv(o.env)
	if o.input != nil {
		cmd.Stdin = bytes.NewReader(o.input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := runResult{stdout: stdout.Bytes(), stderr: stderr.Bytes()}
	if err != nil {
		result.code = exitCodeOf(err)
	}
	return result
}

func (s *suite) ok(cwd string, args []string, o opts) runResult {
	s.t.Helper()
	result := s.run(cwd, args, o)
	if result.code != 0 {
		s.t.Fatalf("launcher unexpectedly failed: %s %s (exit %d)\nstdout:\n%s\nstderr:\n%s",
			cwd, strings.Join(args, " "), result.code, result.stdout, result.stderr)
	}
	return result
}

func (s *suite) fails(cwd, reject string, args []string, o opts, stderrContains ...string) runResult {
	s.t.Helper()
	result := s.run(cwd, args, o)
	if result.code == 0 {
		s.t.Fatalf("%s", reject)
	}
	if !strings.Contains(string(result.stderr), "opencode-container: ") {
		s.t.Fatalf("refusal lacks the opencode-container: prefix; got:\n%s", result.stderr)
	}
	for _, needle := range stderrContains {
		if !strings.Contains(string(result.stderr), needle) {
			s.t.Fatalf("expected %q in launcher stderr; got:\n%s", needle, result.stderr)
		}
	}
	return result
}

// failsUsage asserts a command-line usage error: exit 2, the consistent
// error format, and the hint to run --help.
func (s *suite) failsUsage(cwd, reject string, args []string, o opts, stderrContains ...string) runResult {
	s.t.Helper()
	result := s.run(cwd, args, o)
	if result.code != 2 {
		s.t.Fatalf("%s: exit = %d, want 2\nstderr:\n%s", reject, result.code, result.stderr)
	}
	for _, needle := range append([]string{
		"opencode-container: ",
		"opencode-container: run 'opencode-container --help' for usage",
	}, stderrContains...) {
		if !strings.Contains(string(result.stderr), needle) {
			s.t.Fatalf("expected %q in usage stderr; got:\n%s", needle, result.stderr)
		}
	}
	return result
}

func (s *suite) lines(path string) []string {
	s.t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatalf("missing log file: %s", filepath.Base(path))
	}
	text := strings.TrimSuffix(string(raw), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func (s *suite) maybeLines(path string) []string {
	s.t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := strings.TrimSuffix(string(raw), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func (s *suite) argv() []string         { return s.lines(s.argvLog) }
func (s *suite) buildArgv() []string    { return s.lines(s.buildArgvLog) }
func (s *suite) envLines() []string     { return s.lines(s.envLog) }
func (s *suite) secretLines() []string  { return s.maybeLines(s.secretLog) }
func (s *suite) hostCliLines() []string { return s.maybeLines(s.hostCliLog) }
func (s *suite) runs() [][]string {
	s.t.Helper()
	lines := s.maybeLines(s.runLog)
	out := make([][]string, 0, len(lines))
	for _, line := range lines {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			s.t.Fatalf("decode %s: %v", line, err)
		}
		out = append(out, args)
	}
	return out
}

func (s *suite) secretValue() []byte {
	s.t.Helper()
	value, err := os.ReadFile(s.secretValueLog)
	if err != nil {
		s.t.Fatalf("missing secret value log: %v", err)
	}
	return value
}

func (s *suite) agentEnv() []byte {
	s.t.Helper()
	value, err := os.ReadFile(s.agentEnvLog)
	if err != nil {
		s.t.Fatalf("no agent environment file was mounted")
	}
	return value
}

func (s *suite) agentEnvSource() string {
	s.t.Helper()
	return s.lines(s.agentEnvMetaLog)[0]
}

func (s *suite) agentEnvMode() string {
	s.t.Helper()
	return s.lines(s.agentEnvMetaLog)[1]
}

func (s *suite) authImportStdin() []byte {
	s.t.Helper()
	value, err := os.ReadFile(s.authImportStdinLog)
	if err != nil {
		s.t.Fatalf("no credential import container received stdin")
	}
	return value
}

func (s *suite) forgetAgentEnv() {
	_ = os.Remove(s.agentEnvLog)
	_ = os.Remove(s.agentEnvMetaLog)
}

func (s *suite) forgetRuns() {
	_ = os.Remove(s.runLog)
	_ = os.Remove(s.hostCliLog)
	_ = os.Remove(s.authImportStdinLog)
}

func (s *suite) installHostCLI(name string) {
	s.t.Helper()
	if err := os.Symlink(testExec, filepath.Join(s.hostbin, name)); err != nil {
		s.t.Fatalf("install host CLI %s: %v", name, err)
	}
}

func (s *suite) controlledPath() string {
	return s.hostbin + ":" + s.bin + ":/usr/bin:/bin"
}

func (s *suite) hasLine(lines []string, needle, label string) {
	s.t.Helper()
	for _, line := range lines {
		if line == needle {
			return
		}
	}
	s.t.Fatalf("expected exact log line %q in %s; got:\n%s", needle, label, strings.Join(lines, "\n"))
}

func (s *suite) noLine(lines []string, needle, label string) {
	s.t.Helper()
	for _, line := range lines {
		if line == needle {
			s.t.Fatalf("log %s must not contain exact line %q", label, needle)
		}
	}
}

func (s *suite) hasSubstring(lines []string, needle, label string) {
	s.t.Helper()
	for _, line := range lines {
		if strings.Contains(line, needle) {
			return
		}
	}
	s.t.Fatalf("expected a log line in %s containing %q; got:\n%s", label, needle, strings.Join(lines, "\n"))
}

func (s *suite) noSubstring(lines []string, needle, label string) {
	s.t.Helper()
	for _, line := range lines {
		if strings.Contains(line, needle) {
			s.t.Fatalf("log %s must not contain %q (line %q)", label, needle, line)
		}
	}
}

func (s *suite) count(lines []string, needle string) int {
	total := 0
	for _, line := range lines {
		if line == needle {
			total++
		}
	}
	return total
}

func sameStrings(a, b []string) bool { return reflect.DeepEqual(a, b) }

func sortedStrings(items []string) []string {
	out := append([]string{}, items...)
	sort.Strings(out)
	return out
}

func hasPair(lines []string, flag, value string) bool {
	for index := 0; index+1 < len(lines); index++ {
		if lines[index] == flag && lines[index+1] == value {
			return true
		}
	}
	return false
}

func (s *suite) hasPairRequired(lines []string, flag, value, label string) {
	s.t.Helper()
	if !hasPair(lines, flag, value) {
		s.t.Fatalf("argv %s lacks %s %s:\n%s", label, flag, value, strings.Join(lines, "\n"))
	}
}

// argvIndex returns the index of the first exact line, or -1.
func argvIndex(lines []string, wanted string) int {
	for index, line := range lines {
		if line == wanted {
			return index
		}
	}
	return -1
}

func sha256Short(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])[:16]
}

func sha256Hex(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

func marshalJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(encoded)
}

func compactExample(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(rootDir, "examples", "local-providers.json.example"))
	if err != nil {
		t.Fatalf("read example catalog: %v", err)
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		t.Fatalf("compact example catalog: %v", err)
	}
	return out.String()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func pathUnder(child, parent string) bool {
	return child == parent || strings.HasPrefix(child, parent+"/")
}

func realpath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}

func copyFile(t *testing.T, src, dest string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", dest, err)
	}
}

func makeUnixSocket(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for socket %s: %v", path, err)
	}
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("bind socket %s: %v", path, err)
	}
	// The launcher only needs a socket file to exist at the path; keep it
	// after the listener closes, which Go would otherwise unlink.
	if unix, ok := listener.(*net.UnixListener); ok {
		unix.SetUnlinkOnClose(false)
	}
	_ = listener.Close()
}

func gitRun(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// expectedDirMode is the mode os.Mkdir(0o755) yields under the current umask,
// measured with a reference directory so tests never change the process umask.
func expectedDirMode(t *testing.T, parent string) os.FileMode {
	t.Helper()
	reference := filepath.Join(parent, "reference-mode-"+strings.ReplaceAll(t.Name(), "/", "-"))
	if err := os.Mkdir(reference, 0o755); err != nil {
		t.Fatalf("create reference dir: %v", err)
	}
	info, err := os.Stat(reference)
	if err != nil {
		t.Fatalf("stat reference dir: %v", err)
	}
	return info.Mode().Perm()
}
