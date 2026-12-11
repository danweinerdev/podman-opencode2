package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// usernsFlags returns every --userns flag in argv.
func usernsFlags(argv []string) []string {
	var out []string
	for _, arg := range argv {
		if arg == "--userns" || strings.HasPrefix(arg, "--userns=") {
			out = append(out, arg)
		}
	}
	return out
}

// An image labelled with its user's ids runs every container, the main run
// and the credential-seeding ones, with the host user mapped onto that user.
// Every engine mode does.
func TestKeepIDMapsOntoImageUser(t *testing.T) {
	s := newSuite(t)
	s.installHostCLI("opencode2")
	for _, mode := range []any{false, "nested"} {
		root := s.mkdir("keepid-" + strings.Trim(marshalJSON(t, mode), `"`))
		s.writeJSON(filepath.Join(root, ".opencode-sandbox.json"), map[string]any{
			"image": "opencode2:test", "containers": mode, "command": []any{"/bin/true"},
			"persistence": map[string]any{"data_volume": "keepid-volume", "seed_credentials": true},
		})
		s.forgetRuns()
		s.ok(root, nil, opts{env: map[string]string{
			"PATH":             s.controlledPath(),
			"PODMAN_IMAGE_UID": "1000",
			"PODMAN_IMAGE_GID": "1001",
			"AUTH_LIST_STDOUT": "[]",
		}})
		runs := s.runs()
		if len(runs) != 3 {
			t.Fatalf("%v: expected list, import and main runs; got %d: %v", mode, len(runs), runs)
		}
		for index, label := range []string{"credential list", "credential import", "main run"} {
			if got := usernsFlags(runs[index]); !sameStrings(got, []string{"--userns=keep-id:uid=1000,gid=1001"}) {
				t.Errorf("%v %s: --userns flags %q, want [--userns=keep-id:uid=1000,gid=1001]", mode, label, got)
			}
		}
	}
}

// An image without the labels runs with plain keep-id.
func TestKeepIDUnlabelledImage(t *testing.T) {
	s := newSuite(t)
	s.ok(s.workspace, nil, opts{})
	if got := usernsFlags(s.argv()); !sameStrings(got, []string{"--userns=keep-id"}) {
		t.Fatalf("--userns flags %q, want [--userns=keep-id]", got)
	}
}

// One label without the other, or a label that is not a non-negative decimal
// integer, is a refusal naming the label and the image; nothing runs.
func TestKeepIDLabelRefusals(t *testing.T) {
	s := newSuite(t)
	cases := []struct {
		uid, gid string
		want     []string
	}{
		{"1000", "", []string{"io.opencode.image-gid", "opencode2:test"}},
		{"", "1000", []string{"io.opencode.image-uid", "opencode2:test"}},
		{"abc", "1000", []string{"io.opencode.image-uid", "opencode2:test", "abc"}},
		{"1000", "-1", []string{"io.opencode.image-gid", "opencode2:test", "-1"}},
		{"1000", "1e3", []string{"io.opencode.image-gid", "opencode2:test"}},
		{"1000", " 7", []string{"io.opencode.image-gid", "opencode2:test"}},
		{"99999999999", "1000", []string{"io.opencode.image-uid", "opencode2:test"}},
	}
	for _, tc := range cases {
		env := map[string]string{}
		if tc.uid != "" {
			env["PODMAN_IMAGE_UID"] = tc.uid
		}
		if tc.gid != "" {
			env["PODMAN_IMAGE_GID"] = tc.gid
		}
		s.forgetRuns()
		s.fails(s.workspace, "accepted image labels uid="+tc.uid+" gid="+tc.gid, nil, opts{env: env}, tc.want...)
		if len(s.runs()) != 0 {
			t.Fatalf("uid=%q gid=%q: a container ran despite the refusal", tc.uid, tc.gid)
		}
	}
}
