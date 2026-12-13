// Integration tests for Phase 5: the management API driving real containers
// through `ebi call`, `ebi bridge` and the monitor processes.
//go:build linux

package tests

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ebi/internal/api"
	"ebi/internal/container"
)

type apiFix struct {
	t      *testing.T
	sock   string
	data   string
	rootfs string
}

func newAPI(t *testing.T) *apiFix {
	t.Helper()
	rf := rootfs(t)
	base, err := os.MkdirTemp("", "ebi-api")
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(base, 0o777)
	if os.Geteuid() == 0 {
		os.Chown(base, 1000, 1000)
	}
	f := &apiFix{t: t, sock: filepath.Join(base, "run", "api.sock"), data: filepath.Join(base, "data"), rootfs: rf}
	t.Cleanup(func() {
		// Stop everything this test left running, then the server.
		var list []container.Info
		if f.call("containers.list", nil, &list) == nil {
			for _, c := range list {
				f.call("containers.delete", map[string]any{"id": c.ID, "force": true}, nil)
			}
		}
		var info map[string]any
		if f.call("runtime.info", nil, &info) == nil {
			if pid, ok := info["pid"].(float64); ok {
				syscall.Kill(int(pid), syscall.SIGTERM)
			}
		}
		time.Sleep(200 * time.Millisecond)
		exec.Command("chmod", "-R", "u+rwx", base).Run()
		os.RemoveAll(base)
	})
	return f
}

func (f *apiFix) cmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binPath, args...)
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000}}
	}
	return cmd
}

// call runs `ebi call` (as the unprivileged test user) and decodes the result.
func (f *apiFix) call(method string, params, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	args := []string{"call", "--socket", f.sock, "--data-dir", f.data, method}
	if params != nil {
		b, _ := json.Marshal(params)
		args = append(args, string(b))
	}
	cmd := f.cmd(ctx, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return errors.New(strings.TrimSpace(stderr.String()))
	}
	if out != nil {
		return json.Unmarshal([]byte(stdout.String()), out)
	}
	return nil
}

func (f *apiFix) must(method string, params, out any) {
	f.t.Helper()
	if err := f.call(method, params, out); err != nil {
		f.t.Fatalf("%s: %v", method, err)
	}
}

func (f *apiFix) create(name string, command ...string) container.Info {
	f.t.Helper()
	var info container.Info
	f.must("containers.create", map[string]any{"name": name, "rootfs": f.rootfs, "command": command, "network": "none"}, &info)
	return info
}

func (f *apiFix) inspect(ref string) container.Detail {
	f.t.Helper()
	var d container.Detail
	f.must("containers.inspect", map[string]string{"id": ref}, &d)
	return d
}

func (f *apiFix) logs(ref string) []string {
	f.t.Helper()
	var p container.LogPage
	f.must("containers.logs", map[string]any{"id": ref}, &p)
	var out []string
	for _, e := range p.Entries {
		out = append(out, e.Stream+": "+e.Message)
	}
	return out
}

