//go:build linux

// Package container manages persistent, API-created containers: their
// configuration and state on disk, their lifecycle (create, start, stop,
// delete), logs, statistics and inspection.
//
// Every running container is owned by its own monitor process (`ebi monitor`),
// started detached. The API server is therefore stateless and can restart (or
// exit when idle) without affecting running containers.
package container

import (
	"time"

	"ebi/internal/cgroups"
)

// Status values.
const (
	StatusCreated  = "created"
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusExited   = "exited"
)

// Error codes, mapped one-to-one to API error codes.
const (
	CodeInvalid     = "invalid_argument"
	CodeNotFound    = "not_found"
	CodeConflict    = "conflict"
	CodeUnavailable = "unavailable"
	CodeInternal    = "internal"
)

// Error is an error with an API code.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: sprintf(format, a...)}
}

// Config is the immutable configuration of a container.
type Config struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Rootfs      string    `json:"rootfs"`
	Command     []string  `json:"command"`
	Env         []string  `json:"env,omitempty"`
	Hostname    string    `json:"hostname"`
	CPUs        float64   `json:"cpus,omitempty"`
	MemoryBytes int64     `json:"memory_bytes,omitempty"`
	PidsLimit   int64     `json:"pids_limit,omitempty"`
	Network     string    `json:"network"`
	Ports       []string  `json:"ports,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// State is the mutable state, written by the monitor.
type State struct {
	Status     string         `json:"status"`
	MonitorPID int            `json:"monitor_pid,omitempty"`
	InitPID    int            `json:"init_pid,omitempty"`
	StartedAt  *time.Time     `json:"started_at,omitempty"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
	ExitCode   *int           `json:"exit_code,omitempty"`
	Error      string         `json:"error,omitempty"`
	Cgroup     string         `json:"cgroup,omitempty"`
	IP         string         `json:"ip,omitempty"`
	StatsNote  string         `json:"stats_note,omitempty"`
	FinalStats *cgroups.Stats `json:"final_stats,omitempty"`
}

// CreateRequest is the input of Create.
type CreateRequest struct {
	Name      string   `json:"name"`
	Rootfs    string   `json:"rootfs"`
	Command   []string `json:"command"`
	Env       []string `json:"env"`
	Hostname  string   `json:"hostname"`
	CPUs      float64  `json:"cpus"`
	Memory    string   `json:"memory"` // "128m", "1g", bytes
	PidsLimit int64    `json:"pids_limit"`
	Network   string   `json:"network"`
	Ports     []string `json:"ports"`
}

// Info is the summary shown in lists.
type Info struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Rootfs      string     `json:"rootfs"`
	Command     []string   `json:"command"`
	Network     string     `json:"network"`
	IP          string     `json:"ip,omitempty"`
	Ports       []string   `json:"ports,omitempty"`
	CPUs        float64    `json:"cpus,omitempty"`
	MemoryBytes int64      `json:"memory_bytes,omitempty"`
	PidsLimit   int64      `json:"pids_limit,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// Process is one process of a running container, as seen from the host.
type Process struct {
	PID     int    `json:"pid"`
	PPID    int    `json:"ppid"`
	State   string `json:"state"`
	Command string `json:"command"`
}

// FilesystemInfo describes the container's filesystem.
type FilesystemInfo struct {
	Rootfs        string `json:"rootfs"`
	Directory     string `json:"directory"`
	WritableBytes int64  `json:"writable_layer_bytes"`
	WritableFiles int64  `json:"writable_layer_files"`
	WritableTrunc bool   `json:"writable_layer_scan_truncated,omitempty"`
}

// NetworkInfo describes the container's network.
type NetworkInfo struct {
	Mode    string   `json:"mode"`
	IP      string   `json:"ip,omitempty"`
	Gateway string   `json:"gateway,omitempty"`
	Ports   []string `json:"ports,omitempty"`
}

// Detail is the full inspection result.
type Detail struct {
	Info
	Config     Config         `json:"config"`
	State      State          `json:"state"`
	Processes  []Process      `json:"processes"`
	Filesystem FilesystemInfo `json:"filesystem"`
	Network    NetworkInfo    `json:"network"`
	StatsNote  string         `json:"stats_note,omitempty"`
}

// LogEntry is one line of container output.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Stream  string    `json:"stream"` // "out" or "err"
	Message string    `json:"message"`
}

// LogPage is a page of log entries.
type LogPage struct {
	Entries    []LogEntry `json:"entries"`
	NextOffset int64      `json:"next_offset"`
	Size       int64      `json:"size"`
	Running    bool       `json:"running"`
}

// StatsResult is the answer to a statistics request.
type StatsResult struct {
	Available bool           `json:"available"`
	Reason    string         `json:"reason,omitempty"`
	Time      time.Time      `json:"time"`
	Stats     *cgroups.Stats `json:"stats,omitempty"`
}
