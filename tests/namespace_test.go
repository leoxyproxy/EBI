//go:build linux

package tests

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestHostnameIsolated(t *testing.T) {
	needUserNS(t)
	host, _ := os.Hostname()
	out, errOut, code := run([]string{"--hostname", "boxtest"}, "hostname")
	if code != 0 || strings.TrimSpace(out) != "boxtest" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if after, _ := os.Hostname(); after != host {
		t.Fatalf("host hostname changed from %q to %q", host, after)
	}
}

func TestUserNamespaceMapping(t *testing.T) {
	needUserNS(t)
	out, _, code := run(nil, "sh", "-c", "id -u; id -g; cat /proc/self/uid_map; cat /proc/self/gid_map; cat /proc/self/setgroups")
	if code != 0 {
		t.Fatalf("code=%d out=%q", code, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || lines[0] != "0" || lines[1] != "0" {
		t.Fatalf("container must see uid/gid 0: %q", out)
	}
	wantUID := strconv.Itoa(os.Geteuid())
	if os.Geteuid() == 0 {
		wantUID = "1000"
	}
	for _, l := range lines[2:4] {
		f := strings.Fields(l)
		if len(f) != 3 || f[0] != "0" || f[2] != "1" {
			t.Fatalf("want single-ID map, got %q", l)
		}
	}
	if f := strings.Fields(lines[2]); f[1] != wantUID {
		t.Fatalf("uid_map host id = %s, want %s", f[1], wantUID)
	}
	if lines[4] != "deny" {
		t.Fatalf("setgroups = %q, want deny", lines[4])
	}
}

func TestPIDNamespace(t *testing.T) {
	needUserNS(t)
	out, _, code := run(nil, "sh", "-c", `echo $PPID; head -c 8 /proc/1/cmdline`)
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	lines := strings.SplitN(strings.TrimSpace(out), "\n", 2)
	if lines[0] != "1" {
		t.Fatalf("workload parent must be PID 1, got %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "ebi-init") {
		t.Fatalf("PID 1 must be the init supervisor, got %q", lines[1])
	}
}

func TestInvalidHostnameRejected(t *testing.T) {
	needUserNS(t)
	_, errOut, code := run([]string{"--hostname", "bad host"}, "true")
	if code != 125 || !strings.Contains(errOut, "invalid hostname") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
}

func TestRootRefusedWithoutFlag(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs a root test runner")
	}
	var e bytes.Buffer
	cmd := exec.Command(binPath, "run", "--", "true")
	cmd.Stderr = &e
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 125 || !strings.Contains(e.String(), "--allow-root") {
		t.Fatalf("root must be refused with 125: err=%v stderr=%q", err, e.String())
	}
	out, err := exec.Command(binPath, "run", "--allow-root", "--", "id", "-u").Output()
	if err != nil || strings.TrimSpace(string(out)) != "0" {
		t.Fatalf("--allow-root run: out=%q err=%v", out, err)
	}
}

func TestInitCannotBeRunDirectly(t *testing.T) {
	out, err := exec.Command(binPath, "init", "--hostname", "x", "--", "true").CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 125 || !strings.Contains(string(out), "internal") {
		t.Fatalf("direct init must be refused: err=%v out=%q", err, out)
	}
}
