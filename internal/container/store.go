//go:build linux

package container

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"ebi/internal/filesystem"
)

func sprintf(f string, a ...any) string { return fmt.Sprintf(f, a...) }

var (
	idRE   = regexp.MustCompile(`^[0-9a-f]{12}$`)
	nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
)

// Manager manages the containers below one data directory.
type Manager struct {
	DataDir   string
	AllowRoot bool // pass --allow-root to monitors (the server runs as root)
	SelfExe   string
}

func (m *Manager) layout(id string) filesystem.Layout { return filesystem.NewLayout(m.DataDir, id) }

func (m *Manager) configPath(id string) string {
	return filepath.Join(m.layout(id).Dir, filesystem.ConfigFile)
}

func (m *Manager) statePath(id string) string { return filepath.Join(m.layout(id).Dir, "state.json") }
func (m *Manager) logPath(id string) string   { return filepath.Join(m.layout(id).Dir, "log") }

func (m *Manager) loadConfig(id string) (Config, error) {
	b, err := os.ReadFile(m.configPath(id))
	if err != nil {
		return Config{}, err
	}
	var c Config
	return c, json.Unmarshal(b, &c)
}

func (m *Manager) loadState(id string) State {
	b, err := os.ReadFile(m.statePath(id))
	if err != nil {
		return State{Status: StatusCreated}
	}
	var s State
	if json.Unmarshal(b, &s) != nil || s.Status == "" {
		return State{Status: StatusCreated}
	}
	return s
}

// saveState writes state.json atomically.
func (m *Manager) saveState(id string, s State) error {
	return writeJSONAtomic(m.statePath(id), s)
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// live reports whether the container's monitor holds its lock.
func (m *Manager) live(id string) bool { return filesystem.IsLive(m.DataDir, id) }

// effective returns the state as it truly is: a state file that claims the
// container runs while nobody holds its lock means the monitor died.
func (m *Manager) effective(id string) State {
	s := m.loadState(id)
	if (s.Status == StatusRunning || s.Status == StatusStarting) && !m.live(id) {
		s.Status = StatusExited
		if s.Error == "" {
			s.Error = "the container monitor exited unexpectedly"
		}
		if s.FinishedAt == nil {
			s.FinishedAt = s.StartedAt
		}
	}
	return s
}

func infoOf(c Config, s State) Info {
	return Info{
		ID: c.ID, Name: c.Name, Status: s.Status, Rootfs: c.Rootfs, Command: c.Command, Network: c.Network,
		IP: s.IP, Ports: c.Ports, CPUs: c.CPUs, MemoryBytes: c.MemoryBytes, PidsLimit: c.PidsLimit,
		CreatedAt: c.CreatedAt, StartedAt: s.StartedAt, FinishedAt: s.FinishedAt, ExitCode: s.ExitCode, Error: s.Error,
	}
}

// List returns all containers, oldest first.
func (m *Manager) List() ([]Info, error) {
	entries, err := os.ReadDir(filepath.Join(m.DataDir, "containers"))
	if errors.Is(err, fs.ErrNotExist) {
		return []Info{}, nil
	}
	if err != nil {
		return nil, errf(CodeInternal, "read containers: %v", err)
	}
	out := []Info{}
	for _, e := range entries {
		if !e.IsDir() || !idRE.MatchString(e.Name()) {
			continue
		}
		c, err := m.loadConfig(e.Name())
		if err != nil {
			continue // not a managed container (or one being created)
		}
		out = append(out, infoOf(c, m.effective(c.ID)))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// Resolve finds a container by full id, unique id prefix, or name.
func (m *Manager) Resolve(ref string) (Config, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Config{}, errf(CodeInvalid, "container reference is empty")
	}
	if idRE.MatchString(ref) {
		if c, err := m.loadConfig(ref); err == nil {
			return c, nil
		}
	}
	list, err := m.List()
	if err != nil {
		return Config{}, err
	}
	var hits []Info
	for _, i := range list {
		if i.Name == ref {
			return m.loadConfig(i.ID)
		}
		if len(ref) >= 4 && strings.HasPrefix(i.ID, ref) {
			hits = append(hits, i)
		}
	}
	switch len(hits) {
	case 0:
		return Config{}, errf(CodeNotFound, "no container %q", ref)
	case 1:
		return m.loadConfig(hits[0].ID)
	}
	return Config{}, errf(CodeInvalid, "container reference %q is ambiguous", ref)
}

func (m *Manager) lockNames() (*os.File, error) {
	if err := os.MkdirAll(m.DataDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(m.DataDir, "names.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
