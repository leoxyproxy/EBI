//go:build linux

package namespaces

import (
	"fmt"
	"syscall"
)

// SetHostname sets the hostname inside the new UTS namespace.
func SetHostname(name string) error {
	if err := syscall.Sethostname([]byte(name)); err != nil {
		return fmt.Errorf("sethostname: %w", err)
	}
	return nil
}

// MakeMountsPrivate stops mount events in this mount namespace from
// propagating to the host (systemd mounts / as shared).
func MakeMountsPrivate() error {
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("mount --make-rprivate /: %w", err)
	}
	return nil
}

// MountProc mounts a fresh procfs that reflects the new PID namespace.
func MountProc() error {
	flags := uintptr(syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC)
	if err := syscall.Mount("proc", "/proc", "proc", flags, "subset=pid"); err != nil {
		return fmt.Errorf("mount proc: %w", err)
	}
	return nil
}
