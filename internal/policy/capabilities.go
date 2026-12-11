package policy

import (
	"errors"
	"strings"
)

// AllowedCapabilities are the capabilities a config may add, sorted: the
// useful set that cannot bypass file permissions, change uid/gid, or act on
// processes or kernel state outside the agent's own. image/opencode-entrypoint
// keeps its own copy; internal/imagecontract checks they agree.
var AllowedCapabilities = []string{
	"IPC_LOCK",
	"NET_ADMIN",
	"NET_BIND_SERVICE",
	"NET_BROADCAST",
	"NET_RAW",
	"SYS_NICE",
	"SYS_RESOURCE",
}

// CapabilityRefusals maps each refused capability to the rule it breaks.
var CapabilityRefusals = map[string]string{
	// File permission checks.
	"CHOWN":           "it can change a file's owner, bypassing file permissions",
	"DAC_OVERRIDE":    "it bypasses file read, write and execute permissions",
	"DAC_READ_SEARCH": "it bypasses file read and directory search permissions",
	"FOWNER":          "it bypasses ownership checks on write and mode changes",
	"FSETID":          "it can keep setuid/setgid bits on write, bypassing permissions",
	"SETFCAP":         "it can set file capabilities, bypassing file permissions",
	"LINUX_IMMUTABLE": "it can set immutable and append-only file attributes",
	// uid/gid.
	"SETGID":  "it can change a process's gid",
	"SETPCAP": "it can change another process's capabilities",
	"SETUID":  "it can change a process's uid",
	// Processes and kernel state outside the agent's own.
	"AUDIT_CONTROL":      "it can configure kernel auditing",
	"AUDIT_READ":         "it can read the kernel audit log",
	"AUDIT_WRITE":        "it can write the kernel audit log",
	"BLOCK_SUSPEND":      "it can block host suspend",
	"BPF":                "it can load kernel BPF programs",
	"CHECKPOINT_RESTORE": "it can checkpoint and restore other processes",
	"KILL":               "it can signal processes outside the agent's own",
	"LEASE":              "it can take leases on files outside the agent's own",
	"MAC_ADMIN":          "it can administer a mandatory access control policy",
	"MAC_OVERRIDE":       "it can override a mandatory access control policy",
	"MKNOD":              "it can create device nodes",
	"PERFMON":            "it can observe host-wide performance state",
	"SYSLOG":             "it can read kernel logs and set the console log level",
	"SYS_ADMIN":          "it can administer namespaces, mounts and host kernel state",
	"SYS_BOOT":           "it can reboot the host",
	"SYS_MODULE":         "it can load kernel modules",
	"SYS_PACCT":          "it can enable process accounting",
	"SYS_PTRACE":         "it can inspect and control other processes",
	"SYS_RAWIO":          "it can access raw I/O ports and devices",
	"SYS_TIME":           "it can set the host clock",
	"SYS_TTY_CONFIG":     "it can configure terminals outside the agent's own",
	"WAKE_ALARM":         "it can wake or reboot the host",
}

// NormalizeCapability is the canonical spelling of a capability: upper case,
// with one optional CAP_ prefix dropped.
func NormalizeCapability(name string) string {
	upper := strings.ToUpper(name)
	return strings.TrimPrefix(upper, "CAP_")
}

// IsAllowedCapability reports whether a normalized name is on the allow-list.
func IsAllowedCapability(normalized string) bool {
	for _, allowed := range AllowedCapabilities {
		if allowed == normalized {
			return true
		}
	}
	return false
}

// CheckCapability normalizes a configured capability and refuses it unless it
// is on the allow-list, naming the rule a refused capability breaks.
func CheckCapability(name string) (string, error) {
	normalized := NormalizeCapability(name)
	if refusal, ok := CapabilityRefusals[normalized]; ok {
		return "", errors.New("capabilities: " + normalized + " is not allowed: " + refusal)
	}
	if !IsAllowedCapability(normalized) {
		return "", errors.New("capabilities: unknown capability " + normalized +
			" (allowed: " + strings.Join(AllowedCapabilities, ", ") + ")")
	}
	return normalized, nil
}
