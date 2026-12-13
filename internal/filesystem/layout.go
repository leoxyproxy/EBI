//go:build linux

// Package filesystem implements container root filesystems: validation of the
// user-supplied rootfs, the per-container OverlayFS layout (read-only lower
// layer plus a writable upper layer), mounting, pivot_root and cleanup.
package filesystem

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const containersDir = "containers"

// Layout is the on-host directory structure of one container:
//
//	<data>/containers/<id>/{upper,work,merged,lock}
//
// upper and work back the writable layer, merged is the overlay mount point,
// and lock is held (flock) for as long as the owning `ebi run` is alive, so
// directories left behind by a killed run can be recognised and pruned.
type Layout struct {
	ID       string
	Dir      string
	Upper    string
	Work     string
	Merged   string
	LockFile string
}

// NewLayout returns the layout paths for an id without touching the disk.
func NewLayout(dataDir, id string) Layout {
	d := filepath.Join(dataDir, containersDir, id)
	return Layout{
		ID: id, Dir: d,
		Upper:    filepath.Join(d, "upper"),
		Work:     filepath.Join(d, "work"),
		Merged:   filepath.Join(d, "merged"),
		LockFile: filepath.Join(d, "lock"),
	}
}

// LayoutAt returns the layout for an existing container directory.
func LayoutAt(dir string) Layout {
	return Layout{
		ID: filepath.Base(dir), Dir: dir,
		Upper:    filepath.Join(dir, "upper"),
		Work:     filepath.Join(dir, "work"),
		Merged:   filepath.Join(dir, "merged"),
		LockFile: filepath.Join(dir, "lock"),
	}
}

// NewID returns a random 12-hex-digit container id.
func NewID() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Create allocates a new container directory and returns it with its lock
// held. Call Remove to release the lock and delete the directory.
func Create(dataDir string) (Layout, *os.File, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, containersDir), 0o700); err != nil {
		return Layout{}, nil, fmt.Errorf("create data directory: %w", err)
	}
	for attempt := 0; attempt < 5; attempt++ {
		id, err := NewID()
		if err != nil {
			return Layout{}, nil, err
		}
		l := NewLayout(dataDir, id)
		if err := os.Mkdir(l.Dir, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return Layout{}, nil, fmt.Errorf("create container directory: %w", err)
		}
		lock, err := lockFile(l.LockFile)
		if err != nil {
			os.RemoveAll(l.Dir)
			return Layout{}, nil, fmt.Errorf("lock container directory: %w", err)
		}
		for _, d := range []string{l.Upper, l.Work, l.Merged} {
			if err := os.Mkdir(d, 0o700); err != nil {
				l.Remove(lock)
				return Layout{}, nil, fmt.Errorf("create %s: %w", d, err)
			}
		}
		return l, lock, nil
	}
	return Layout{}, nil, errors.New("could not allocate a unique container id")
}

// ConfigFile marks a managed (API-created) container directory. Prune never
// removes such directories: only an explicit delete does.
const ConfigFile = "config.json"

// CreateManaged allocates the directory of a persistent container. No lock is
// held: the container's monitor takes it while the container runs.
func CreateManaged(dataDir string) (Layout, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, containersDir), 0o700); err != nil {
		return Layout{}, fmt.Errorf("create data directory: %w", err)
	}
	for attempt := 0; attempt < 5; attempt++ {
		id, err := NewID()
		if err != nil {
			return Layout{}, err
		}
		l := NewLayout(dataDir, id)
		if err := os.Mkdir(l.Dir, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return Layout{}, fmt.Errorf("create container directory: %w", err)
		}
		for _, d := range []string{l.Upper, l.Work, l.Merged} {
			if err := os.Mkdir(d, 0o700); err != nil {
				removeAll(l.Dir)
				return Layout{}, fmt.Errorf("create %s: %w", d, err)
			}
		}
		return l, nil
	}
	return Layout{}, errors.New("could not allocate a unique container id")
}

// LockExisting takes the exclusive lock of an existing container directory
// without blocking; it fails with EWOULDBLOCK while the container runs.
func LockExisting(l Layout) (*os.File, error) { return lockFile(l.LockFile) }

func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Remove deletes the container directory (including the writable layer) and
// releases the lock. The overlay mount itself lives only inside the
// container's mount namespace and is already gone when the container exits.
func (l Layout) Remove(lock *os.File) error {
	err := removeAll(l.Dir)
	if lock != nil {
		lock.Close()
	}
	return err
}

// IsLive reports whether a running `ebi run` holds the container's lock.
func IsLive(dataDir, id string) bool {
	f, err := os.OpenFile(NewLayout(dataDir, id).LockFile, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	return false // acquired: nobody holds it
}

// Prune removes container directories whose owner is gone (for example after
// a SIGKILL of `ebi run`) and returns their ids.
func Prune(dataDir string) ([]string, error) {
	root := filepath.Join(dataDir, containersDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		l := NewLayout(dataDir, e.Name())
		if _, err := os.Stat(filepath.Join(l.Dir, ConfigFile)); err == nil {
			continue // managed container
		}
		f, err := os.OpenFile(l.LockFile, os.O_RDWR, 0)
		if errors.Is(err, fs.ErrNotExist) {
			// A creator that has not taken its lock yet, or one that died
			// before doing so: only remove old directories.
			if info, ierr := e.Info(); ierr == nil && time.Since(info.ModTime()) > time.Minute {
				if removeAll(l.Dir) == nil {
					removed = append(removed, e.Name())
				}
			}
			continue
		}
		if err != nil {
			continue
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			if removeAll(l.Dir) == nil {
				removed = append(removed, e.Name())
			}
		}
		f.Close()
	}
	return removed, nil
}

// removeAll deletes a tree whose directories may have been created by the
// workload without owner write or search permission.
func removeAll(dir string) error {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}
