package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProviderCatalogRuntime ports _provider_catalog_runtime. The
// duplicate-key case is deliberately omitted: after the decoder cleanup the
// last duplicate wins instead of refusing.
func TestProviderCatalogRuntime(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("provider-workspace")
	sharedRoot := s.mkdir("shared-config-real")
	shared := filepath.Join(sharedRoot, "opencode2")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	sharedLink := s.dir("shared-config-link")
	if err := os.Symlink(sharedRoot, sharedLink); err != nil {
		t.Fatal(err)
	}
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:provider-runtime-test",
		"build": map[string]any{
			"containerfile": filepath.Join(rootDir, "Containerfile"),
			"context":       rootDir,
		},
		"command": []any{"/bin/true"},
	})
	catalog := filepath.Join(shared, "local-providers.json")
	copyFile(t, filepath.Join(rootDir, "examples", "local-providers.json.example"), catalog)
	catalogBytes, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"HOME":                                s.dir("provider-home"),
		"XDG_CONFIG_HOME":                     sharedLink,
		"PODMAN_IMAGE_EXISTS":                 "1",
		"PODMAN_IMAGE_LOCAL_PROVIDERS_SHA256": sha256Hex(catalogBytes),
	}

	_ = os.Remove(s.buildArgvLog)
	s.ok(workspace, nil, opts{viaPath: true, env: env})
	s.hasLine(s.argv(), catalog+":/opt/opencode/config/opencode/opencode.json:ro", "argv")
	if exists(s.buildArgvLog) {
		t.Fatal("launcher rebuilt an existing image to install the local-provider catalog")
	}

	// A changed present catalog must rebuild an existing configured image
	// when its recorded digest does not match, without mounting it into the
	// build process.
	if err := os.WriteFile(catalog, append(catalogBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	changedDigest := sha256Hex(changed)
	s.ok(workspace, nil, opts{viaPath: true, env: env})
	buildArgv := s.buildArgv()
	s.hasLine(buildArgv, "LOCAL_PROVIDERS_SHA256="+changedDigest, "build argv")
	s.hasLine(buildArgv, "io.opencode.local-providers-sha256="+changedDigest, "build argv")
	s.noSubstring(buildArgv, "/run/opencode2-build-config/", "build argv")
	s.noSubstring(buildArgv, catalog+":", "build argv")

	// Removing the catalog removes the mount on the next launch without a
	// rebuild because the catalog is runtime-only.
	if err := os.Remove(catalog); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(s.buildArgvLog)
	s.ok(workspace, nil, opts{viaPath: true, env: env})
	s.noSubstring(s.argv(), "/opt/opencode/config/opencode/opencode.json", "argv")
	if exists(s.buildArgvLog) {
		t.Fatal("launcher rebuilt after removing a runtime-only provider catalog")
	}

	// A configured build receives the catalog digest as a cache key but never
	// receives the catalog itself; only the subsequent run mounts it.
	copyFile(t, filepath.Join(rootDir, "examples", "local-providers.json.example"), catalog)
	catalogBytes, err = os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256Hex(catalogBytes)
	s.ok(workspace, nil, opts{viaPath: true, env: map[string]string{
		"HOME":                                s.dir("provider-home"),
		"XDG_CONFIG_HOME":                     sharedLink,
		"PODMAN_IMAGE_EXISTS":                 "0",
		"PODMAN_IMAGE_LOCAL_PROVIDERS_SHA256": sha256Hex(catalogBytes),
	}})
	buildArgv = s.buildArgv()
	s.hasLine(buildArgv, "LOCAL_PROVIDERS_SHA256="+digest, "build argv")
	s.hasLine(buildArgv, "io.opencode.local-providers-sha256="+digest, "build argv")
	s.noSubstring(buildArgv, "/run/opencode2-build-config/", "build argv")
	s.noSubstring(buildArgv, catalog+":", "build argv")
	s.hasLine(s.argv(), catalog+":/opt/opencode/config/opencode/opencode.json:ro", "argv")

	// Credential-bearing catalogs fail before a container is launched.
	refusals := []struct {
		name string
		body string
	}{
		{"credential-bearing", marshalJSON(t, map[string]any{"provider": map[string]any{"local": map[string]any{
			"npm": "@ai-sdk/openai-compatible",
			"options": map[string]any{
				"baseURL": "http://host.containers.internal:18080/v1",
				"apiKey":  "must-not-be-mounted",
			},
			"models": map[string]any{"model": map[string]any{}},
		}}})},
		{"BOM", "\xef\xbb\xbf{}\n"},
		{"NaN", `{"provider": NaN}` + "\n"},
		{"multiple documents", `{"provider":{"first-valid":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://host.containers.internal:18080/v1"},"models":{"model":{}}}}}` +
			"\n" + compactExample(t) + "\n"},
		{"non-object model", marshalJSON(t, map[string]any{"provider": map[string]any{"local": map[string]any{
			"npm": "@ai-sdk/openai-compatible",
			"options": map[string]any{
				"baseURL": "http://host.containers.internal:18080/v1",
			},
			"models": map[string]any{"broken": nil},
		}}})},
	}
	for _, item := range refusals {
		if err := os.WriteFile(catalog, []byte(item.body), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(s.argvLog)
		s.fails(workspace, "launcher accepted a "+item.name+" local-provider catalog",
			nil, opts{viaPath: true, env: env}, "invalid local provider catalog")
		if exists(s.argvLog) {
			t.Fatalf("launcher ran a container with a %s provider catalog", item.name)
		}
	}
}

// TestProviderCatalogUnstampedImage ports _provider_catalog_unstamped_image.
func TestProviderCatalogUnstampedImage(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("provider-unstamped")
	configHome := s.mkdir("provider-unstamped-config")
	shared := filepath.Join(configHome, "opencode2")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:provider-unstamped-test",
		"build": map[string]any{
			"containerfile": filepath.Join(rootDir, "Containerfile"),
			"context":       rootDir,
		},
		"command": []any{"/bin/true"},
	})
	catalog := filepath.Join(shared, "local-providers.json")
	copyFile(t, filepath.Join(rootDir, "examples", "local-providers.json.example"), catalog)
	env := map[string]string{
		"HOME":                s.dir("provider-unstamped-home"),
		"XDG_CONFIG_HOME":     configHome,
		"PODMAN_IMAGE_EXISTS": "1",
	}

	for _, item := range []struct {
		label  string
		reason string
		set    bool
	}{
		{"absent", "an image whose recorded digest is the Containerfile default", true},
		{"", "an image carrying no provider-catalog label", false},
	} {
		_ = os.Remove(s.buildArgvLog)
		runEnv := map[string]string{}
		for key, value := range env {
			runEnv[key] = value
		}
		if item.set {
			runEnv["PODMAN_IMAGE_LOCAL_PROVIDERS_SHA256"] = item.label
		}
		proc := s.ok(workspace, nil, opts{viaPath: true, env: runEnv})
		if exists(s.buildArgvLog) {
			t.Fatalf("launcher rebuilt %s", item.reason)
		}
		s.hasSubstring([]string{string(proc.stderr)}, "records no provider-catalog digest", "stderr")
		s.hasLine(s.argv(), catalog+":/opt/opencode/config/opencode/opencode.json:ro", "argv")
	}

	// A launcher-stamped digest still carries the comparison this check
	// exists for: a moved catalog is exactly one rebuild.
	_ = os.Remove(s.buildArgvLog)
	catalogBytes, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	proc := s.ok(workspace, nil, opts{viaPath: true, env: map[string]string{
		"HOME":                                s.dir("provider-unstamped-home"),
		"XDG_CONFIG_HOME":                     configHome,
		"PODMAN_IMAGE_EXISTS":                 "1",
		"PODMAN_IMAGE_LOCAL_PROVIDERS_SHA256": strings.Repeat("0", 64),
	}})
	s.hasLine(s.buildArgv(),
		"io.opencode.local-providers-sha256="+sha256Hex(catalogBytes), "build argv")
	if strings.Contains(string(proc.stderr), "records no provider-catalog digest") {
		t.Fatalf("a stamped image must not warn about provenance:\n%s", proc.stderr)
	}
}
