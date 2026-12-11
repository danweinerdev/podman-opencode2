// Package run assembles and runs the sandbox's podman run: the workspace and
// working directory, run flags (seccomp, engine mode, persistence and
// credential seeding, TTY, network, capabilities, runtime args), mounts, the
// environment with provider secrets and the agent-env file, linked-worktree
// metadata, command selection, and the child process with signal forwarding
// and exit mapping.
//
// Every check runs in the launcher's order; the first failure is the
// refusal. Errors carry the exact refusal text, without the program prefix.
package run

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/danweinerdev/podman-opencode2/internal/cli"
	"github.com/danweinerdev/podman-opencode2/internal/config"
	"github.com/danweinerdev/podman-opencode2/internal/host"
	"github.com/danweinerdev/podman-opencode2/internal/policy"
	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// Launch is one launch's resolved inputs and the podman run flags built so
// far.
type Launch struct {
	Podman         *host.Podman
	Cfg            *config.Config
	InvocationRoot string
	Mode           config.ContainersMode
	Image          string
	GlobalAid      string // canonical path, "" when absent
	GlobalGit      string // canonical path, "" when absent
	LocalProviders *host.LocalProviders
	HostState      []string

	// Set by ResolveWorkspace and ResolveWorkdir.
	Workspace  string // canonical; also the container path
	Workdir    string
	ProjectKey string

	// Flags are the podman run flags, before the image and command.
	Flags      []string
	userns     string // the --userns flag every container runs with
	dataVolume string
	seed       bool
}

func (l *Launch) hostEngine() bool { return l.Mode == config.ContainersHost }
func (l *Launch) nested() bool     { return l.Mode == config.ContainersNested }

func (l *Launch) add(flags ...string) { l.Flags = append(l.Flags, flags...) }

// exists is the path, through symlinks, there.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// guardHostPaths refuses a path that reaches host agent state, the global aid
// or Git config, or the local provider catalog. subject names the path in the
// message ("workspace", "mount source", "git metadata directory").
func (l *Launch) guardHostPaths(subject, path string) error {
	prefix := subject + " " + path + " "
	if policy.PathsOverlap(path, l.HostState...) {
		return errors.New(prefix + "overlaps host OpenCode/.agents/.claude/.mcp state")
	}
	if l.GlobalAid != "" && policy.PathsOverlap(path, l.GlobalAid) {
		return errors.New(prefix + "overlaps the user-global aid config")
	}
	if l.GlobalGit != "" && policy.PathsOverlap(path, l.GlobalGit) {
		return errors.New(prefix + "overlaps the user-global Git config")
	}
	if l.LocalProviders != nil && policy.PathsOverlap(path, l.LocalProviders.Path) {
		return errors.New(prefix + "overlaps the local provider catalog")
	}
	return nil
}

// ResolveWorkspace resolves the workspace (default: the invocation
// directory), which must exist, and refuses one that reaches host state or
// shadows a reserved container path. It also derives the project key.
func (l *Launch) ResolveWorkspace() error {
	workspace := ""
	if l.Cfg.Workspace != nil {
		workspace = *l.Cfg.Workspace
	}
	if workspace == "" {
		workspace = l.InvocationRoot
	}
	if !strings.HasPrefix(workspace, "/") {
		workspace = l.InvocationRoot + "/" + workspace
	}
	if !exists(workspace) {
		return errors.New("workspace does not exist: " + workspace)
	}
	workspace = host.Realpath(workspace)
	if err := l.guardHostPaths("workspace", workspace); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(l.InvocationRoot))
	l.ProjectKey = hex.EncodeToString(sum[:])[:16]
	switch {
	case policy.PathsOverlap(workspace, policy.WorkspaceReservedRoots...):
		return errors.New("workspace " + workspace + " shadows a baked config/plugin path")
	case policy.PathsOverlap(workspace, policy.SystemRoots...),
		policy.PathsOverlap(workspace, policy.MountTargetReservedRoots...):
		return errors.New("workspace " + workspace + " shadows a container system path")
	case l.nested() && policy.PathsOverlap(workspace, policy.NestedStorageMount):
		return errors.New("workspace " + workspace + " overlaps the nested engine's storage volume")
	}
	l.Workspace = workspace
	return nil
}

