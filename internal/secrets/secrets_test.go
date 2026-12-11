package secrets

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// setup puts a mock podman on PATH, changes into a fresh workspace and
// captures status output. The mock answers `secret exists` from SECRETS
// and logs create (with the stdin value) and rm.
func setup(t *testing.T) (*host.Podman, string, string, *bytes.Buffer) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := `#!/bin/sh
case "$2" in
  exists) case ",$SECRETS," in *",$3,"*) exit 0;; esac; exit 1;;
  create) [ "$4" = - ] || exit 9; printf 'create %s ' "$3" >> "` + log + `"; cat >> "` + log + `"; echo >> "` + log + `"
          [ -n "$CREATE_ERR" ] && { echo "$CREATE_ERR" >&2; exit 1; }; exit 0;;
  rm) echo "rm $3" >> "` + log + `"; exit 0;;
esac
exit 99
`
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(ws)
	var out bytes.Buffer
	old := ui.Stdout
	ui.Stdout = &out
	t.Cleanup(func() { ui.Stdout = old })
	return &host.Podman{Path: filepath.Join(bin, "podman")}, ws, log, &out
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, _ := os.ReadFile(path)
	return string(data)
}

func addCmd(name string, input *string) *cli.Command {
	return &cli.Command{Subcommand: cli.Secrets, Action: cli.SecretsAdd, SecretName: name, Input: input}
}

func TestAddAndRemove(t *testing.T) {
	podman, ws, log, out := setup(t)
	write(t, ws+"/key", "sk-1\r\n")
	in := "key"
	if err := Run(podman, addCmd("openapi-api-key", &in)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, log); got != "create openai-api-key sk-1\n" {
		t.Errorf("podman log = %q", got)
	}
	cfgPath := ws + "/.opencode-sandbox.json"
	if got := read(t, cfgPath); got != "{\n  \"schema_version\": 1,\n  \"provider_secrets\": [\n    \"openai-api-key\"\n  ]\n}\n" {
		t.Errorf("config = %q", got)
	}
	if got := out.String(); got != "opencode-container: created Podman secret openai-api-key\n"+
		"opencode-container: added openai-api-key to provider_secrets in "+cfgPath+"\n" {
		t.Errorf("status = %q", got)
	}

	out.Reset()
	if err := Run(podman, addCmd("openai-api-key", &in)); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "opencode-container: openai-api-key was already listed in provider_secrets\n") {
		t.Errorf("status = %q", out.String())
	}

	t.Setenv("SECRETS", "openai-api-key")
	if err := Run(podman, addCmd("openai-api-key", &in)); errText(err) !=
		"Podman secret openai-api-key already exists; run 'opencode-container secrets remove openai-api-key' first to replace it" {
		t.Errorf("existing: %v", err)
	}

	out.Reset()
	remove := &cli.Command{Subcommand: cli.Secrets, Action: cli.SecretsRemove, SecretName: "openai-api-key"}
	if err := Run(podman, remove); err != nil {
		t.Fatal(err)
	}
	if got := read(t, cfgPath); got != "{\n  \"schema_version\": 1\n}\n" {
		t.Errorf("config after remove = %q", got)
	}
	if got := out.String(); got != "opencode-container: removed openai-api-key from provider_secrets in "+cfgPath+"\n"+
		"opencode-container: removed Podman secret openai-api-key\n" {
		t.Errorf("status = %q", got)
	}

	out.Reset()
	t.Setenv("SECRETS", "")
	if err := Run(podman, remove); err != nil {
		t.Fatal(err)
	}
	if out.String() != "opencode-container: nothing to remove for openai-api-key (no Podman secret, no provider_secrets entry)\n" {
		t.Errorf("no-op status = %q", out.String())
	}

	t.Setenv("CREATE_ERR", "  boom  ")
	if err := Run(podman, addCmd("groq-api-key", &in)); errText(err) != "podman secret create failed: boom" {
		t.Errorf("create failure: %v", err)
	}
	if !strings.Contains(read(t, cfgPath), "groq-api-key") {
		t.Error("the opt-in is written before the create")
	}

	if err := Run(podman, addCmd("nope", &in)); !strings.HasPrefix(errText(err), "unknown provider secret name: nope (valid names: openai-api-key, ") {
		t.Errorf("unknown name: %v", err)
	}
}

func TestReadValue(t *testing.T) {
	_, ws, _, _ := setup(t)
	cases := map[string]string{"a\n": "a", "a\r\n": "a", "a\n\n": "a\n", "a\r\n\n": "a\r\n", " a ": " a ", "a\r": "a\r"}
	for content, want := range cases {
		write(t, ws+"/v", content)
		in := ws + "/v"
		got, err := readValue("n", &in)
		if err != nil || string(got) != want {
			t.Errorf("%q: %q %v", content, got, err)
		}
	}
	for content, want := range map[string]string{
		"":     "the secret value for n must not be empty",
		"\n":   "the secret value for n must not be empty",
		"\xff": "the secret value must be valid UTF-8",
	} {
		write(t, ws+"/v", content)
		in := "v"
		if _, err := readValue("n", &in); errText(err) != want {
			t.Errorf("%q: %v", content, err)
		}
	}
	for _, in := range []string{"missing", "", "."} {
		in := in
		want := "--in path is not a regular file: " + ws + "/" + in
		if _, err := readValue("n", &in); errText(err) != want {
			t.Errorf("--in %q: %v", in, err)
		}
	}
}

func TestReadValueWithoutTerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = devnull.Close() }()
	old := os.Stdin
	os.Stdin = devnull
	defer func() { os.Stdin = old }()
	if _, err := readValue("n", nil); errText(err) != "no terminal is available for the interactive secret prompt; pass the value with --in FILE or pipe it with --in -" {
		t.Errorf("prompt without a terminal: %v", err)
	}
	dash := "-"
	if _, err := readValue("n", &dash); errText(err) != "the secret value for n must not be empty" {
		t.Errorf("empty stdin: %v", err)
	}
}
