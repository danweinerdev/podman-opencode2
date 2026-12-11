// Package policy holds the sandbox policy as pure tables and rules: reserved
// roots and path overlap, environment names, capabilities, runtime-arg
// prefixes, provider secrets, and the local provider catalog shape. It does
// no I/O; docs/SANDBOX.md is the policy it implements.
package policy

import "time"

// Prog is the launcher's name, the prefix of every message it prints.
const Prog = "opencode-container"

// DefaultImage is the image run when the config names none.
const DefaultImage = "opencode2:latest"

// DefaultCommand is the command run when neither the CLI nor the config
// names one.
var DefaultCommand = []string{"opencode2", "--standalone"}

// ShellCommand is what the shell subcommand runs.
var ShellCommand = []string{"bash", "-l"}

// BakedRoots are the baked config/plugin paths and launcher control mounts;
// no additional mount may shadow them.
var BakedRoots = []string{
	"/etc/opencode",
	"/opt/opencode",
	"/opt/mcp",
	"/run/opencode",
}

// SystemRoots are system directories a user mount may never shadow in any
// mode. /usr/local/libexec is named separately for the entrypoint.
var SystemRoots = []string{
	"/usr",
	"/bin",
	"/sbin",
	"/lib",
	"/lib64",
	"/etc",
	"/usr/local/libexec",
}

// MountTargetReservedRoots are reserved mount targets on top of SystemRoots:
// the kernel's virtual filesystems and paths the image's filesystem links
// elsewhere. They are checked as written and as the host resolves them.
var MountTargetReservedRoots = []string{
	"/sys",
	"/proc",
	"/dev",
	"/var/run",
	"/var/lock",
	"/var/lib/rpm",
}

// WorkspaceReservedRoots are the paths the workspace, mounted at its
// canonical host path, may not shadow.
var WorkspaceReservedRoots = []string{
	"/etc/opencode",
	"/opt/opencode",
	"/opt/mcp",
	"/run/opencode",
	"/run/opencode-container-engine.sock",
}

// Fixed container paths, labels and variables.
const (
	GlobalGitConfigTarget = "/run/opencode/gitconfig"
	GlobalAidConfigTarget = "/opt/opencode/config/opencode/aid.json"
	ContainerSocketTarget = "/run/opencode-container-engine.sock"
	LocalProvidersTarget  = "/opt/opencode/config/opencode/opencode.json"
	LocalProvidersLabel   = "io.opencode.local-providers-sha256"
	OpencodeDataMount     = "/var/lib/opencode-data"
	// EntrypointTarget is the image's cgroup/privilege prelude, pinned in
	// nested mode.
	EntrypointTarget = "/usr/local/libexec/opencode-entrypoint"
	// AgentEnvTarget is where nested mode mounts the project environment file.
	AgentEnvTarget = "/run/opencode/agent-env"
	// AgentCapsVar carries the configured capability names to the prelude.
	AgentCapsVar = "OPENCODE_AGENT_CAPABILITIES"
	// AgentEnvLabel marks an image whose loader applies the agent-env file.
	AgentEnvLabel = "io.opencode.agent-env"
	// NestedStorageMount is the nested engine's per-project graph root.
	NestedStorageMount = "/var/lib/opencode-containers"
	// NestedPodmanLabel marks an image built with NESTED_PODMAN=1.
	NestedPodmanLabel = "io.opencode.nested-podman"
	// ImageUIDLabel and ImageGIDLabel record the image user's ids. The
	// launcher maps the host user onto them with
	// --userns=keep-id:uid=<uid>,gid=<gid>.
	ImageUIDLabel = "io.opencode.image-uid"
	ImageGIDLabel = "io.opencode.image-gid"
	// NestedMinSubids is the subordinate id count nested mode needs.
	NestedMinSubids = 65536
)

// SeedCredentialsTimeout bounds each credential-seeding step.
const SeedCredentialsTimeout = 30 * time.Second

// NestedRefusalHint ends every refusal of the default nested engine.
const NestedRefusalHint = `set "containers": false in .opencode-sandbox.json for no engine, or ` +
	`"containers": "host" to mount the host engine socket (which exposes the ` +
	`host engine to the sandbox)`

// NestedRunFlags are the podman run flags nested mode adds.
var NestedRunFlags = []string{
	"--user", "0",
	"--entrypoint", EntrypointTarget,
	"--cap-add", "SYS_ADMIN",
	"--security-opt", "systempaths=unconfined",
	"--device", "/dev/net/tun",
}

// ProviderEnvVars are forwarded by name when set in the host environment.
var ProviderEnvVars = []string{
	"OPENAI_API_KEY",
	"ANTHROPIC_API_KEY",
	"DEEPSEEK_API_KEY",
	"GROQ_API_KEY",
	"GOOGLE_API_KEY",
	"GEMINI_API_KEY",
	"GOOGLE_GENERATIVE_AI_API_KEY",
	"MISTRAL_API_KEY",
	"XAI_API_KEY",
	"OPENROUTER_API_KEY",
	"PERPLEXITY_API_KEY",
	"COHERE_API_KEY",
	"TOGETHER_API_KEY",
	"AZURE_OPENAI_API_KEY",
}

// AllowedRuntimeArgPrefixes are the only runtime_args a config may pass.
var AllowedRuntimeArgPrefixes = []string{
	"--add-host=",
	"--pids-limit=",
	"--ulimit=",
}

// PathsOverlap reports whether path equals, contains, or is contained by any
// root. It is a string-prefix test on '/'-separated paths: "/" overlaps
// everything and "/usr2" does not overlap "/usr".
func PathsOverlap(path string, roots ...string) bool {
	for _, root := range roots {
		if path == "/" || root == "/" {
			return true
		}
		if path == root || hasPrefix(path, root+"/") || hasPrefix(root, path+"/") {
			return true
		}
	}
	return false
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

// HasAllowedRuntimeArgPrefix reports whether a runtime_args entry is allowed.
func HasAllowedRuntimeArgPrefix(arg string) bool {
	for _, prefix := range AllowedRuntimeArgPrefixes {
		if hasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}
