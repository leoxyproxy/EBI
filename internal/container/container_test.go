//go:build linux

package container

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ebi/internal/filesystem"
)

func newMgr(t *testing.T) (*Manager, string) {
	d := t.TempDir()
	rootfs := filepath.Join(t.TempDir(), "rootfs")
	os.MkdirAll(filepath.Join(rootfs, "bin"), 0o755)
	return &Manager{DataDir: d}, rootfs
}

func req(rootfs string) CreateRequest {
	return CreateRequest{Rootfs: rootfs, Command: []string{"sh", "-c", "true"}}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := err.(*Error)
	if !ok || e.Code != code {
		t.Fatalf("want error code %s, got %#v", code, err)
	}
}

func TestCreateValidation(t *testing.T) {
	m, rootfs := newMgr(t)
	bad := map[string]func(r *CreateRequest){
		"no command":       func(r *CreateRequest) { r.Command = nil },
		"empty command":    func(r *CreateRequest) { r.Command = []string{""} },
		"no rootfs":        func(r *CreateRequest) { r.Rootfs = "" },
		"host root":        func(r *CreateRequest) { r.Rootfs = "/" },
		"missing rootfs":   func(r *CreateRequest) { r.Rootfs = "/nonexistent/x" },
		"bad name":         func(r *CreateRequest) { r.Name = "bad name!" },
		"name starts dash": func(r *CreateRequest) { r.Name = "-x" },
		"long name":        func(r *CreateRequest) { r.Name = strings.Repeat("a", 64) },
		"bad env":          func(r *CreateRequest) { r.Env = []string{"NOEQUALS"} },
		"nul in arg":       func(r *CreateRequest) { r.Command = []string{"a\x00b"} },
		"bad memory":       func(r *CreateRequest) { r.Memory = "lots" },
		"tiny memory":      func(r *CreateRequest) { r.Memory = "10k" },
		"negative cpus":    func(r *CreateRequest) { r.CPUs = -1 },
		"negative pids":    func(r *CreateRequest) { r.PidsLimit = -1 },
		"bad network":      func(r *CreateRequest) { r.Network = "overlay" },
		"bad port":         func(r *CreateRequest) { r.Ports = []string{"80"} },
		"udp port":         func(r *CreateRequest) { r.Ports = []string{"8080:80/udp"} },
		"port on host net": func(r *CreateRequest) { r.Network = "host"; r.Ports = []string{"8080:80"} },
		"bad hostname":     func(r *CreateRequest) { r.Hostname = "bad host" },
		"too many args":    func(r *CreateRequest) { r.Command = make([]string, 300) },
	}
	for name, mut := range bad {
		t.Run(name, func(t *testing.T) {
			r := req(rootfs)
			mut(&r)
			_, err := m.Create(r)
			wantCode(t, err, CodeInvalid)
		})
	}
	if l, _ := m.List(); len(l) != 0 {
		t.Fatalf("failed creates must leave nothing behind: %v", l)
	}
	entries, _ := os.ReadDir(filepath.Join(m.DataDir, "containers"))
	if len(entries) != 0 {
		t.Fatalf("directories left behind: %v", entries)
	}
}

