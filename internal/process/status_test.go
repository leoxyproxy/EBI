//go:build linux

package process

import (
	"syscall"
	"testing"
)

func TestExitCode(t *testing.T) {
	tests := []struct {
		ws   syscall.WaitStatus
		want int
	}{
		{syscall.WaitStatus(0), 0},
		{syscall.WaitStatus(7 << 8), 7},
		{syscall.WaitStatus(125 << 8), 125},
		{syscall.WaitStatus(syscall.SIGKILL), 137},
		{syscall.WaitStatus(syscall.SIGTERM), 143},
	}
	for _, tc := range tests {
		if got := ExitCode(tc.ws); got != tc.want {
			t.Errorf("ExitCode(%#x) = %d, want %d", uint32(tc.ws), got, tc.want)
		}
	}
}

func TestStatusIsError(t *testing.T) {
	if (Status{Stage: StageRunning}).IsError() {
		t.Error("running is not an error")
	}
	if !(Status{Stage: StageMountProc}).IsError() {
		t.Error("setup stages are errors")
	}
}

func TestRunInitRefusesDirectInvocation(t *testing.T) {
	// The test process is not PID 1, so init must refuse to run.
	if got := RunInit([]string{"--hostname", "x", "--", "true"}); got != ExitRuntimeFailure {
		t.Errorf("RunInit outside a PID namespace returned %d, want %d", got, ExitRuntimeFailure)
	}
}
