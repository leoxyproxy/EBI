//go:build linux

// Package namespaces holds the Linux namespace configuration and the
// in-namespace setup steps used by EBI.
package namespaces

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// CloneFlags are the namespaces created for every container in Phase 1.
// They are applied in a single clone so the re-exec'd child is PID 1 of the
// new PID namespace and already owns the new UTS and mount namespaces.
const CloneFlags = syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNS

const userNSHint = "check user.max_user_namespaces, kernel.unprivileged_userns_clone (Debian/Ubuntu), " +
	"kernel.apparmor_restrict_unprivileged_userns (Ubuntu 23.10+) and CONFIG_USER_NS; " +
	"EBI never falls back to running without a user namespace"

// UserNSError reports that user namespaces are unavailable.
type UserNSError struct {
	Reason string
}

func (e *UserNSError) Error() string {
	return "user namespaces are not available: " + e.Reason + " (" + userNSHint + ")"
}

// SysProcAttr returns the clone flags and single-ID UID/GID mappings that map
// container root (0) to the invoking user. A single mapping is the only kind
// an unprivileged process may write itself, and setgroups is denied, which Go
// does automatically when GidMappingsEnableSetgroups is false.
func SysProcAttr(uid, gid int) *syscall.SysProcAttr {
	return SysProcAttrFlags(CloneFlags, uid, gid)
}

// SysProcAttrFlags is SysProcAttr with a caller-chosen set of clone flags.
// CLONE_NEWUSER must be included by the caller.
func SysProcAttrFlags(flags uintptr, uid, gid int) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Cloneflags:                 flags,
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: uid, Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: gid, Size: 1}},
		GidMappingsEnableSetgroups: false,
	}
}

// ClassifyCloneError turns the errno of a failed clone with CLONE_NEWUSER into
// a UserNSError. Other errors are returned unchanged.
func ClassifyCloneError(err error) error {
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.ENOSPC, syscall.EINVAL} {
		if errors.Is(err, e) {
			return &UserNSError{Reason: "clone failed: " + err.Error()}
		}
	}
	return err
}

// SetupHint returns extra guidance for a permission error in an in-namespace
// setup stage, or "" when there is none.
func SetupHint(sysctlRoot, stage string, errno syscall.Errno) string {
	if errno != syscall.EPERM {
		return ""
	}
	if v, ok := ReadSysctl(sysctlRoot, "kernel/apparmor_restrict_unprivileged_userns"); ok && v == 1 {
		return "; kernel.apparmor_restrict_unprivileged_userns=1 strips capabilities in the user namespace unless an AppArmor profile allows this binary"
	}
	if stage == "mount-proc" {
		return "; the kernel refuses a fresh /proc mount in a user namespace when the existing /proc has masked or over-mounted paths (running inside another container?)"
	}
	return ""
}

// ReadSysctl reads an integer sysctl below root (normally /proc/sys), e.g.
// "user/max_user_namespaces". Unreadable or unparsable values are reported as
// absent: sysctls only enrich messages and must never block on an odd environment.
func ReadSysctl(root, rel string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return v, true
}

// ValidateHostname checks a container hostname (RFC 1123 labels, max 64 bytes,
// the Linux limit for sethostname).
func ValidateHostname(h string) error {
	if len(h) == 0 || len(h) > 64 {
		return fmt.Errorf("invalid hostname %q: length must be 1-64", h)
	}
	for i, r := range h {
		alnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if alnum {
			continue
		}
		if (r == '-' || r == '.') && i != 0 && i != len(h)-1 {
			continue
		}
		return fmt.Errorf("invalid hostname %q: only letters, digits, '-' and '.' are allowed, not at the ends", h)
	}
	return nil
}