// ResolveWorkdir resolves the working directory (default: the workspace),
// which must stay within the workspace.
func (l *Launch) ResolveWorkdir() error {
	workdir := ""
	if l.Cfg.Workdir != nil {
		workdir = *l.Cfg.Workdir
	}
	switch {
	case workdir == "":
		workdir = l.Workspace
	case strings.HasPrefix(workdir, "/"):
	default:
		workdir = l.Workspace + "/" + workdir
	}
	workdir = host.Realpath(workdir)
	if workdir != l.Workspace && !strings.HasPrefix(workdir, l.Workspace+"/") {
		return errors.New("workdir " + workdir + " must stay within workspace " + l.Workspace)
	}
	l.Workdir = workdir
	return nil
}

// Assemble builds every podman run flag, in order, and returns the container
// command. It may seed credentials, create mount sources and write the
// agent-env file on the way.
func (l *Launch) Assemble(cmd *cli.Command) ([]string, error) {
	userns, err := imageUserns(l.Podman, l.Image)
	if err != nil {
		return nil, err
	}
	l.userns = userns
	l.add("--pull=never", "--rm", "--init", l.userns, "--security-opt", "label=disable")
	steps := []func() error{
		l.seccomp, l.containerEngine, l.persistence, l.seedCredentials, l.terminal, l.workspaceMounts,
		l.network, l.capabilities, l.runtimeArgs, l.mounts, l.environment, l.worktree,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return nil, err
		}
	}
	return l.command(cmd)
}

// imageUserns is the --userns flag for image: keep-id mapping the host user
// onto the image user recorded in the image's uid and gid labels, so files
// the host user owns (the workspace, the agent-env file) belong to the user
// the image runs as, whatever the host uid is. An image without the labels
// runs with plain keep-id, which is the same mapping when the image was
// built with the caller's own ids. Read after the image is ensured, since a
// build creates the labels.
func imageUserns(podman *host.Podman, image string) (string, error) {
	uid, hasUID := podman.ImageLabel(image, policy.ImageUIDLabel)
	gid, hasGID := podman.ImageLabel(image, policy.ImageGIDLabel)
	switch {
	case !hasUID && !hasGID:
		return "--userns=keep-id", nil
	case !hasUID:
		return "", errors.New("image " + image + " has the " + policy.ImageGIDLabel + " label but not " +
			policy.ImageUIDLabel + "; rebuild the image")
	case !hasGID:
		return "", errors.New("image " + image + " has the " + policy.ImageUIDLabel + " label but not " +
			policy.ImageGIDLabel + "; rebuild the image")
	}
	uidValue, err := imageID(image, policy.ImageUIDLabel, uid)
	if err != nil {
		return "", err
	}
	gidValue, err := imageID(image, policy.ImageGIDLabel, gid)
	if err != nil {
		return "", err
	}
	return "--userns=keep-id:uid=" + uidValue + ",gid=" + gidValue, nil
}

// imageID checks one id label: a non-negative decimal integer that fits a
// 32-bit id, returned in canonical form.
func imageID(image, label, value string) (string, error) {
	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil { // ParseUint takes digits only: no sign, space or exponent
		return "", errors.New("image " + image + " label " + label +
			" must be a non-negative decimal integer, got " + strconv.Quote(value))
	}
	return strconv.FormatUint(n, 10), nil
}

func (l *Launch) seccomp() error {
	value := l.Cfg.Seccomp
	if value == nil {
		return nil
	}
	seccomp := *value
	if strings.TrimSpace(seccomp) == "" {
		return errors.New("seccomp must not be empty or whitespace")
	}
	if seccomp == "unconfined" {
		l.add("--security-opt", "seccomp=unconfined")
		return nil
	}
	path := seccomp
	if !strings.HasPrefix(path, "/") {
		path = l.InvocationRoot + "/" + seccomp
	}
	info, err := os.Stat(path)
	if err != nil {
		return errors.New("seccomp profile does not exist: " + path)
	}
	if !info.Mode().IsRegular() {
		return errors.New("seccomp profile is not a regular file: " + path)
	}
	l.add("--security-opt", "seccomp="+host.Realpath(path))
	return nil
}