func eventually(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestAPIContainerLifecycle(t *testing.T) {
	f := newAPI(t)
	c := f.create("life", "sh", "-c", "echo hello; echo problem >&2; echo data > /written; sleep 60")
	if c.Status != "created" || c.Name != "life" {
		t.Fatalf("%+v", c)
	}
	var started container.Info
	f.must("containers.start", map[string]string{"id": "life"}, &started)
	if started.Status != "running" || started.StartedAt == nil {
		t.Fatalf("%+v", started)
	}
	eventually(t, 10*time.Second, "container output", func() bool {
		return strings.Contains(strings.Join(f.logs("life"), "\n"), "err: problem")
	})
	logs := f.logs("life")
	if !contains(logs, "out: hello") || !contains(logs, "err: problem") {
		t.Fatalf("stdout and stderr must both be captured and tagged: %v", logs)
	}

	d := f.inspect("life")
	if d.Status != "running" || d.State.MonitorPID == 0 || d.State.InitPID == 0 {
		t.Fatalf("%+v", d.State)
	}
	var cmds []string
	for _, p := range d.Processes {
		cmds = append(cmds, p.Command)
	}
	if len(cmds) < 2 || !strings.HasPrefix(cmds[0], "ebi-init") || !strings.Contains(strings.Join(cmds, "\n"), "sleep 60") {
		t.Fatalf("process list: %v", cmds)
	}
	eventually(t, 5*time.Second, "writable layer to show the file", func() bool {
		return f.inspect("life").Filesystem.WritableFiles >= 1
	})
	if d.Filesystem.Rootfs == "" || d.Network.Mode != "none" || d.Config.Hostname != "life" {
		t.Fatalf("%+v", d)
	}

	var st container.StatsResult
	f.must("containers.stats", map[string]string{"id": "life"}, &st)
	if !st.Available && st.Reason == "" {
		t.Fatalf("unavailable stats must say why: %+v", st)
	}
	if st.Available && st.Stats.PidsCurrent < 1 {
		t.Fatalf("real stats expected: %+v", st.Stats)
	}

	var stopped container.Info
	f.must("containers.stop", map[string]any{"id": "life", "timeout_seconds": 5}, &stopped)
	if stopped.Status != "exited" || stopped.ExitCode == nil || *stopped.ExitCode != 143 {
		t.Fatalf("stopped container: %+v", stopped)
	}
	if !contains(f.logs("life"), "err: [ebi] exited with code 143") {
		t.Fatalf("log must record the exit: %v", f.logs("life"))
	}
	var list []container.Info
	f.must("containers.list", nil, &list)
	if len(list) != 1 || list[0].Status != "exited" {
		t.Fatalf("%+v", list)
	}
	f.must("containers.delete", map[string]string{"id": "life"}, nil)
	f.must("containers.list", nil, &list)
	if len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	if left := containersIn(f.data); len(left) != 0 {
		t.Fatalf("directories left behind: %v", left)
	}
}

func contains(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

func TestContainersSurviveServerRestart(t *testing.T) {
	f := newAPI(t)
	f.create("survivor", "sleep", "60")
	f.must("containers.start", map[string]string{"id": "survivor"}, nil)
	var info map[string]any
	f.must("runtime.info", nil, &info)
	oldPID := int(info["pid"].(float64))
	syscall.Kill(oldPID, syscall.SIGTERM)
	eventually(t, 5*time.Second, "the server to exit", func() bool { return syscall.Kill(oldPID, 0) != nil })

	// A new server is started on demand and finds the container still running.
	if d := f.inspect("survivor"); d.Status != "running" {
		t.Fatalf("container did not survive the server: %+v", d.Info)
	}
	f.must("runtime.info", nil, &info)
	if int(info["pid"].(float64)) == oldPID {
		t.Fatal("expected a new server process")
	}
	f.must("containers.stop", map[string]any{"id": "survivor", "timeout_seconds": 5}, nil)
}

func TestExitedContainerKeepsCodeAndLogs(t *testing.T) {
	f := newAPI(t)
	f.create("short", "sh", "-c", "echo hi; exit 3")
	f.must("containers.start", map[string]string{"id": "short"}, nil)
	eventually(t, 10*time.Second, "exit", func() bool { return f.inspect("short").Status == "exited" })
	d := f.inspect("short")
	if d.ExitCode == nil || *d.ExitCode != 3 || d.FinishedAt == nil || d.Error != "" {
		t.Fatalf("%+v", d.Info)
	}
	if !contains(f.logs("short"), "out: hi") {
		t.Fatalf("%v", f.logs("short"))
	}
}

func TestRestartKeepsTheWritableLayer(t *testing.T) {
	f := newAPI(t)
	f.create("persist", "sh", "-c", "echo run >> /count; cat /count")
	for i := 1; i <= 2; i++ {
		f.must("containers.start", map[string]string{"id": "persist"}, nil)
		eventually(t, 10*time.Second, "exit", func() bool { return f.inspect("persist").Status == "exited" })
	}
	n := 0
	for _, l := range f.logs("persist") {
		if l == "out: run" {
			n++
		}
	}
	if n != 3 { // first start prints 1 line, second prints 2
		t.Fatalf("the second run must see the first run's file (want 3 'run' lines in total, got %d): %v", n, f.logs("persist"))
	}
}

func TestStartFailureIsReportedWithoutExitCode(t *testing.T) {
	f := newAPI(t)
	var c container.Info
	f.must("containers.create", map[string]any{"name": "nobridge", "rootfs": f.rootfs, "command": []string{"true"}, "network": "bridge"}, &c)
	err := f.call("containers.start", map[string]string{"id": "nobridge"}, nil)
	if err == nil || !strings.Contains(err.Error(), "unavailable") || !strings.Contains(err.Error(), "veth_host_link") {
		t.Fatalf("start must fail with the feature report, got %v", err)
	}
	d := f.inspect("nobridge")
	if d.Status != "exited" || d.ExitCode != nil || d.Error == "" {
		t.Fatalf("a failed start has an error and no exit code: %+v", d.Info)
	}
	if !strings.Contains(strings.Join(f.logs("nobridge"), "\n"), "[ebi]") {
		t.Fatalf("the failure must be in the log: %v", f.logs("nobridge"))
	}
	// It can still be deleted.
	f.must("containers.delete", map[string]string{"id": "nobridge"}, nil)
}

func TestStopEscalatesAgainstStubbornContainer(t *testing.T) {
	f := newAPI(t)
	f.create("stubborn", "sh", "-c", "trap '' TERM; echo ready; while :; do sleep 1; done")
	f.must("containers.start", map[string]string{"id": "stubborn"}, nil)
	eventually(t, 10*time.Second, "ready", func() bool { return contains(f.logs("stubborn"), "out: ready") })
	start := time.Now()
	var info container.Info
	f.must("containers.stop", map[string]any{"id": "stubborn", "timeout_seconds": 1}, &info)
	if info.Status != "exited" || info.ExitCode == nil || *info.ExitCode != 137 || time.Since(start) > 15*time.Second {
		t.Fatalf("after %v: %+v", time.Since(start), info)
	}
}

func TestDeleteRunningNeedsForce(t *testing.T) {
	f := newAPI(t)
	f.create("busy", "sleep", "60")
	f.must("containers.start", map[string]string{"id": "busy"}, nil)
	if err := f.call("containers.delete", map[string]string{"id": "busy"}, nil); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("%v", err)
	}
	if err := f.call("containers.start", map[string]string{"id": "busy"}, nil); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("%v", err)
	}
	f.must("containers.delete", map[string]any{"id": "busy", "force": true}, nil)
	if left := containersIn(f.data); len(left) != 0 {
		t.Fatalf("%v", left)
	}
}

