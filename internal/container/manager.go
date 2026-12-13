//go:build linux

package container

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ebi/internal/cgroups"
	"ebi/internal/filesystem"
	"ebi/internal/namespaces"
	"ebi/internal/network"
)

const (
	maxArgs     = 256
	maxArgLen   = 4096
	startWait   = 30 * time.Second
	defaultStop = 10 * time.Second
)

func validateStrings(what string, v []string, max int) error {
	if len(v) > max {
		return errf(CodeInvalid, "too many %s (max %d)", what, max)
	}
	for _, s := range v {
		if len(s) > maxArgLen || strings.ContainsRune(s, 0) {
			return errf(CodeInvalid, "%s entry is too long or contains a NUL byte", what)
		}
	}
	return nil
}

// Create validates a request and stores a new container in state "created".
func (m *Manager) Create(req CreateRequest) (Info, error) {
	dataDir, err := filesystem.ValidateDataDir(m.DataDir)
	if err != nil {
		return Info{}, errf(CodeInternal, "%v", err)
	}
	m.DataDir = dataDir

	if req.Name != "" && !nameRE.MatchString(req.Name) {
		return Info{}, errf(CodeInvalid, "invalid name %q (letters, digits, '_', '.', '-'; max 63; must start with a letter or digit)", req.Name)
	}
	if len(req.Command) == 0 || req.Command[0] == "" {
		return Info{}, errf(CodeInvalid, "command is required")
	}
	if err := validateStrings("command", req.Command, maxArgs); err != nil {
		return Info{}, err
	}
	if err := validateStrings("env", req.Env, maxArgs); err != nil {
		return Info{}, err
	}
	for _, kv := range req.Env {
		if !strings.Contains(kv, "=") || strings.HasPrefix(kv, "=") {
			return Info{}, errf(CodeInvalid, "invalid env entry %q (want KEY=VALUE)", kv)
		}
	}
	if req.Rootfs == "" {
		return Info{}, errf(CodeInvalid, "rootfs is required: containers created through the API always run on an isolated root filesystem")
	}
	rootfs, err := filesystem.ValidateRootfs(dataDir, req.Rootfs)
	if err != nil {
		return Info{}, errf(CodeInvalid, "%v", err)
	}
	limits := cgroups.Limits{CPUs: req.CPUs, Pids: req.PidsLimit}
	if req.Memory != "" {
		if limits.MemoryBytes, err = cgroups.ParseMemory(req.Memory); err != nil {
			return Info{}, errf(CodeInvalid, "%v", err)
		}
	}
	if err := limits.Validate(); err != nil {
		return Info{}, errf(CodeInvalid, "%v", err)
	}
	netMode := req.Network
	if netMode == "" {
		netMode = "none"
	}
	if netMode != "host" && netMode != "none" && netMode != "bridge" {
		return Info{}, errf(CodeInvalid, "unknown network %q (host, none or bridge)", netMode)
	}
	if err := validateStrings("ports", req.Ports, 64); err != nil {
		return Info{}, err
	}
	for _, p := range req.Ports {
		if _, err := network.ParsePort(p); err != nil {
			return Info{}, errf(CodeInvalid, "%v", err)
		}
	}
	if len(req.Ports) > 0 && netMode == "host" {
		return Info{}, errf(CodeInvalid, "ports can only be published with network none or bridge")
	}

	lock, err := m.lockNames()
	if err != nil {
		return Info{}, errf(CodeInternal, "%v", err)
	}
	defer lock.Close()
	if req.Name != "" {
		list, _ := m.List()
		for _, i := range list {
			if i.Name == req.Name {
				return Info{}, errf(CodeConflict, "a container named %q already exists", req.Name)
			}
		}
	}
	l, err := filesystem.CreateManaged(dataDir)
	if err != nil {
		return Info{}, errf(CodeInternal, "%v", err)
	}
	name := req.Name
	if name == "" {
		name = "ebi-" + l.ID[:6]
	}
	hostname := req.Hostname
	if hostname == "" {
		hostname = strings.NewReplacer("_", "-", ".", "-").Replace(name)
		if len(hostname) > 63 {
			hostname = hostname[:63]
		}
		hostname = strings.Trim(hostname, "-")
	}
	if err := namespaces.ValidateHostname(hostname); err != nil {
		os.RemoveAll(l.Dir)
		return Info{}, errf(CodeInvalid, "%v", err)
	}
	cfg := Config{
		ID: l.ID, Name: name, Rootfs: rootfs, Command: req.Command, Env: req.Env, Hostname: hostname,
		CPUs: limits.CPUs, MemoryBytes: limits.MemoryBytes, PidsLimit: limits.Pids,
		Network: netMode, Ports: req.Ports, CreatedAt: time.Now().UTC(),
	}
	if err := m.saveState(cfg.ID, State{Status: StatusCreated}); err == nil {
		err = writeJSONAtomic(m.configPath(cfg.ID), cfg) // config last: its presence makes the container visible
		if err != nil {
			os.RemoveAll(l.Dir)
			return Info{}, errf(CodeInternal, "%v", err)
		}
	} else {
		os.RemoveAll(l.Dir)
		return Info{}, errf(CodeInternal, "%v", err)
	}
	return infoOf(cfg, State{Status: StatusCreated}), nil
}