func TestCreateListResolveAndDefaults(t *testing.T) {
	m, rootfs := newMgr(t)
	a, err := m.Create(CreateRequest{Name: "web_1", Rootfs: rootfs, Command: []string{"x"}, Memory: "64m", CPUs: 0.5, PidsLimit: 10, Ports: []string{"8080:80"}, Network: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusCreated || a.Name != "web_1" || a.MemoryBytes != 64<<20 || len(a.ID) != 12 {
		t.Fatalf("%+v", a)
	}
	b, err := m.Create(req(rootfs))
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "ebi-"+b.ID[:6] || b.Network != "none" {
		t.Fatalf("defaults: %+v", b)
	}
	d, _ := m.Inspect(a.ID)
	if d.Config.Hostname != "web-1" {
		t.Fatalf("hostname derived from the name must be valid: %q", d.Config.Hostname)
	}
	_, err = m.Create(CreateRequest{Name: "web_1", Rootfs: rootfs, Command: []string{"x"}})
	wantCode(t, err, CodeConflict)

	list, _ := m.List()
	if len(list) != 2 || list[0].ID != a.ID {
		t.Fatalf("list order: %+v", list)
	}
	for _, ref := range []string{a.ID, "web_1", a.ID[:6]} {
		if c, err := m.Resolve(ref); err != nil || c.ID != a.ID {
			t.Errorf("Resolve(%q) = %v, %v", ref, c.ID, err)
		}
	}
	_, err = m.Resolve("zzz-none")
	wantCode(t, err, CodeNotFound)
	_, err = m.Resolve("")
	wantCode(t, err, CodeInvalid)
	_, err = m.Resolve("../../etc")
	wantCode(t, err, CodeNotFound)
}

func TestPruneNeverRemovesManagedContainers(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	removed, _ := filesystem.Prune(m.DataDir)
	if len(removed) != 0 {
		t.Fatalf("Prune removed a managed container: %v", removed)
	}
	if _, err := m.Resolve(c.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteRemovesEverything(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	os.WriteFile(filepath.Join(m.layout(c.ID).Upper, "f"), []byte("x"), 0o644)
	if err := m.Delete(c.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.layout(c.ID).Dir); !os.IsNotExist(err) {
		t.Fatal("directory must be gone")
	}
	wantCode(t, m.Delete(c.ID, false), CodeNotFound)
}

func TestDeadMonitorIsReportedAsExited(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	now := time.Now().UTC()
	m.saveState(c.ID, State{Status: StatusRunning, StartedAt: &now, MonitorPID: 999999})
	// Nobody holds the lock: the state file's claim cannot be believed.
	d, _ := m.Inspect(c.ID)
	if d.Status != StatusExited || !strings.Contains(d.Error, "unexpectedly") {
		t.Fatalf("%+v", d.Info)
	}
	// With the lock held (a live monitor) the state is trusted.
	lock, err := filesystem.LockExisting(m.layout(c.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if d, _ := m.Inspect(c.ID); d.Status != StatusRunning {
		t.Fatalf("live container reported %s", d.Status)
	}
	wantCode(t, m.Delete(c.ID, false), CodeConflict)
	st, _ := m.Stats(c.ID)
	if st.Available || st.Reason == "" {
		t.Fatalf("no cgroup recorded: stats must say why: %+v", st)
	}
}

func TestMonitorPIDIsVerified(t *testing.T) {
	if _, ok := monitorPID(State{MonitorPID: os.Getpid()}, "abc"); ok {
		t.Fatal("an unrelated process must not be accepted as the monitor")
	}
	if _, ok := monitorPID(State{}, "abc"); ok {
		t.Fatal("no pid")
	}
}

func TestStoppedContainerStatsUseFinalValues(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	m.saveState(c.ID, State{Status: StatusExited})
	if st, _ := m.Stats(c.ID); st.Available || !strings.Contains(st.Reason, "not running") {
		t.Fatalf("%+v", st)
	}
}

func appendLog(t *testing.T, m *Manager, id string, n int) *logFile {
	lf, err := newLogFile(m.logPath(id))
	if err != nil {
		t.Fatal(err)
	}
	w := lf.stream("out")
	for i := 0; i < n; i++ {
		fmt.Fprintf(w, "line %d\n", i)
	}
	return lf
}

func TestLogPagingAndTail(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	lf := appendLog(t, m, c.ID, 50)
	defer lf.Close()

	p, err := m.Logs(c.ID, 0, 0, 20)
	if err != nil || len(p.Entries) != 20 || p.Entries[0].Message != "line 0" || p.Entries[0].Stream != "out" {
		t.Fatalf("first page: %v %+v", err, p)
	}
	p2, _ := m.Logs(c.ID, p.NextOffset, 0, 100)
	if len(p2.Entries) != 30 || p2.Entries[0].Message != "line 20" {
		t.Fatalf("continuation: %d entries, first %q", len(p2.Entries), p2.Entries[0].Message)
	}
	// Following: nothing new, then new lines appear from the cursor.
	p3, _ := m.Logs(c.ID, p2.NextOffset, 0, 100)
	if len(p3.Entries) != 0 || p3.NextOffset != p2.NextOffset {
		t.Fatalf("no new data expected: %+v", p3)
	}
	fmt.Fprintf(lf.stream("err"), "late\n")
	lf.flush()
	p4, _ := m.Logs(c.ID, p3.NextOffset, 0, 100)
	if len(p4.Entries) != 1 || p4.Entries[0].Message != "late" || p4.Entries[0].Stream != "err" {
		t.Fatalf("%+v", p4)
	}
	tail, _ := m.Logs(c.ID, 0, 5, 0)
	if len(tail.Entries) != 5 || tail.Entries[0].Message != "line 46" || tail.Entries[4].Message != "late" {
		t.Fatalf("tail: %+v", tail.Entries)
	}
	_, err = m.Logs(c.ID, -1, 0, 0)
	wantCode(t, err, CodeInvalid)
}

func TestLogLeavesPartialLineForNextPage(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	f, _ := os.OpenFile(m.logPath(c.ID), os.O_CREATE|os.O_WRONLY, 0o600)
	f.WriteString(`{"t":"2026-01-01T00:00:00Z","s":"out","m":"whole"}` + "\n" + `{"t":"2026-01-01T00:00:00Z","s":"out","m":"par`)
	p, _ := m.Logs(c.ID, 0, 0, 0)
	if len(p.Entries) != 1 || p.Entries[0].Message != "whole" {
		t.Fatalf("%+v", p.Entries)
	}
	f.WriteString(`tial"}` + "\n")
	f.Close()
	p2, _ := m.Logs(c.ID, p.NextOffset, 0, 0)
	if len(p2.Entries) != 1 || p2.Entries[0].Message != "partial" {
		t.Fatalf("the half line must arrive intact later: %+v", p2.Entries)
	}
}

func TestLogCursorBeyondEndIsClamped(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	lf := appendLog(t, m, c.ID, 3)
	defer lf.Close()
	p, err := m.Logs(c.ID, 1<<40, 0, 0)
	if err != nil || len(p.Entries) != 0 || p.NextOffset != p.Size {
		t.Fatalf("%v %+v", err, p)
	}
}

func TestLineWriterSplitsAndFlushes(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	lf, _ := newLogFile(m.logPath(c.ID))
	w := lf.stream("out")
	w.Write([]byte("a\r\nb"))
	w.Write([]byte("c\n\nlast-no-newline"))
	lf.Close()
	p, _ := m.Logs(c.ID, 0, 0, 0)
	var got []string
	for _, e := range p.Entries {
		got = append(got, e.Message)
	}
	if strings.Join(got, "|") != "a|bc||last-no-newline" {
		t.Fatalf("%q", got)
	}
}

func TestLogSizeCap(t *testing.T) {
	m, rootfs := newMgr(t)
	c, _ := m.Create(req(rootfs))
	lf, _ := newLogFile(m.logPath(c.ID))
	defer lf.Close()
	lf.size = maxLogBytes - 100 // pretend the log is almost full
	w := lf.stream("out")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(w, "%s\n", strings.Repeat("x", 50))
	}
	lf.flush()
	p, _ := m.Logs(c.ID, 0, 0, 0)
	last := p.Entries[len(p.Entries)-1]
	if !strings.Contains(last.Message, "limit reached") || len(p.Entries) > 5 {
		t.Fatalf("log must stop with a marker: %d entries, last %q", len(p.Entries), last.Message)
	}
}

func TestDescendants(t *testing.T) {
	ps := Descendants(os.Getpid())
	if len(ps) == 0 || ps[0].PID != os.Getpid() || ps[0].Command == "" {
		t.Fatalf("%+v", ps)
	}
	if len(Descendants(1<<30)) != 0 {
		t.Fatal("unknown pid must give an empty list")
	}
}

func TestScanDirCountsAndBounds(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "a"), make([]byte, 100), 0o644)
	os.MkdirAll(filepath.Join(d, "s"), 0o755)
	os.WriteFile(filepath.Join(d, "s", "b"), make([]byte, 50), 0o644)
	b, f, trunc := scanDir(d)
	if b != 150 || f != 2 || trunc {
		t.Fatalf("%d %d %v", b, f, trunc)
	}
}
