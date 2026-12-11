package host

import (
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

// The subordinate id files read when getsubids is not on PATH. Tests may
// point them elsewhere.
var (
	SubuidFile = "/etc/subuid"
	SubgidFile = "/etc/subgid"
)

// addCount adds a decimal count to total, saturating instead of overflowing.
func addCount(total int64, digits string) int64 {
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || total > math.MaxInt64-n {
		return math.MaxInt64
	}
	return total + n
}

// HostSubidCount totals the subordinate uids (or gids, with groups) the host
// grants user. It prefers getsubids, which also sees NSS-provided ranges, and
// otherwise reads /etc/subuid or /etc/subgid, whose entries name the user or
// its numeric uid. A failing getsubids counts as none.
func HostSubidCount(user, uid string, groups bool) int64 {
	var total int64
	if getsubids, ok := LookPath("getsubids"); ok {
		args := []string{user}
		if groups {
			args = []string{"-g", user}
		}
		out, ok, err := output(getsubids, args...)
		if err != nil || !ok {
			return 0
		}
		// "<index>: <owner> <start> <count>" per range.
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 4 && asciidigits(fields[3]) {
				total = addCount(total, fields[3])
			}
		}
		return total
	}
	path := SubuidFile
	if groups {
		path = SubgidFile
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Split(line, ":")
		if len(fields) == 3 && (fields[0] == user || fields[0] == uid) && asciidigits(fields[2]) {
			total = addCount(total, fields[2])
		}
	}
	return total
}

// asciidigits reports whether s is one or more ASCII digits.
func asciidigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// RequireNestedSupport refuses nested mode where the inner engine could not
// map its id ranges, or where the image lacks the nested engine or the
// agent-env loader.
func (p *Podman) RequireNestedSupport(image string) error {
	user, err := ID("-un")
	if err != nil {
		return err
	}
	uid, err := ID("-u")
	if err != nil {
		return err
	}
	for _, kind := range []struct {
		groups     bool
		name, path string
	}{{false, "uid", "/etc/subuid"}, {true, "gid", "/etc/subgid"}} {
		count := HostSubidCount(user, uid, kind.groups)
		if count < policy.NestedMinSubids {
			return errors.New(`containers "nested" (the default) needs at least ` +
				strconv.Itoa(policy.NestedMinSubids) + " subordinate " + kind.name + "s for host user " + user +
				", found " + strconv.FormatInt(count, 10) + " (see " + kind.path + "); the inner engine's id " +
				"ranges would not fit in the sandbox's user namespace; to proceed, " + policy.NestedRefusalHint)
		}
	}
	if value, _ := p.ImageLabel(image, policy.NestedPodmanLabel); value != "1" {
		return errors.New(`containers "nested" (the default) needs an image built with the nested ` +
			"Podman engine, but image " + image + " does not carry " + policy.NestedPodmanLabel +
			`="1"; rebuild it with NESTED_PODMAN=1 (the Containerfile default); to proceed, ` +
			policy.NestedRefusalHint)
	}
	if value, _ := p.ImageLabel(image, policy.AgentEnvLabel); value != "1" {
		return errors.New(`containers "nested" (the default) needs an image that delivers the ` +
			"project environment after its root start, but image " + image + " does not carry " +
			policy.AgentEnvLabel + `="1": the image predates project-env delivery; rebuild it; to proceed, ` +
			policy.NestedRefusalHint)
	}
	return nil
}

// DiscoverContainerSocket returns the first accessible container-engine
// socket, canonicalized: the user Podman socket before a rootless or system
// Docker socket. It checks the node type and the user's read/write access,
// not API liveness.
func DiscoverContainerSocket(uid string) (string, bool) {
	var candidates []string
	xdgRuntime := os.Getenv("XDG_RUNTIME_DIR")
	if strings.HasPrefix(xdgRuntime, "/") {
		candidates = append(candidates, xdgRuntime+"/podman/podman.sock")
	}
	candidates = append(candidates, "/run/user/"+uid+"/podman/podman.sock")
	if strings.HasPrefix(xdgRuntime, "/") {
		candidates = append(candidates, xdgRuntime+"/docker.sock")
	}
	candidates = append(candidates, "/run/user/"+uid+"/docker.sock", "/var/run/docker.sock", "/run/docker.sock")

	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.Mode()&os.ModeSocket == 0 {
			continue
		}
		if syscall.Access(candidate, accessRead|accessWrite) != nil {
			continue
		}
		return Realpath(candidate), true
	}
	return "", false
}