// Start launches the container's monitor and waits until the workload runs or
// the start fails.
func (m *Manager) Start(ref string) (Info, error) {
	cfg, err := m.Resolve(ref)
	if err != nil {
		return Info{}, err
	}
	if m.live(cfg.ID) {
		return Info{}, errf(CodeConflict, "container %s is already running", cfg.Name)
	}
	if err := m.saveState(cfg.ID, State{Status: StatusStarting}); err != nil {
		return Info{}, errf(CodeInternal, "%v", err)
	}
	exe := m.SelfExe
	if exe == "" {
		exe = "/proc/self/exe"
	}
	args := []string{"monitor", "--data-dir", m.DataDir}
	if m.AllowRoot {
		args = append(args, "--allow-root")
	}
	args = append(args, cfg.ID)
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // detached: survives this server
	if err := cmd.Start(); err != nil {
		return Info{}, errf(CodeInternal, "start monitor: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	// result interprets a settled state: running is success, and so is an exit
	// with a code; an exit with an error and no code means the start failed.
	result := func(s State) (Info, error) {
		if s.Status == StatusExited && s.Error != "" && s.ExitCode == nil {
			return infoOf(cfg, s), errf(CodeUnavailable, "start failed: %s", s.Error)
		}
		return infoOf(cfg, s), nil
	}
	deadline := time.Now().Add(startWait)
	for time.Now().Before(deadline) {
		if s := m.loadState(cfg.ID); s.Status == StatusRunning || s.Status == StatusExited {
			return result(s)
		}
		select {
		case err := <-exited:
			// The monitor ended; whatever it wrote last is the answer.
			if s := m.loadState(cfg.ID); s.Status == StatusRunning || s.Status == StatusExited {
				return result(s)
			}
			return Info{}, errf(CodeInternal, "monitor exited before the container started (%v)", err)
		case <-time.After(40 * time.Millisecond):
		}
	}
	return infoOf(cfg, m.effective(cfg.ID)), errf(CodeUnavailable, "timed out waiting for the container to start")
}

// monitorPID returns the recorded monitor pid after checking that the process
// really is this container's monitor (the pid could have been reused).
func monitorPID(s State, id string) (int, bool) {
	if s.MonitorPID <= 0 {
		return 0, false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", s.MonitorPID))
	if err != nil {
		return 0, false
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	return s.MonitorPID, len(args) >= 3 && args[1] == "monitor" && args[len(args)-1] == id
}

// Stop asks the container to stop (SIGTERM to its init via the monitor) and
// escalates: after timeout a second SIGTERM makes the monitor kill it at once.
func (m *Manager) Stop(ref string, timeout time.Duration) (Info, error) {
	cfg, err := m.Resolve(ref)
	if err != nil {
		return Info{}, err
	}
	if timeout <= 0 {
		timeout = defaultStop
	}
	if !m.live(cfg.ID) {
		return infoOf(cfg, m.effective(cfg.ID)), nil
	}
	pid, ok := monitorPID(m.loadState(cfg.ID), cfg.ID)
	if !ok {
		return Info{}, errf(CodeInternal, "cannot identify the monitor of %s", cfg.Name)
	}
	syscall.Kill(pid, syscall.SIGTERM)
	if m.waitStopped(cfg.ID, timeout) {
		return infoOf(cfg, m.effective(cfg.ID)), nil
	}
	syscall.Kill(pid, syscall.SIGTERM) // second SIGTERM: kill immediately
	if m.waitStopped(cfg.ID, 5*time.Second) {
		return infoOf(cfg, m.effective(cfg.ID)), nil
	}
	syscall.Kill(pid, syscall.SIGKILL) // the lifeline then kills the container
	if m.waitStopped(cfg.ID, 3*time.Second) {
		return infoOf(cfg, m.effective(cfg.ID)), nil
	}
	return Info{}, errf(CodeInternal, "container %s did not stop", cfg.Name)
}

func (m *Manager) waitStopped(id string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !m.live(id) {
			return true
		}
		time.Sleep(30 * time.Millisecond)
	}
	return !m.live(id)
}

// Delete removes a stopped container (or, with force, stops it first).
func (m *Manager) Delete(ref string, force bool) error {
	cfg, err := m.Resolve(ref)
	if err != nil {
		return err
	}
	if m.live(cfg.ID) {
		if !force {
			return errf(CodeConflict, "container %s is running; stop it first or use force", cfg.Name)
		}
		if _, err := m.Stop(cfg.ID, 3*time.Second); err != nil {
			return err
		}
	}
	l := m.layout(cfg.ID)
	lock, err := filesystem.LockExisting(l)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errf(CodeConflict, "container %s is running", cfg.Name)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return errf(CodeInternal, "%v", err)
		}
	}
	// Remove the config first so the container disappears from lists at once.
	os.Remove(m.configPath(cfg.ID))
	if err := l.Remove(lock); err != nil {
		return errf(CodeInternal, "remove %s: %v", l.Dir, err)
	}
	return nil
}

// Inspect returns everything known about a container.
func (m *Manager) Inspect(ref string) (Detail, error) {
	cfg, err := m.Resolve(ref)
	if err != nil {
		return Detail{}, err
	}
	st := m.effective(cfg.ID)
	d := Detail{Info: infoOf(cfg, st), Config: cfg, State: st, Processes: []Process{}, StatsNote: st.StatsNote}
	if st.Status == StatusRunning && st.InitPID > 0 {
		d.Processes = Descendants(st.InitPID)
	}
	l := m.layout(cfg.ID)
	d.Filesystem = FilesystemInfo{Rootfs: cfg.Rootfs, Directory: l.Dir}
	d.Filesystem.WritableBytes, d.Filesystem.WritableFiles, d.Filesystem.WritableTrunc = scanDir(l.Upper)
	d.Network = NetworkInfo{Mode: cfg.Network, IP: st.IP, Ports: cfg.Ports}
	if cfg.Network == "bridge" {
		_, gw := network.Subnet()
		d.Network.Gateway = gw.String()
	}
	return d, nil
}

// scanDir sums regular file sizes below dir, giving up after a bounded amount
// of work so a huge writable layer cannot stall an inspect call.
func scanDir(dir string) (bytes, files int64, truncated bool) {
	deadline := time.Now().Add(1500 * time.Millisecond)
	const maxEntries = 200000
	var n int
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		n++
		if n > maxEntries || (n%1024 == 0 && time.Now().After(deadline)) {
			truncated = true
			return filepath.SkipAll
		}
		if d.Type().IsRegular() {
			if info, e := d.Info(); e == nil {
				bytes += info.Size()
				files++
			}
		}
		return nil
	})
	return
}

// Stats returns live cgroup statistics of a running container.
func (m *Manager) Stats(ref string) (StatsResult, error) {
	cfg, err := m.Resolve(ref)
	if err != nil {
		return StatsResult{}, err
	}
	res := StatsResult{Time: time.Now().UTC()}
	st := m.effective(cfg.ID)
	switch {
	case st.Status != StatusRunning:
		res.Reason = "the container is not running"
		if st.FinalStats != nil {
			res.Reason += "; the statistics below are its final values"
			res.Available, res.Stats = true, st.FinalStats
		}
	case st.Cgroup == "":
		res.Reason = st.StatsNote
		if res.Reason == "" {
			res.Reason = "this container does not run in a cgroup"
		}
	default:
		s := cgroups.ReadStats(st.Cgroup)
		res.Available, res.Stats = true, &s
	}
	return res, nil
}

// RunMonitor is the hidden `ebi monitor` entry point: it owns one running
// container for its whole life and records state and logs. It returns the
// process exit code.
func (m *Manager) RunMonitor(id string) int {
	return runMonitor(context.Background(), m, id)
}
