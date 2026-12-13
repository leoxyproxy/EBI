//go:build linux

package filesystem

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// StageError names the setup stage that failed, for the status protocol.
type StageError struct {
	Stage string
	Err   error
}

func (e *StageError) Error() string { return e.Err.Error() }
func (e *StageError) Unwrap() error { return e.Err }

func stage(name string, err error) error {
	if err == nil {
		return nil
	}
	return &StageError{Stage: name, Err: err}
}

// Config describes the container filesystem to build.
type Config struct {
	Rootfs string // read-only lower layer
	Layout Layout // writable upper layer, overlay work dir and mount point
}

// devices bind-mounted from the host. A user namespace cannot mknod, so the
// standard nodes are bound from the host's /dev into a fresh tmpfs.
var devices = []string{"null", "zero", "full", "random", "urandom"}

// Setup runs inside the container's mount namespace (as PID 1 of the new PID
// namespace) and ends with the container's root filesystem as "/" and the
// host filesystem unreachable. Order matters: /proc and /dev are mounted
// before pivot_root because the kernel only allows an unprivileged procfs
// mount while an existing, fully visible procfs exists in the namespace.
func Setup(c Config) error {
	m := c.Layout.Merged
	if err := stage("rootfs-overlay", mountOverlay(c)); err != nil {
		return err
	}
	if err := stage("rootfs-dev", setupDev(m)); err != nil {
		return err
	}
	if err := stage("rootfs-proc", mountProc(m)); err != nil {
		return err
	}
	return stage("rootfs-pivot", pivotRoot(m))
}

// mountOverlay mounts lowerdir=rootfs (never written), upperdir and workdir
// on the layout's merged directory.
func mountOverlay(c Config) error {
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", c.Rootfs, c.Layout.Upper, c.Layout.Work)
	// Mounts from a user namespace need user.overlay.* xattrs (userxattr,
	// kernel 5.11+). EINVAL means the option itself is unknown: retry without.
	err := syscall.Mount("overlay", c.Layout.Merged, "overlay", 0, opts+",userxattr")
	if errors.Is(err, syscall.EINVAL) {
		err = syscall.Mount("overlay", c.Layout.Merged, "overlay", 0, opts)
	}
	if err != nil {
		return fmt.Errorf("mount overlay (lower %s): %w", c.Rootfs, err)
	}
	return nil
}

func setupDev(merged string) error {
	dev := filepath.Join(merged, "dev")
	if err := os.MkdirAll(dev, 0o755); err != nil {
		return err
	}
	if err := syscall.Mount("tmpfs", dev, "tmpfs", syscall.MS_NOSUID|syscall.MS_STRICTATIME, "mode=755,size=65536k"); err != nil {
		return fmt.Errorf("mount tmpfs on /dev: %w", err)
	}
	for _, n := range devices {
		dst := filepath.Join(dev, n)
		if err := os.WriteFile(dst, nil, 0o666); err != nil {
			return err
		}
		if err := syscall.Mount("/dev/"+n, dst, "", syscall.MS_BIND, ""); err != nil {
			return fmt.Errorf("bind /dev/%s: %w", n, err)
		}
	}
	for link, target := range map[string]string{
		"fd": "/proc/self/fd", "stdin": "/proc/self/fd/0", "stdout": "/proc/self/fd/1", "stderr": "/proc/self/fd/2",
	} {
		if err := os.Symlink(target, filepath.Join(dev, link)); err != nil {
			return err
		}
	}
	shm := filepath.Join(dev, "shm")
	if err := os.Mkdir(shm, 0o1777); err != nil {
		return err
	}
	if err := syscall.Mount("shm", shm, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, "mode=1777,size=65536k"); err != nil {
		return fmt.Errorf("mount tmpfs on /dev/shm: %w", err)
	}
	return nil
}

func mountProc(merged string) error {
	p := filepath.Join(merged, "proc")
	if err := os.MkdirAll(p, 0o555); err != nil {
		return err
	}
	if err := syscall.Mount("proc", p, "proc", syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount proc: %w", err)
	}
	return nil
}

// pivotRoot makes merged the root and detaches the old root so no path to the
// host filesystem remains. pivot_root(".", ".") stacks the old root under the
// new one, which avoids creating a put_old directory in the rootfs.
func pivotRoot(merged string) error {
	if err := syscall.Chdir(merged); err != nil {
		return err
	}
	if err := syscall.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := syscall.Unmount(".", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("detach old root: %w", err)
	}
	return syscall.Chdir("/")
}
