package secrets

import (
	"os"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
)

// secrets add and remove that change the opt-in edit the file a symlinked
// config points to; the symlink stays.
func TestChangeKeepsSymlinkedConfig(t *testing.T) {
	podman, ws, _, _ := setup(t)
	if err := os.Mkdir(ws+"/shared", 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, ws+"/shared/sandbox.json", `{"schema_version": 1}`)
	if err := os.Symlink("shared/sandbox.json", ws+"/.opencode-sandbox.json"); err != nil {
		t.Fatal(err)
	}
	isLink := func(label string) {
		t.Helper()
		if info, err := os.Lstat(ws + "/.opencode-sandbox.json"); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s replaced the config symlink", label)
		}
	}

	write(t, ws+"/key", "sk-1\n")
	in := "key"
	if err := Run(podman, addCmd("groq-api-key", &in)); err != nil {
		t.Fatal(err)
	}
	isLink("secrets add")
	if got := read(t, ws+"/shared/sandbox.json"); !strings.Contains(got, `"groq-api-key"`) {
		t.Errorf("the target lacks the opt-in: %q", got)
	}

	remove := &cli.Command{Subcommand: cli.Secrets, Action: cli.SecretsRemove, SecretName: "groq-api-key"}
	if err := Run(podman, remove); err != nil {
		t.Fatal(err)
	}
	isLink("secrets remove")
	if got := read(t, ws+"/shared/sandbox.json"); strings.Contains(got, "groq-api-key") {
		t.Errorf("the target still lists the secret: %q", got)
	}
}
