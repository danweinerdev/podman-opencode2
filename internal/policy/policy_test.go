package policy

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

func TestPathsOverlap(t *testing.T) {
	cases := []struct {
		path  string
		roots []string
		want  bool
	}{
		{"/", []string{"/usr"}, true},
		{"/home/x", []string{"/"}, true},
		{"/usr", []string{"/usr"}, true},
		{"/usr/lib", []string{"/usr"}, true},
		{"/us", []string{"/usr"}, false},
		{"/usr2", []string{"/usr"}, false},
		{"/usr", []string{"/usr2"}, false},
		{"/opt", []string{"/opt/opencode"}, true},
		{"/home/a", []string{"/home/b", "/home/a/c"}, true},
		{"/x", nil, false},
		{"/var/run/x", MountTargetReservedRoots, true},
	}
	for _, c := range cases {
		if got := PathsOverlap(c.path, c.roots...); got != c.want {
			t.Errorf("PathsOverlap(%q, %q) = %v, want %v", c.path, c.roots, got, c.want)
		}
	}
}

func TestEnvNames(t *testing.T) {
	for name, want := range map[string]bool{
		"A": true, "_a1": true, "a_B9": true, "": false, "1A": false, "A-B": false,
		"A\n": false, "É": false, "A B": false,
	} {
		if ValidEnvName(name) != want {
			t.Errorf("ValidEnvName(%q) != %v", name, want)
		}
	}
	for name, want := range map[string]bool{
		"opencode2-data-0123": true, "a.b_c-d": true, "9": true, "": false, "-a": false,
		"_a": false, "a/b": false, "a\n": false,
	} {
		if ValidVolumeName(name) != want {
			t.Errorf("ValidVolumeName(%q) != %v", name, want)
		}
	}
	for name, want := range map[string]bool{
		"HOME": true, "PATH": true, "GIT_CONFIG_GLOBAL": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true,
		"XDG_RUNTIME_DIR": false, "XDG_CACHE_HOME": false, "XDG_X": false,
		"OPENCODE_DATA_MOUNT": true, "XDG": false, "home": false, "TZ": false,
	} {
		if IsReservedEnvName(name) != want {
			t.Errorf("IsReservedEnvName(%q) != %v", name, want)
		}
	}
	if err := CheckBashReadonlyEnv("UID"); err == nil ||
		err.Error() != "environment variable UID is readonly in the image's bash and cannot be set for the agent" {
		t.Errorf("CheckBashReadonlyEnv(UID) = %v", err)
	}
	if err := CheckBashReadonlyEnv("GROUPS"); err != nil {
		t.Errorf("GROUPS is assignable: %v", err)
	}
	if !sort.StringsAreSorted(BashReadonlyEnvVars()) || len(BashReadonlyEnvVars()) != len(bashReadonlyEnvVars) {
		t.Error("BashReadonlyEnvVars out of step with the table")
	}
}

func TestProviderDigest(t *testing.T) {
	if !IsProviderDigest(strings.Repeat("0a", 32)) {
		t.Error("valid digest refused")
	}
	for _, s := range []string{"absent", strings.Repeat("A", 64), strings.Repeat("0", 63), strings.Repeat("0", 64) + "\n"} {
		if IsProviderDigest(s) {
			t.Errorf("IsProviderDigest(%q) accepted", s)
		}
	}
}

