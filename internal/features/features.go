//go:build linux

// Package features detects, by attempting the real operation, which kernel
// features EBI can use in the current environment. Nothing is inferred from
// the environment's name (for example "WSL2"): the name only tailors the
// remediation text.
package features

import (
	"fmt"
	"strings"
)

// State is the outcome of a probe.
type State string

const (
	Supported   State = "supported"
	Unsupported State = "unsupported"
	// Unknown means the feature could not be evaluated, for example because a
	// prerequisite is missing or the probe is not implemented until a later
	// phase. It is always reported with a reason.
	Unknown State = "unknown"
)

// Feature names.
const (
	UserNamespace      = "user_namespace"
	PIDNamespace       = "pid_namespace"
	UTSNamespace       = "uts_namespace"
	MountNamespace     = "mount_namespace"
	ProcfsMount        = "procfs_mount"
	NetworkNamespace   = "network_namespace"
	OverlayFS          = "overlayfs"
	CgroupV2           = "cgroup_v2"
	CgroupV2Delegation = "cgroup_v2_delegation"
	Seccomp            = "seccomp"
	VethHostLink       = "veth_host_link"
)

// All lists every probe in report order.
var All = []string{
	UserNamespace, PIDNamespace, UTSNamespace, MountNamespace, ProcfsMount,
	OverlayFS, CgroupV2, CgroupV2Delegation, NetworkNamespace, VethHostLink, Seccomp,
}

// RunRequired is the set `ebi run` needs in Phase 1.
var RunRequired = []string{UserNamespace, PIDNamespace, UTSNamespace, MountNamespace, ProcfsMount}

// Result is the outcome for one feature.
type Result struct {
	Name        string `json:"name"`
	State       State  `json:"state"`
	Required    bool   `json:"required"`
	Reason      string `json:"reason,omitempty"`
	Errno       int    `json:"errno,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}

// Environment describes where the probes ran. It is informational.
type Environment struct {
	Kernel    string `json:"kernel"`
	WSL       bool   `json:"wsl"`
	EUID      int    `json:"euid"`
	DataDir   string `json:"data_dir"`
	DataDirFS string `json:"data_dir_fs"`
}

// Report is the full probe output (also the JSON schema of `doctor --json`).
type Report struct {
	Environment Environment `json:"environment"`
	Features    []Result    `json:"features"`
}

// Get returns the result for a feature.
func (r Report) Get(name string) (Result, bool) {
	for _, f := range r.Features {
		if f.Name == name {
			return f, true
		}
	}
	return Result{}, false
}

// Unavailable returns the required features that are not supported.
func (r Report) Unavailable() []Result {
	var out []Result
	for _, f := range r.Features {
		if f.Required && f.State != Supported {
			out = append(out, f)
		}
	}
	return out
}

// RequiredOK reports whether every required feature is supported.
func (r Report) RequiredOK() bool { return len(r.Unavailable()) == 0 }

// UnavailableError reports required features that are missing.
type UnavailableError struct{ Results []Result }

func (e *UnavailableError) Error() string {
	var b strings.Builder
	b.WriteString("required kernel features are unavailable:")
	for _, r := range e.Results {
		fmt.Fprintf(&b, "\n  %s (%s): %s", r.Name, r.State, r.Reason)
		if r.Remediation != "" {
			fmt.Fprintf(&b, "\n    fix: %s", r.Remediation)
		}
	}
	return b.String()
}

// Brief is a one-line summary for status notes.
func (e *UnavailableError) Brief() string {
	var parts []string
	for _, r := range e.Results {
		parts = append(parts, r.Name+": "+r.Reason)
	}
	return strings.Join(parts, "; ")
}

// Err returns an *UnavailableError if a required feature is not supported.
func (r Report) Err() error {
	if u := r.Unavailable(); len(u) > 0 {
		return &UnavailableError{Results: u}
	}
	return nil
}
