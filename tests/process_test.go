//go:build linux

package tests

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestExitCodePropagation(t *testing.T) {
	needUserNS(t)
	for _, tc := range []struct {
		name string
		argv []string
		want int
	}{
		{"zero", []string{"true"}, 0},
		{"plain", []string{"sh", "-c", "exit 7"}, 7},
		{"killed by signal", []string{"sh", "-c", "kill -9 $$"}, 137},
		{"not found", []string{"definitely-not-a-command"}, 127},
		{"not executable", []string{"/etc/passwd"}, 126},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, code := run(nil, tc.argv...); code != tc.want {
				t.Fatalf("exit %d, want %d", code, tc.want)
			}
		})
	}
}

func TestSetupErrorDistinguishedFromWorkloadExit(t *testing.T) {
	needUserNS(t)
	// A workload may exit 127; a runtime failure must be told apart by message.
	_, errOut, code := run(nil, "sh", "-c", "exit 127")
	if code != 127 || strings.Contains(errOut, "container setup failed") {
		t.Fatalf("workload exit 127 misreported: code=%d err=%q", code, errOut)
	}
	_, errOut, code = run(nil, "definitely-not-a-command")
	if code != 127 || !strings.Contains(errOut, `stage "workload-lookup"`) {
		t.Fatalf("lookup failure must name its stage: code=%d err=%q", code, errOut)
	}
}

// startReady starts a long-running workload and waits until it printed "ready".
func startReady(t *testing.T) (*exec.Cmd, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := command(ctx, nil, "sh", "-c", "echo ready; exec sleep 60")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		cancel()
		t.Fatalf("workload not ready: %q %v", line, err)
	}
	return cmd, cancel
}

func waitExit(cmd *exec.Cmd, d time.Duration) (int, bool) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), true
		}
		return 0, true
	case <-time.After(d):
		return 0, false
	}
}

func TestSIGTERMForwardedToWorkload(t *testing.T) {
	needUserNS(t)
	cmd, cancel := startReady(t)
	defer cancel()
	cmd.Process.Signal(syscall.SIGTERM)
	code, ok := waitExit(cmd, 5*time.Second)
	if !ok {
		t.Fatal("ebi did not exit after SIGTERM")
	}
	if code != 143 {
		t.Fatalf("exit %d, want 143 (workload killed by SIGTERM)", code)
	}
}

func TestSIGINTForwardedToWorkload(t *testing.T) {
	needUserNS(t)
	cmd, cancel := startReady(t)
	defer cancel()
	cmd.Process.Signal(syscall.SIGINT)
	code, ok := waitExit(cmd, 5*time.Second)
	if !ok || code != 130 {
		t.Fatalf("ok=%v exit=%d, want 130", ok, code)
	}
}

func TestSIGTERMEscalatesWhenWorkloadIgnoresIt(t *testing.T) {
	needUserNS(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := command(ctx, nil, "sh", "-c", "trap '' TERM; echo ready; while :; do sleep 1; done")
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(stdout).ReadString('\n')
	cmd.Process.Signal(syscall.SIGTERM)
	time.Sleep(300 * time.Millisecond)
	cmd.Process.Signal(syscall.SIGTERM) // second SIGTERM = SIGKILL
	code, ok := waitExit(cmd, 5*time.Second)
	if !ok || code != 137 {
		t.Fatalf("ok=%v exit=%d, want 137", ok, code)
	}
}

func TestOrphansReapedByInit(t *testing.T) {
	needUserNS(t)
	out, _, code := run(nil, "sh", "-c",
		`(sleep 0.2 &); sleep 1; grep -l "^[0-9]* ([^)]*) Z" /proc/[0-9]*/stat 2>/dev/null | wc -l`)
	if code != 0 || strings.TrimSpace(out) != "0" {
		t.Fatalf("zombies left in PID namespace: code=%d out=%q", code, out)
	}
}

func TestBackgroundChildrenKilledWhenWorkloadExits(t *testing.T) {
	needUserNS(t)
	start := time.Now()
	_, _, code := run(nil, "sh", "-c", "sleep 60 & exit 0")
	if code != 0 || time.Since(start) > 5*time.Second {
		t.Fatalf("code=%d elapsed=%v: run must end with the workload", code, time.Since(start))
	}
}

// procState returns the state letter of a host pid, or "" if it is gone.
func procState(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(b)
	return strings.Fields(s[strings.LastIndexByte(s, ')')+1:])[0]
}

func childrenOf(ppid int) []int {
	entries, _ := os.ReadDir("/proc")
	var kids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			continue
		}
		s := string(b)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if pp, _ := strconv.Atoi(f[1]); pp == ppid {
			kids = append(kids, pid)
		}
	}
	return kids
}

func TestParentDeathKillsContainer(t *testing.T) {
	needUserNS(t)
	cmd, cancel := startReady(t)
	defer cancel()
	inits := childrenOf(cmd.Process.Pid)
	if len(inits) != 1 {
		t.Fatalf("want exactly one init child, got %v", inits)
	}
	workloads := childrenOf(inits[0])
	if len(workloads) != 1 {
		t.Fatalf("want exactly one workload, got %v", workloads)
	}
	cmd.Process.Kill() // SIGKILL: no chance to clean up
	cmd.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a, b := procState(inits[0]), procState(workloads[0])
		if (a == "" || a == "Z") && (b == "" || b == "Z") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("container survived parent SIGKILL: init=%q workload=%q", procState(inits[0]), procState(workloads[0]))
}

func TestNoLeakedStatusDescriptorsInWorkload(t *testing.T) {
	needUserNS(t)
	out, _, code := run(nil, "sh", "-c", "ls /proc/self/fd")
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	// Expected: 0,1,2 plus ls's own directory handle (3). If init leaked the
	// status or lifeline pipe, ls's handle moves up and 4 or 5 appears.
	for _, f := range strings.Fields(out) {
		if n, _ := strconv.Atoi(f); n > 3 {
			t.Fatalf("workload inherited extra descriptors: %q", out)
		}
	}
}