func TestCapabilities(t *testing.T) {
	if !sort.StringsAreSorted(AllowedCapabilities) {
		t.Error("AllowedCapabilities must be sorted (the unknown-capability message lists it)")
	}
	for _, c := range AllowedCapabilities {
		if _, refused := CapabilityRefusals[c]; refused {
			t.Errorf("%s is both allowed and refused", c)
		}
	}
	cases := map[string]string{"net_raw": "NET_RAW", "cap_sys_nice": "SYS_NICE", "CAP_IPC_LOCK": "IPC_LOCK",
		"NET_Broadcast": "NET_BROADCAST"}
	for in, want := range cases {
		got, err := CheckCapability(in)
		if err != nil || got != want {
			t.Errorf("CheckCapability(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	_, err := CheckCapability("cap_sys_admin")
	if err == nil || err.Error() != "capabilities: SYS_ADMIN is not allowed: it can administer namespaces, mounts and host kernel state" {
		t.Errorf("SYS_ADMIN: %v", err)
	}
	_, err = CheckCapability("bogus")
	want := "capabilities: unknown capability BOGUS (allowed: IPC_LOCK, NET_ADMIN, NET_BIND_SERVICE, NET_BROADCAST, NET_RAW, SYS_NICE, SYS_RESOURCE)"
	if err == nil || err.Error() != want {
		t.Errorf("bogus: %v", err)
	}
	if got := NormalizeCapability("cap_net_raw"); got != "NET_RAW" {
		t.Errorf("upper(cap_net_raw) = %q", got)
	}
	// Only one CAP_ prefix is dropped.
	if got := NormalizeCapability("CAP_CAP_NET_RAW"); got != "CAP_NET_RAW" {
		t.Errorf("upper(CAP_CAP_NET_RAW) = %q", got)
	}
}

func TestRuntimeArgPrefixes(t *testing.T) {
	for arg, want := range map[string]bool{
		"--add-host=a:1.2.3.4": true, "--pids-limit=100": true, "--ulimit=nofile=1": true,
		"--add-host": false, "--privileged": false, " --ulimit=x": false,
	} {
		if HasAllowedRuntimeArgPrefix(arg) != want {
			t.Errorf("HasAllowedRuntimeArgPrefix(%q) != %v", arg, want)
		}
	}
}

func TestSecrets(t *testing.T) {
	if got, err := CanonicalSecretName("openapi-api-key"); err != nil || got != "openai-api-key" {
		t.Errorf("alias = %q, %v", got, err)
	}
	if got, err := CanonicalSecretName("groq-api-key"); err != nil || got != "groq-api-key" {
		t.Errorf("groq = %q, %v", got, err)
	}
	_, err := CanonicalSecretName("nope")
	want := "unknown provider secret name: nope (valid names: openai-api-key, anthropic-api-key, deepseek-api-key, " +
		"groq-api-key, google-api-key, gemini-api-key, google-generative-ai-api-key, mistral-api-key, xai-api-key, " +
		"openrouter-api-key, perplexity-api-key, cohere-api-key, together-api-key, azure-openai-api-key)"
	if err == nil || err.Error() != want {
		t.Errorf("unknown: %v", err)
	}
	if env, ok := SecretEnvTarget("openapi-api-key"); !ok || env != "OPENAI_API_KEY" {
		t.Errorf("alias target = %q", env)
	}
	if _, ok := SecretEnvTarget(""); ok {
		t.Error("empty name has a target")
	}
	if len(ProviderSecretSpecs) != len(ProviderEnvVars) {
		t.Fatal("every forwarded provider variable has a secret")
	}
	for i, spec := range ProviderSecretSpecs {
		if spec.EnvVar != ProviderEnvVars[i] {
			t.Errorf("spec %d targets %s, want %s", i, spec.EnvVar, ProviderEnvVars[i])
		}
	}
}

func TestCredentialKey(t *testing.T) {
	cases := map[string]bool{
		"API-KEY": true, "apikey": true, "api__key": false,
		"api_\u212aey": true, "ſecret": true,
		"TOKEN": true, "passwords": false,
		"client-Secret": true, "accesstoken": true, "baseURL": false,
		"\n": false, "": false, "api_key\n": false,
	}
	for key, want := range cases {
		if IsCredentialKey(key) != want {
			t.Errorf("IsCredentialKey(%q) != %v", key, want)
		}
	}
}

func decodeCatalog(t *testing.T, text string) LocalCatalog {
	t.Helper()
	var catalog LocalCatalog
	if err := json.Unmarshal([]byte(text), &catalog); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return catalog
}

func TestLocalProvidersValid(t *testing.T) {
	good := `{"$schema":"https://opencode.ai/config.json","provider":{"local":{"npm":"@ai-sdk/openai-compatible",` +
		`"name":"Local","options":{"baseURL":"http://localhost:1234/v1"},` +
		`"models":{"m":{"name":"M","limit":{"context":8192,"output":1.5}}}}}}`
	if !LocalCatalogValid(decodeCatalog(t, good)) {
		t.Fatal("valid catalog refused")
	}
	bad := []string{
		`{}`,
		`{"provider":{}}`,
		`{"provider":{"":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{"m":{}}}}}`,
		`{"provider":{"local":{"npm":"other","options":{"baseURL":"x"},"models":{"m":{}}}}}`,
		`{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","name":"","options":{"baseURL":"x"},"models":{"m":{}}}}}`,
		`{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":""},"models":{"m":{}}}}}`,
		`{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{}}}}`,
		`{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{"m":{"limit":{"context":0}}}}}}`,
		`{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{"m":null}}}}`,
		`{"provider":{"local":null,"other":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{"m":{}}}}}`,
	}
	for _, text := range bad {
		if LocalCatalogValid(decodeCatalog(t, text)) {
			t.Errorf("invalid catalog accepted: %s", text)
		}
	}
	if !LocalCatalogValid(decodeCatalog(t, `{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{"m":{"limit":{"context":123456789012345678901234567890}}}}}}`)) {
		t.Error("a large integer limit is positive")
	}
	// An unknown top-level key anywhere is a refusal, not an ignored key, and
	// so is a wrong-typed limit.
	var catalog LocalCatalog
	if err := json.Unmarshal([]byte(`{"extra":1}`), &catalog); err == nil {
		t.Error("unknown top-level catalog key accepted")
	}
	if err := json.Unmarshal([]byte(`{"provider":{"local":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"x"},"models":{"m":{"limit":{"output":true}}}}}}`), &catalog); err == nil {
		t.Error("a wrong-typed model limit accepted")
	}
}

// TestHasCredentialKey walks objects and arrays for credential keys.
func TestHasCredentialKey(t *testing.T) {
	cases := map[string]bool{
		`{"provider":{"l":{"options":{"baseURL":"x"}}}}`:         false,
		`{"provider":{"l":{"options":{"apiKey":"k"}}}}`:          true,
		`{"provider":{"l":{"Headers":{}}}}`:                      true,
		`{"provider":[{"apiKey":1}]}`:                            true,
		`{"provider":[{"nested":[{"secretKey":1}]}]}`:            false,
		`{"$schema":"https://example/token"}`:                    false,
		`{"provider":{"l":{"x":{"y":{"credentials":1}}}}}`:       true,
		`{"Provider":{"l":{"password":"k"}}}`:                    true,
		`{"provider":{"l":{"options":{"token":[1,{"a":2}]}}}}`:   true,
		`{"provider":{"l":{"options":{"notoken":[1,{"a":2}]}}}}`: false,
		`{"apiKey":1}`: true,
	}
	for raw, want := range cases {
		if HasCredentialKey([]byte(raw)) != want {
			t.Errorf("HasCredentialKey(%s) != %v", raw, want)
		}
	}
}
