package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoConfigDefaults ports _no_config_defaults.
func TestNoConfigDefaults(t *testing.T) {
	s := newSuite(t)
	home := s.mkdir("default-home")
	workspace := s.mkdir("default-workspace")
	proc := s.ok(workspace, nil, opts{viaPath: true, env: map[string]string{"HOME": home}})
	if !strings.Contains(string(proc.stderr), "warning: no .opencode-sandbox.json found") {
		t.Fatalf("launcher did not warn about the missing sandbox config:\n%s", proc.stderr)
	}
	argv := s.argv()
	s.hasLine(argv, workspace+":"+workspace, "argv")
	s.hasLine(argv, workspace, "argv")
	s.hasLine(argv, "opencode2:latest", "argv")
	s.hasLine(argv, "opencode2", "argv")
	s.hasLine(argv, "--standalone", "argv")
	key := sha256Short(workspace)
	s.noSubstring(argv, "/workspace/", "argv")
	s.noSubstring(argv, ":/src", "argv")
	// No config means the launcher's defaults, which now include the nested
	// engine: a no-config project is not an engine-free exception.
	s.hasLine(argv, fmt.Sprintf("opencode2-containers-%s:/var/lib/opencode-containers", key), "argv")
	s.hasLine(argv, fmt.Sprintf("opencode2-data-%s:/var/lib/opencode-data", key), "argv")
	s.noSubstring(argv, "opencode-data:U", "argv")
	s.noSubstring(argv, "/run/opencode-container-engine.sock", "argv")
	s.noSubstring(argv, "/opt/opencode/config/opencode/aid.json", "argv")
	s.noSubstring(argv, "/run/opencode/gitconfig", "argv")
}

