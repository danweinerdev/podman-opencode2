package secrets

import (
	"io"
	"sync"
	"testing"
	"time"

	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Two secrets commands running at once in one workspace each read, modify and
// write the config. Without a lock the later write drops the earlier opt-in;
// the lock serialises them so both opt-ins land.
func TestConcurrentAddsKeepEveryOptIn(t *testing.T) {
	podman, ws, _, _ := setup(t)
	ui.Stdout = io.Discard // both goroutines print status lines
	write(t, ws+"/key", "sk-1\n")
	write(t, ws+"/.opencode-sandbox.json", "{\"provider_secrets\": [\"openai-api-key\"]}\n")
	in := "key"

	// Hold each command between reading and writing the config, long enough
	// for the other to read the same content if nothing stops it.
	afterLoad = func() { time.Sleep(200 * time.Millisecond) }
	t.Cleanup(func() { afterLoad = nil })

	names := []string{"groq-api-key", "deepseek-api-key"}
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Run(podman, addCmd(name, &in))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("secrets add %s: %v", names[i], err)
		}
	}

	cfg, _, err := config.Load(ws + "/.opencode-sandbox.json")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, name := range cfg.ProviderSecrets {
		listed[name] = true
	}
	for _, name := range append([]string{"openai-api-key"}, names...) {
		if !listed[name] {
			t.Errorf("%s lost from provider_secrets: %v", name, cfg.ProviderSecrets)
		}
	}
}
