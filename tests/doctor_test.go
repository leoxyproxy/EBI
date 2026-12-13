//go:build linux

package tests

import (
	"bytes"
	"context"
	"ebi/internal/features"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func doctor(t *testing.T, extra ...string) (features.Report, int, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ebi-data")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	os.Chmod(dir, 0o777)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append([]string{"doctor", "--json", "--data-dir", filepath.Join(dir, "data")}, extra...)
	cmd := exec.CommandContext(ctx, binPath, args...)
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000}}
		os.Chown(dir, 1000, 1000)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	var rep features.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("doctor --json is not valid JSON: %v\n%s", err, out.String())
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "data")); len(entries) != 0 {
		t.Errorf("probes left files in the data dir: %v", entries)
	}
	return rep, code, errOut.String()
}

// doctor must account for every feature: nothing skipped, nothing unexplained.
func TestDoctorReportsEveryFeature(t *testing.T) {
	rep, code, _ := doctor(t)
	if len(rep.Features) != len(features.All) {
		t.Fatalf("got %d features, want %d", len(rep.Features), len(features.All))
	}
	for i, f := range rep.Features {
		if f.Name != features.All[i] {
			t.Errorf("order: %s at %d, want %s", f.Name, i, features.All[i])
		}
		switch f.State {
		case features.Supported:
		case features.Unsupported, features.Unknown:
			if f.Reason == "" {
				t.Errorf("%s is %s without a reason", f.Name, f.State)
			}
		default:
			t.Errorf("%s has invalid state %q", f.Name, f.State)
		}
	}
	if rep.Environment.Kernel == "" || rep.Environment.DataDirFS == "" {
		t.Errorf("environment incomplete: %+v", rep.Environment)
	}
	wantCode := 0
	if !rep.RequiredOK() {
		wantCode = 1
	}
	if code != wantCode {
		t.Errorf("exit %d, want %d (required ok = %v)", code, wantCode, rep.RequiredOK())
	}
}

// run and doctor must agree: if doctor says the required set works, run works.
func TestDoctorAgreesWithRun(t *testing.T) {
	rep, _, _ := doctor(t)
	_, errOut, code := run(nil, "true")
	if rep.RequiredOK() && code != 0 {
		t.Fatalf("doctor says OK but run failed: code=%d %s", code, errOut)
	}
	if !rep.RequiredOK() && (code != 125 || !strings.Contains(errOut, "required kernel features are unavailable")) {
		t.Fatalf("doctor says missing but run: code=%d %s", code, errOut)
	}
}

func TestProbeCannotBeRunDirectly(t *testing.T) {
	out, err := exec.Command(binPath, "probe", "noop").CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 125 || !strings.Contains(string(out), "internal") {
		t.Fatalf("err=%v out=%q", err, out)
	}
}

func TestDoctorProbesVethForReal(t *testing.T) {
	rep, _, _ := doctor(t)
	r, ok := rep.Get("veth_host_link")
	if !ok || r.State == "unknown" {
		t.Fatalf("veth_host_link must be probed, not left unknown: %+v", r)
	}
	if r.State == "unsupported" && (r.Reason == "" || r.Remediation == "") {
		t.Fatalf("unsupported without reason or fix: %+v", r)
	}
	// doctor runs as an unprivileged user, which cannot create veth pairs in the host namespace.
	if r.State != "unsupported" || !strings.Contains(r.Remediation, "--allow-root") {
		t.Fatalf("rootless doctor must report veth as unsupported with the --allow-root remedy: %+v", r)
	}
}
