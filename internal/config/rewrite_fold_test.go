package config

import (
	"reflect"
	"strings"
	"testing"
)

// launcherSees decodes the rewritten config the way the launcher does and
// returns its provider_secrets.
func launcherSees(t *testing.T, entries []Entry) []string {
	t.Helper()
	body, err := Encode(entries)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(body, "/w/"+FileName)
	if err != nil {
		t.Fatalf("Parse(%s): %v", body, err)
	}
	return cfg.ProviderSecrets
}

// The decoder matches keys case-insensitively, so every case variant of
// provider_secrets is one repeated key, the last of which the launcher reads.
// The rewrite edits that one and writes a single canonical key.
func TestProviderSecretsCaseVariants(t *testing.T) {
	cases := []struct {
		text, add, remove string
		want              []string
	}{
		{`{"provider_secrets": ["a"], "Provider_Secrets": ["b"]}`, "c", "", []string{"b", "c"}},
		{`{"PROVIDER_SECRETS": ["a"]}`, "b", "", []string{"a", "b"}},
		{`{"Provider_Secrets": ["a"], "x": 1, "provider_secrets": null}`, "b", "", []string{"b"}},
		{"{\"provider_ſecrets\": [\"a\"]}", "b", "", []string{"a", "b"}},
		{`{"provider_secrets": ["a"], "PROVIDER_SECRETS": ["b", "c"]}`, "", "b", []string{"c"}},
		{`{"provider_secrets": ["a"], "Provider_Secrets": ["b"]}`, "", "b", nil},
	}
	for _, tc := range cases {
		entries := topLevel(t, tc.text)
		// The premise: the decoder reads the last case variant.
		before := launcherSees(t, entries)
		var changed bool
		var err error
		if tc.add != "" {
			entries, changed, err = ProviderSecretAdd(entries, tc.add)
		} else {
			entries, changed, err = ProviderSecretRemove(entries, tc.remove)
		}
		if err != nil || !changed {
			t.Errorf("%s: changed = %v, %v (launcher read %q)", tc.text, changed, err, before)
			continue
		}
		if got := launcherSees(t, entries); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: the launcher sees %q after the edit, want %q", tc.text, got, tc.want)
		}
		count := 0
		for _, entry := range entries {
			if strings.EqualFold(entry.Key, "provider_secrets") || entry.Key == "provider_ſecrets" {
				count++
				if entry.Key != "provider_secrets" {
					t.Errorf("%s: the edited key is written as %q, want provider_secrets", tc.text, entry.Key)
				}
			}
		}
		if count > 1 {
			t.Errorf("%s: %d provider_secrets keys after the edit, want one", tc.text, count)
		}
	}
}

// A case variant that holds a name already counts: adding it changes nothing.
func TestProviderSecretsCaseVariantNoChange(t *testing.T) {
	if _, changed, err := ProviderSecretAdd(topLevel(t, `{"Provider_Secrets": ["a"]}`), "a"); changed || err != nil {
		t.Errorf("add of a listed name changed the config: %v %v", changed, err)
	}
}
