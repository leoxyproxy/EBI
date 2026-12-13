//go:build linux

package container

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"ebi/internal/cgroups"
	"ebi/internal/filesystem"
	"ebi/internal/runtime"
)

func runMonitor(_ context.Context, m *Manager, id string) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(os.Stderr, "ebi monitor: "+format+"\n", a...)
		return 125
	}
	if !idRE.MatchString(id) {
		return fail("invalid container id")
	}
	cfg, err := m.loadConfig(id)
	if err != nil {
		return fail("load config: %v", err)
	}
	l := m.layout(id)
	lock, err := filesystem.LockExisting(l)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return fail("container %s is already running", cfg.Name)
		}
		return fail("lock: %v", err)
	}
	defer lock.Close()

	now := time.Now().UTC()
	state := State{Status: StatusStarting, MonitorPID: os.Getpid(), StartedAt: &now}
	m.saveState(id, state)

	log, err := newLogFile(m.logPath(id))
	if err != nil {
		state.Status, state.Error = StatusExited, "open log: "+err.Error()
		m.saveState(id, state)
		return 0
	}
	defer log.Close()
	log.system(fmt.Sprintf("[ebi] starting %s", cfg.Name))

	started := false
	opts := runtime.Options{
		Hostname: cfg.Hostname, Command: cfg.Command, Env: cfg.Env, AllowRoot: m.AllowRoot,
		DataDir: m.DataDir, Rootfs: cfg.Rootfs, Network: cfg.Network, Ports: cfg.Ports,
		Limits: cgroups.Limits{CPUs: cfg.CPUs, MemoryBytes: cfg.MemoryBytes, Pids: cfg.PidsLimit},
		Managed: &runtime.Managed{
			Layout: l, Lock: lock,
			Stdout: log.stream("out"), Stderr: log.stream("err"),
			BestEffortStats: true,
			OnRunning: func(r runtime.Running) {
				started = true
				state.Status, state.InitPID, state.IP, state.Cgroup, state.StatsNote = StatusRunning, r.InitPID, r.IP, r.CgroupDir, r.StatsNote
				m.saveState(id, state)
				log.system("[ebi] running")
			},
			OnFinished: func(s *cgroups.Stats) { state.FinalStats = s },
		},
	}
	code, runErr := runtime.Run(opts)
	log.flush()

	done := time.Now().UTC()
	state.Status, state.FinishedAt = StatusExited, &done
	state.InitPID = 0
	if runErr != nil {
		state.Error = runErr.Error()
		log.system("[ebi] " + firstLineOf(runErr.Error()))
		if !started { // setup failed before the workload ran: there is no exit code
			m.saveState(id, state)
			return 0
		}
	}
	state.ExitCode = &code
	m.saveState(id, state)
	log.system(fmt.Sprintf("[ebi] exited with code %d", code))
	return 0
}

func firstLineOf(s string) string {
	for i, c := range s {
		if c == '\n' {
			return s[:i]
		}
	}
	return s
}
