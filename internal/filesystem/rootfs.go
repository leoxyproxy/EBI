//go:build linux

package filesystem

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// overlayUnsafe are the characters that cannot appear in overlayfs mount
// option paths.
const overlayUnsafe = ",:\\"

// ValidateDataDir checks the data directory path (it is embedded in overlay
// mount options) and returns its resolved absolute path. The directory is
// created if missing.
func ValidateDataDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("create data directory: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(real, overlayUnsafe) {
		return "", fmt.Errorf("data directory %q contains a character overlayfs options cannot express (',' ':' or '\\')", real)
	}
	return real, nil
}

// ValidateRootfs checks a user-supplied root filesystem path and returns its
// resolved absolute path. It refuses the host root, anything that is not a
// directory, paths overlayfs cannot express, and any overlap with the data
// directory (the writable layers live there).
func ValidateRootfs(dataDir, rootfs string) (string, error) {
	if rootfs == "" {
		return "", errors.New("rootfs path is empty")
	}
	abs, err := filepath.Abs(rootfs)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("rootfs %q: %w", rootfs, err)
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("rootfs %q: %w", rootfs, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("rootfs %q is not a directory", rootfs)
	}
	if real == "/" {
		return "", errors.New("refusing to use the host root filesystem as a container rootfs")
	}
	if strings.ContainsAny(real, overlayUnsafe) {
		return "", fmt.Errorf("rootfs %q contains a character overlayfs options cannot express (',' ':' or '\\')", real)
	}
	if within(real, dataDir) || within(dataDir, real) {
		return "", fmt.Errorf("rootfs %q and the data directory %q must not overlap", real, dataDir)
	}
	return real, nil
}

// within reports whether child is parent or lies below it.
func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