// TestGitconfigMounts ports _gitconfig_mounts.
func TestGitconfigMounts(t *testing.T) {
	s := newSuite(t)
	defaultWorkspace := s.mkdir("default-workspace")
	// HOME and the file itself may both be symlinks. The launcher must still
	// mount only the canonical exact file at the stable Git override target,
	// not host HOME or the source file's parent directory.
	real := s.mkdir("gitconfig-real")
	homeReal := s.mkdir("gitconfig-home-real")
	if err := os.WriteFile(filepath.Join(real, "config"), []byte("[user]\n  name = Test User\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, "config"), filepath.Join(homeReal, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	homeLink := s.dir("gitconfig-home-link")
	if err := os.Symlink(homeReal, homeLink); err != nil {
		t.Fatal(err)
	}
	unusedXDG := filepath.Join(s.tmp, "unused-xdg-config")
	env := map[string]string{"HOME": homeLink, "XDG_CONFIG_HOME": unusedXDG}
	s.ok(defaultWorkspace, nil, opts{viaPath: true, env: env})
	argv := s.argv()
	s.hasLine(argv, filepath.Join(real, "config")+":/run/opencode/gitconfig:ro", "argv")
	s.hasLine(argv, "GIT_CONFIG_GLOBAL=/run/opencode/gitconfig", "argv")
	s.noSubstring(argv, real+"/:", "argv")
	s.noSubstring(argv, homeReal+"/:", "argv")

	// An additional writable mount cannot expose the canonical config
	// through a second path.
	overlapWorkspace := s.mkdir("gitconfig-overlap-workspace")
	overlapCfg := filepath.Join(overlapWorkspace, ".opencode-sandbox.json")
	s.writeJSON(overlapCfg, map[string]any{
		"mounts": []any{map[string]any{"source": real, "target": "/mnt/gitconfig"}},
	})
	s.fails(overlapWorkspace, "launcher exposed the user-global Git config through an additional mount",
		nil, opts{viaPath: true, env: env}, "overlaps the user-global Git config")

	// Workspace environment settings cannot redirect Git away from the
	// dedicated launcher-owned global config mount.
	s.writeJSON(overlapCfg, map[string]any{
		"env": map[string]any{"set": map[string]any{"GIT_CONFIG_GLOBAL": "/mnt/other"}},
	})
	s.fails(overlapWorkspace, "launcher allowed workspace override of GIT_CONFIG_GLOBAL",
		nil, opts{viaPath: true, env: env}, "reserved", "GIT_CONFIG_GLOBAL")
}

// globalAidSetup creates the canonical config directory, its symlink, and the
// aid.json the global-aid tests share.
func globalAidSetup(t *testing.T, s *suite) (real, link, aid string) {
	t.Helper()
	real = s.mkdir("global-aid-real")
	if err := os.MkdirAll(filepath.Join(real, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	link = s.dir("global-aid-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	aid = filepath.Join(real, "opencode", "aid.json")
	s.writeJSON(aid, map[string]any{"agents": map[string]any{"aid-orchestrator": "orchestration"}})
	return real, link, aid
}

// TestGlobalAidConfig ports _global_aid_config.
func TestGlobalAidConfig(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	defaultWorkspace := s.mkdir("default-workspace")
	real, link, _ := globalAidSetup(t, s)
	s.ok(defaultWorkspace, nil, opts{viaPath: true,
		env: map[string]string{"HOME": defaultHome, "XDG_CONFIG_HOME": link}})
	argv := s.argv()
	s.hasLine(argv,
		filepath.Join(real, "opencode", "aid.json")+":/opt/opencode/config/opencode/aid.json:ro", "argv")
	s.noLine(argv, filepath.Join(real, "opencode")+":/opt/opencode/config/opencode", "argv")

	// The default XDG location, ~/.config/opencode/aid.json, is the same path
	// OpenCode and ai-devtools read on the host. The launcher's own
	// read-only single-file mount is allowed even though the surrounding
	// directory is protected from user mounts and workspaces.
	defaultAidHome := s.mkdir("global-aid-default-home")
	if err := os.MkdirAll(filepath.Join(defaultAidHome, ".config", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.writeJSON(filepath.Join(defaultAidHome, ".config", "opencode", "aid.json"),
		map[string]any{"agents": map[string]any{"aid-orchestrator": "orchestration"}})
	s.ok(defaultWorkspace, nil, opts{viaPath: true, env: map[string]string{"HOME": defaultAidHome}})
	s.hasLine(s.argv(),
		filepath.Join(defaultAidHome, ".config", "opencode", "aid.json")+
			":/opt/opencode/config/opencode/aid.json:ro", "argv")
}

// TestGlobalAidLegacyPath ports _global_aid_legacy_path.
func TestGlobalAidLegacyPath(t *testing.T) {
	s := newSuite(t)
	defaultWorkspace := s.mkdir("default-workspace")
	legacyHome := s.mkdir("global-aid-legacy-home")
	legacyDir := filepath.Join(legacyHome, ".config", "opencode2")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(legacyDir, "aid.json")
	s.writeJSON(legacy, map[string]any{"agents": map[string]any{"aid-orchestrator": "orchestration"}})
	proc := s.ok(defaultWorkspace, nil, opts{viaPath: true, env: map[string]string{"HOME": legacyHome}})
	s.noSubstring(s.argv(), "aid.json", "argv")
	if got := strings.Count(string(proc.stderr), "ignoring legacy global aid config"); got != 1 {
		t.Fatalf("legacy aid config warning was emitted %d times:\n%s", got, proc.stderr)
	}
	for _, needle := range []string{
		"ignoring legacy global aid config",
		legacy,
		"move",
		filepath.Join(legacyHome, ".config", "opencode", "aid.json"),
	} {
		if !strings.Contains(string(proc.stderr), needle) {
			t.Fatalf("legacy aid config warning lacks %q:\n%s", needle, proc.stderr)
		}
	}
}

// TestGlobalAidOverlap ports _global_aid_overlap.
func TestGlobalAidOverlap(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	real, link, _ := globalAidSetup(t, s)
	env := map[string]string{"HOME": defaultHome, "XDG_CONFIG_HOME": link}
	workspace := s.mkdir("global-aid-overlap-workspace")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"mounts": []any{map[string]any{
			"source": filepath.Join(real, "opencode"), "target": "/mnt/global-aid",
		}},
	})
	s.fails(workspace, "launcher exposed the global aid config through an additional mount",
		nil, opts{viaPath: true, env: env}, "overlaps host OpenCode/.agents/.claude/.mcp state")

	// A workspace that contains the config is refused too.
	s.fails(filepath.Join(real, "opencode"), "launcher accepted a workspace containing the global aid config",
		nil, opts{viaPath: true, env: env}, "overlaps host OpenCode/.agents/.claude/.mcp state")

	// A config symlinked outside the protected config directory is still
	// protected by the exact-file guard.
	aidReal := s.mkdir("global-aid-real-file")
	s.writeJSON(filepath.Join(aidReal, "aid.json"), map[string]any{"agents": map[string]any{}})
	symlinkConfig := s.dir("global-aid-symlink-config")
	if err := os.MkdirAll(filepath.Join(symlinkConfig, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(aidReal, "aid.json"), filepath.Join(symlinkConfig, "opencode", "aid.json")); err != nil {
		t.Fatal(err)
	}
	symlinkEnv := map[string]string{"HOME": defaultHome, "XDG_CONFIG_HOME": symlinkConfig}
	s.fails(aidReal, "launcher accepted a workspace containing a symlinked global aid config",
		nil, opts{viaPath: true, env: symlinkEnv}, "overlaps the user-global aid config")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"mounts": []any{map[string]any{"source": aidReal, "target": "/mnt/global-aid"}},
	})
	s.fails(workspace, "launcher exposed a symlinked global aid config through an additional mount",
		nil, opts{viaPath: true, env: symlinkEnv}, "overlaps the user-global aid config")
}

// TestGlobalAidGitMetadataOverlap ports _global_aid_git_metadata_overlap.
func TestGlobalAidGitMetadataOverlap(t *testing.T) {
	s := newSuite(t)
	workspace := s.mkdir("aid-git-workspace")
	configHome := s.mkdir("aid-git-config")
	gitHome := s.dir("aid-git-metadata")
	gitRun(t, "init", "-q", "--initial-branch=main", "--separate-git-dir", gitHome, workspace)
	s.writeJSON(filepath.Join(gitHome, "aid.json"), map[string]any{"agents": map[string]any{}})
	if err := os.MkdirAll(filepath.Join(configHome, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(gitHome, "aid.json"),
		filepath.Join(configHome, "opencode", "aid.json")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", workspace, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"commit", "-qm", "initial", "--allow-empty")
	s.writeJSON(filepath.Join(workspace, ".opencode-sandbox.json"), map[string]any{
		"image": "opencode2:test", "command": []any{"/bin/true"},
	})
	s.fails(workspace, "launcher accepted git metadata containing the global aid config", nil,
		opts{env: map[string]string{"HOME": s.dir("aid-git-home"), "XDG_CONFIG_HOME": configHome}},
		"git metadata directory", "overlaps the user-global aid config")
}

// TestGlobalAidConfigWithWorkspaceConfig ports _global_aid_config_with_workspace_config.
func TestGlobalAidConfigWithWorkspaceConfig(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	defaultWorkspace := s.mkdir("default-workspace")
	real, link, _ := globalAidSetup(t, s)
	s.writeJSON(filepath.Join(defaultWorkspace, ".opencode-sandbox.json"), map[string]any{})
	s.ok(defaultWorkspace, nil, opts{viaPath: true,
		env: map[string]string{"HOME": defaultHome, "XDG_CONFIG_HOME": link}})
	s.hasLine(s.argv(),
		filepath.Join(real, "opencode", "aid.json")+":/opt/opencode/config/opencode/aid.json:ro", "argv")
}

// TestMalformedGlobalAid ports _malformed_global_aid.
func TestMalformedGlobalAid(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	defaultWorkspace := s.mkdir("default-workspace")
	_, link, aid := globalAidSetup(t, s)
	env := map[string]string{"HOME": defaultHome, "XDG_CONFIG_HOME": link}
	cases := []struct{ text, reject string }{
		{"{ not json\n", "launcher accepted malformed global aid JSON"},
		{"\xef\xbb\xbf{}\n", "launcher accepted a BOM in the global aid config"},
		{`{"agents": NaN}` + "\n", "launcher accepted NaN in the global aid config"},
		{"{}\n{}\n", "launcher accepted multiple global aid JSON documents"},
		{"[]\n", "launcher accepted a non-object global aid config"},
	}
	for _, item := range cases {
		if err := os.WriteFile(aid, []byte(item.text), 0o644); err != nil {
			t.Fatal(err)
		}
		s.fails(defaultWorkspace, item.reject, nil, opts{viaPath: true, env: env},
			"invalid global aid config")
	}
	if err := os.Remove(aid); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(aid, 0o755); err != nil {
		t.Fatal(err)
	}
	s.fails(defaultWorkspace, "launcher accepted a non-file global aid path", nil,
		opts{viaPath: true, env: env}, "global aid config", "regular file")
	if err := os.RemoveAll(aid); err != nil {
		t.Fatal(err)
	}
}

// TestPartialConfig ports _partial_config.
func TestPartialConfig(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	defaultWorkspace := s.mkdir("default-workspace")
	s.writeJSON(filepath.Join(defaultWorkspace, ".opencode-sandbox.json"), map[string]any{})
	proc := s.ok(defaultWorkspace, nil, opts{viaPath: true, env: map[string]string{"HOME": defaultHome}})
	if strings.Contains(string(proc.stderr), "no .opencode-sandbox.json found") {
		t.Fatalf("launcher warned despite a present sandbox config:\n%s", proc.stderr)
	}
	s.hasLine(s.argv(), "opencode2:latest", "argv")
}

// TestPodmanSecrets ports _podman_secrets.
func TestPodmanSecrets(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	defaultWorkspace := s.mkdir("default-workspace")
	// Existing user-global Podman secrets are not injected without project
	// opt-in; the normal name-only host environment fallback remains active.
	s.ok(defaultWorkspace, nil, opts{viaPath: true, env: map[string]string{
		"HOME":              defaultHome,
		"AVAILABLE_SECRETS": "openai-api-key",
		"OPENAI_API_KEY":    "environment-fallback",
	}})
	argv := s.argv()
	s.noSubstring(argv, "type=env,target=OPENAI_API_KEY", "argv")
	// The default mode is nested, so the forwarded host value travels in the
	// agent environment file rather than in `-e`.
	s.noLine(argv, "OPENAI_API_KEY", "argv")
	s.hasSubstring(argv, ":/run/opencode/agent-env:ro", "argv")

	// Explicitly configured known Podman secrets take precedence over a
	// same-named host environment variable and map to the provider variable
	// OpenCode2 expects.
	s.writeJSON(filepath.Join(defaultWorkspace, ".opencode-sandbox.json"), map[string]any{
		"provider_secrets": []any{"openai-api-key", "deepseek-api-key"},
	})
	s.ok(defaultWorkspace, nil, opts{viaPath: true, env: map[string]string{
		"HOME":              defaultHome,
		"AVAILABLE_SECRETS": "openai-api-key,deepseek-api-key",
		"OPENAI_API_KEY":    "must-not-be-forwarded",
	}})
	argv = s.argv()
	s.hasLine(argv, "openai-api-key,type=env,target=OPENAI_API_KEY", "argv")
	s.hasLine(argv, "deepseek-api-key,type=env,target=DEEPSEEK_API_KEY", "argv")
	s.noLine(argv, "OPENAI_API_KEY", "argv")
	s.noSubstring(argv, "must-not-be-forwarded", "argv")
}

// TestDataVolumeOverride ports _data_volume_override.
func TestDataVolumeOverride(t *testing.T) {
	s := newSuite(t)
	defaultHome := s.mkdir("default-home")
	defaultWorkspace := s.mkdir("default-workspace")
	s.writeJSON(filepath.Join(defaultWorkspace, ".opencode-sandbox.json"), map[string]any{
		"containers":  false,
		"persistence": map[string]any{"data_volume": "project-opencode-data"},
	})
	s.ok(defaultWorkspace, nil, opts{viaPath: true, env: map[string]string{"HOME": defaultHome}})
	argv := s.argv()
	s.hasLine(argv, "project-opencode-data:/var/lib/opencode-data:U", "argv")
	s.hasLine(argv, "XDG_STATE_HOME=/var/lib/opencode-data/state", "argv")
}
