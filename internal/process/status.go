//go:build linux

// Package process implements the in-namespace init supervisor and the
// protocol it uses to report to the parent.
package process

import "syscall"

// Exit codes follow the Docker convention. Whether a failure came from the
// runtime or the workload is decided by the status message, not the code,
// because a workload may legitimately exit with 125-127.
const (
	ExitRuntimeFailure = 125
	ExitCannotInvoke   = 126
	ExitNotFound       = 127
)

// File descriptors inherited by init (os/exec ExtraFiles start at 3).
const (
	StatusFD   = 3 // init -> parent: one JSON line
	LifelineFD = 4 // parent holds the write end; EOF means the parent died
)

// InitEnv marks a legitimate re-exec of the init stage.
const InitEnv = "EBI_INIT"

// Stages reported on the status pipe.
const (
	StageRunning       = "running"
	StageHostname      = "hostname"
	StageMountPrivate  = "mount-private"
	StageMountProc     = "mount-proc"
	StageWorkloadFind  = "workload-lookup"
	StageWorkloadStart = "workload-exec"
)

// Status is the single message init sends to the parent.
type Status struct {
	Stage   string `json:"stage"`
	PID     int    `json:"pid,omitempty"`
	Errno   int    `json:"errno,omitempty"`
	Message string `json:"message,omitempty"`
}

// IsError reports whether the status describes a setup failure.
func (s Status) IsError() bool { return s.Stage != StageRunning }

// ExitCode maps a wait status to a shell-style exit code.
func ExitCode(ws syscall.WaitStatus) int {
	switch {
	case ws.Exited():
		return ws.ExitStatus()
	case ws.Signaled():
		return 128 + int(ws.Signal())
	default:
		return 255
	}
}