func (l *Launch) containerEngine() error {
	if l.hostEngine() {
		uid, err := host.ID("-u")
		if err != nil {
			return err
		}
		gid, err := host.ID("-g")
		if err != nil {
			return err
		}
		socket, ok := host.DiscoverContainerSocket(uid)
		if !ok {
			return errors.New(`containers "host" is set, but no accessible Podman user or Docker socket was found`)
		}
		l.add("-v", socket+":"+policy.ContainerSocketTarget)
		// Keep supplementary groups only when owner, primary-group and world
		// permissions do not already explain the user's access.
		owner, err := host.StatOwner(socket)
		if err != nil {
			return errors.New("unable to inspect container-engine socket: " + socket)
		}
		if owner.UID != uid && owner.GID != gid && owner.Mode&6 != 6 {
			groups, err := host.ID("-G")
			if err != nil {
				return err
			}
			for _, group := range strings.Fields(groups) {
				if group == owner.GID {
					l.add("--group-add", "keep-groups")
					break
				}
			}
		}
	}
	if l.nested() {
		if err := l.Podman.RequireNestedSupport(l.Image); err != nil {
			return err
		}
		l.add(policy.NestedRunFlags...)
		l.add("-v", "opencode2-containers-"+l.ProjectKey+":"+policy.NestedStorageMount)
	}
	return nil
}

func (l *Launch) dataMount() string {
	mount := l.dataVolume + ":" + policy.OpencodeDataMount
	if !l.nested() {
		// :U would hand a nested (root-started) volume to root.
		mount += ":U"
	}
	return mount
}

func (l *Launch) persistence() error {
	volume := "opencode2-data-" + l.ProjectKey
	var seed bool
	if persistence := l.Cfg.Persistence; persistence != nil {
		if persistence.DataVolume != nil {
			volume = *persistence.DataVolume
		}
		if persistence.SeedCredentials != nil {
			seed = *persistence.SeedCredentials
		}
	}
	l.seed = seed
	l.dataVolume = volume
	if volume == "" {
		return nil
	}
	if !policy.ValidVolumeName(volume) {
		return errors.New("invalid persistence.data_volume: " + volume)
	}
	if policy.PathsOverlap(l.Workspace, policy.OpencodeDataMount) {
		return errors.New("workspace " + l.Workspace + " overlaps the OpenCode data mount")
	}
	l.add(
		"-v", l.dataMount(),
		"-e", "XDG_DATA_HOME="+policy.OpencodeDataMount,
		"-e", "XDG_STATE_HOME="+policy.OpencodeDataMount+"/state",
		"-e", "OPENCODE_DATA_MOUNT="+policy.OpencodeDataMount,
		"-e", "OPENCODE_DATA_VOLUME="+volume,
	)
	return nil
}

func (l *Launch) seedCredentials() error {
	if !l.seed {
		return nil
	}
	if l.dataVolume == "" {
		ui.Notice("persistence.seed_credentials is ignored because persistence.data_volume is empty")
		return nil
	}
	seedFromHost(l.Podman, l.Image, l.userns, l.dataMount())
	return nil
}

func (l *Launch) terminal() error {
	if host.IsTerminal(os.Stdin.Fd()) && host.IsTerminal(os.Stdout.Fd()) {
		l.add("-it")
	}
	return nil
}

func (l *Launch) workspaceMounts() error {
	l.add("-v", l.Workspace+":"+l.Workspace, "-w", l.Workdir)
	if l.GlobalGit != "" {
		l.add("-v", l.GlobalGit+":"+policy.GlobalGitConfigTarget+":ro",
			"-e", "GIT_CONFIG_GLOBAL="+policy.GlobalGitConfigTarget)
	}
	if l.GlobalAid != "" {
		l.add("-v", l.GlobalAid+":"+policy.GlobalAidConfigTarget+":ro")
	}
	if l.LocalProviders != nil {
		l.add("-v", l.LocalProviders.Path+":"+policy.LocalProvidersTarget+":ro")
	}
	return nil
}

func (l *Launch) network() error {
	if l.Cfg.Network != nil && *l.Cfg.Network != "" {
		l.add("--network", *l.Cfg.Network)
	}
	return nil
}

func (l *Launch) capabilities() error {
	configured := []string{}
	for _, name := range l.Cfg.Capabilities {
		if name == "" {
			continue
		}
		normalized, err := policy.CheckCapability(name)
		if err != nil {
			return err
		}
		configured = append(configured, normalized)
		l.add("--cap-add", normalized)
	}
	if l.nested() {
		// Always passed, even empty, so an image ENV cannot supply the list.
		l.add("-e", policy.AgentCapsVar+"="+strings.Join(configured, ","))
	}
	return nil
}

func (l *Launch) runtimeArgs() error {
	for _, arg := range l.Cfg.RuntimeArgs {
		if arg == "" {
			continue
		}
		if !policy.HasAllowedRuntimeArgPrefix(arg) {
			return errors.New("runtime_args entry is not allowed: " + arg)
		}
		l.add(arg)
	}
	return nil
}