func TestLiveLogFollowing(t *testing.T) {
	f := newAPI(t)
	f.create("ticker", "sh", "-c", "i=0; while [ $i -lt 8 ]; do echo tick $i; i=$((i+1)); sleep 0.25; done")
	f.must("containers.start", map[string]string{"id": "ticker"}, nil)
	var offset int64
	var seen []string
	eventually(t, 15*time.Second, "all ticks via incremental polling", func() bool {
		var p container.LogPage
		f.must("containers.logs", map[string]any{"id": "ticker", "offset": offset}, &p)
		for _, e := range p.Entries {
			seen = append(seen, e.Message)
		}
		offset = p.NextOffset
		return contains(seen, "tick 7")
	})
	count := 0
	for _, s := range seen {
		if strings.HasPrefix(s, "tick") {
			count++
		}
	}
	if count != 8 {
		t.Fatalf("incremental reads must not lose or repeat lines: %v", seen)
	}
}

func TestManyContainersViaAPI(t *testing.T) {
	f := newAPI(t)
	const n = 5
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("many%d", i)
			if err := f.call("containers.create", map[string]any{"name": name, "rootfs": f.rootfs, "command": []string{"sleep", "60"}}, nil); err != nil {
				errs <- err
				return
			}
			errs <- f.call("containers.start", map[string]string{"id": name}, nil)
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	var list []container.Info
	f.must("containers.list", nil, &list)
	running := 0
	for _, c := range list {
		if c.Status == "running" {
			running++
		}
	}
	if len(list) != n || running != n {
		t.Fatalf("%d containers, %d running", len(list), running)
	}
}

