package secrets

import (
	"os"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
)

// A secrets command that changes nothing in the config does not rewrite it,
// so a symlinked config stays a symlink with its content untouched.
func TestNoChangeKeepsSymlinkedConfig(t *testing.T) {
	podman, ws, _, _ := setup(t)
	content := "{\"provider_secrets\": [\"groq-api-key\"]}"
	write(t, ws+"/real.json", content)
	if err := os.Symlink("real.json", ws+"/.opencode-sandbox.json"); err != nil {
		t.Fatal(err)
	}
	check := func(label string) {
		t.Helper()
		info, err := os.Lstat(ws + "/.opencode-sandbox.json")
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: the config symlink was replaced: %v %v", label, info.Mode(), err)
		}
		if got := read(t, ws+"/real.json"); got != content {
			t.Errorf("%s: config rewritten: %q", label, got)
		}
	}

	remove := &cli.Command{Subcommand: cli.Secrets, Action: cli.SecretsRemove, SecretName: "openai-api-key"}
	if err := Run(podman, remove); err != nil {
		t.Fatal(err)
	}
	check("remove of an unlisted name")

	write(t, ws+"/key", "sk-1\n")
	in := "key"
	if err := Run(podman, addCmd("groq-api-key", &in)); err != nil {
		t.Fatal(err)
	}
	check("add of a listed name")
}