func TestAPIValidationErrors(t *testing.T) {
	f := newAPI(t)
	cases := []struct {
		method string
		params any
		want   string
	}{
		{"containers.create", map[string]any{"rootfs": "/", "command": []string{"x"}}, "invalid_argument"},
		{"containers.create", map[string]any{"rootfs": f.rootfs}, "command is required"},
		{"containers.create", map[string]any{"rootfs": f.rootfs, "command": []string{"x"}, "surprise": 1}, "unknown field"},
		{"containers.start", map[string]string{"id": "ghost"}, "not_found"},
		{"containers.logs", map[string]any{"id": "ghost"}, "not_found"},
		{"containers.stop", map[string]any{"id": "x", "timeout_seconds": -1}, "timeout_seconds"},
		{"nosuch.method", nil, "method_not_found"},
		{"runtime.info", map[string]any{"x": 1}, "no parameters"},
	}
	for _, c := range cases {
		if err := f.call(c.method, c.params, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want error containing %q, got %v", c.method, c.want, err)
		}
	}
}

func TestSocketIsPrivateAndPeerCredentialsAreChecked(t *testing.T) {
	f := newAPI(t)
	f.must("runtime.info", nil, nil) // starts the server
	st, err := os.Stat(f.sock)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", st, err)
	}
	dst, _ := os.Stat(filepath.Dir(f.sock))
	if dst.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode: %v", dst.Mode().Perm())
	}
	if os.Geteuid() == 0 {
		// Root can open any socket, but the server must still refuse a peer
		// whose uid differs from its own.
		if _, err := api.Dial(f.sock); err == nil {
			t.Fatal("the server accepted a connection from another uid")
		}
	}
}

// The Windows app talks to `ebi bridge` through wsl.exe's stdio. Exercise the
// real binary the way Electron will.
func TestBridgeSpeaksTheProtocolOverStdio(t *testing.T) {
	f := newAPI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := f.cmd(ctx, "bridge", "--socket", f.sock, "--data-dir", f.data)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	line, err := r.ReadString('\n')
	var hello api.Hello
	if err != nil || json.Unmarshal([]byte(line), &hello) != nil || hello.Hello != api.Magic || hello.Protocol != api.Protocol {
		t.Fatalf("hello: %q %v", line, err)
	}
	// Two requests in flight at once, answered by id.
	io.WriteString(stdin, `{"id":1,"method":"runtime.info"}`+"\n"+`{"id":"two","method":"containers.list"}`+"\n")
	got := map[string]json.RawMessage{}
	for i := 0; i < 2; i++ {
		l, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var resp struct {
			ID    json.RawMessage `json:"id"`
			Error *api.Error      `json:"error"`
		}
		json.Unmarshal([]byte(l), &resp)
		if resp.Error != nil {
			t.Fatalf("%v", resp.Error)
		}
		got[string(resp.ID)] = json.RawMessage(l)
	}
	if got["1"] == nil || got[`"two"`] == nil {
		t.Fatalf("responses by id: %v", got)
	}
	// Closing stdin (the Windows app going away) ends the bridge.
	stdin.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("bridge did not exit after stdin closed")
	}
}

func TestRuntimeFeaturesMethod(t *testing.T) {
	f := newAPI(t)
	var rep struct {
		Environment map[string]any   `json:"environment"`
		Features    []map[string]any `json:"features"`
	}
	f.must("runtime.features", nil, &rep)
	if len(rep.Features) < 10 || rep.Environment["kernel"] == "" {
		t.Fatalf("%+v", rep)
	}
}

var _ = net.Dial
