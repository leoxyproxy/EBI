//go:build linux

package tests

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	rootfsOnce sync.Once
	rootfsPath string
	rootfsSkip string
)

// rootfs returns a busybox root filesystem (EBI_TEST_ROOTFS, or built with
// scripts/mkrootfs.sh from a static busybox), or skips the test.
func rootfs(t *testing.T) string {
	t.Helper()
	needUserNS(t)
	rootfsOnce.Do(func() {
		if p := os.Getenv("EBI_TEST_ROOTFS"); p != "" {
			rootfsPath = p
			return
		}
		dir, err := os.MkdirTemp("", "ebi-rootfs")
		if err != nil {
			rootfsSkip = err.Error()
			return
		}
		os.Chmod(dir, 0o755)
		out, err := exec.Command("sh", "../scripts/mkrootfs.sh", dir).CombinedOutput()
		if err != nil {
			rootfsSkip = "cannot build a rootfs (install busybox-static): " + strings.TrimSpace(string(out))
			return
		}
		exec.Command("chmod", "-R", "a+rX", dir).Run()
		rootfsPath = dir
	})
	if rootfsSkip != "" {
		t.Skip(rootfsSkip)
	}
	return rootfsPath
}

// dataDir makes a data directory the rootless test user can write.
func dataDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ebi-data")
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(d, 0o777)
	if os.Geteuid() == 0 {
		os.Chown(d, 1000, 1000)
	}
	t.Cleanup(func() { exec.Command("chmod", "-R", "u+rwx", d).Run(); os.RemoveAll(d) })
	return d
}

func containersIn(d string) []string {
	entries, _ := os.ReadDir(filepath.Join(d, "containers"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// snapshot lists every path in a tree with size and mtime.
func snapshot(t *testing.T, root string) string {
	var lines []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if info, e := d.Info(); e == nil {
			lines = append(lines, fmt.Sprintf("%s %d %d", p, info.Size(), info.ModTime().UnixNano()))
		}
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func runRootfs(t *testing.T, extra []string, argv ...string) (string, string, int, string) {
	t.Helper()
	rf, dd := rootfs(t), dataDir(t)
	flags := append([]string{"--rootfs", rf, "--data-dir", dd}, extra...)
	out, errOut, code := run(flags, argv...)
	return out, errOut, code, dd
}

func TestRootfsRunsOnOverlayAndHidesHost(t *testing.T) {
	marker := filepath.Join(os.TempDir(), fmt.Sprintf("ebi-host-secret-%d", os.Getpid()))
	os.WriteFile(marker, []byte("secret"), 0o644)
	defer os.Remove(marker)

	out, errOut, code, _ := runRootfs(t, nil, "sh", "-c", `
echo "root=$(grep ' / ' /proc/self/mountinfo | grep -o ' - [a-z]* ' | tr -d ' -')"
echo "host_file=$(cat `+marker+` 2>&1 | head -c 0; [ -e `+marker+` ] && echo visible || echo hidden)"
echo "mounts=$(cut -d' ' -f5 /proc/self/mountinfo | sort | tr '\n' ' ')"
echo "uid=$(id -u) ppid=$PPID"
ls /`)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"root=overlay", "host_file=hidden", "uid=0 ppid=1", "bin"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	allowed := map[string]bool{"/": true, "/dev": true, "/dev/null": true, "/dev/zero": true, "/dev/full": true,
		"/dev/random": true, "/dev/urandom": true, "/dev/shm": true, "/proc": true}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "mounts=") {
			for _, m := range strings.Fields(strings.TrimPrefix(line, "mounts=")) {
				if !allowed[m] {
					t.Errorf("unexpected mount %q inside the container", m)
				}
			}
		}
	}
}

func TestWritesGoToUpperLayerAndLowerStaysUntouched(t *testing.T) {
	rf := rootfs(t)
	before := snapshot(t, rf)
	out, errOut, code, dd := runRootfs(t, nil, "sh", "-c", "echo data > /newfile; mkdir /newdir; echo x > /bin/changed; rm /etc/passwd; cat /newfile; ls /etc")
	if code != 0 || !strings.Contains(out, "data") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if after := snapshot(t, rf); after != before {
		t.Fatalf("the read-only lower layer changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if left := containersIn(dd); len(left) != 0 {
		t.Fatalf("container directories left behind: %v", left)
	}
}

func TestNoMountsLeakToHost(t *testing.T) {
	_, _, code, dd := runRootfs(t, nil, "true")
	if code != 0 {
		t.Fatal("run failed")
	}
	mi, _ := os.ReadFile("/proc/self/mountinfo")
	if strings.Contains(string(mi), dd) {
		t.Fatalf("a mount below the data dir leaked to the host:\n%s", mi)
	}
}

func TestRootfsGetsCleanEnvironment(t *testing.T) {
	t.Setenv("EBI_TEST_HOST_SECRET", "leak")
	out, errOut, code, _ := runRootfs(t, []string{"-e", "FOO=bar", "--hostname", "boxy"}, "env")
	if code != 0 {
		t.Fatalf("code=%d %s", code, errOut)
	}
	if strings.Contains(out, "EBI_TEST_HOST_SECRET") {
		t.Fatalf("host environment leaked:\n%s", out)
	}
	for _, want := range []string{"FOO=bar", "HOSTNAME=boxy", "HOME=/root", "PATH="} {
		if !strings.Contains(out, want) {
			t.Errorf("environment lacks %s:\n%s", want, out)
		}
	}
}

func TestStandardDevices(t *testing.T) {
	out, errOut, code, _ := runRootfs(t, nil, "sh", "-c", "echo x > /dev/null; head -c 5 /dev/zero | wc -c; head -c 4 /dev/urandom | wc -c; readlink /dev/stdout")
	if code != 0 || strings.Fields(out)[0] != "5" || strings.Fields(out)[1] != "4" || !strings.Contains(out, "/proc/self/fd/1") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestUnsafeRootfsRejected(t *testing.T) {
	needUserNS(t)
	dd := dataDir(t)
	for name, path := range map[string]string{"host root": "/", "missing": "/nonexistent/rootfs", "file": "/etc/passwd"} {
		_, errOut, code := run([]string{"--rootfs", path, "--data-dir", dd}, "true")
		if code != 125 || !strings.Contains(errOut, "rootfs") {
			t.Errorf("%s: code=%d err=%q", name, code, errOut)
		}
	}
	rf := rootfs(t)
	_, errOut, code := run([]string{"--rootfs", rf, "--data-dir", rf}, "true") // data dir overlapping the rootfs
	if code != 125 || !strings.Contains(errOut, "overlap") {
		t.Errorf("overlap: code=%d err=%q", code, errOut)
	}
}

func TestRootfsCommandNotFoundInsideContainer(t *testing.T) {
	// /usr/bin/sleep exists on the host but not in the rootfs: the lookup must
	// happen inside the container's root.
	_, errOut, code, _ := runRootfs(t, nil, "definitely-not-in-rootfs")
	if code != 127 || !strings.Contains(errOut, "workload-lookup") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if _, err := os.Stat("/etc/os-release"); err == nil {
		_, _, code, _ = runRootfs(t, nil, "cat", "/etc/os-release")
		if code == 0 {
			t.Fatal("host /etc/os-release is visible inside the container")
		}
	}
}

func TestStaleContainerDirectoriesPrunedByNextRun(t *testing.T) {
	rf, dd := rootfs(t), dataDir(t)
	// A run killed with SIGKILL cannot clean up after itself.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := command(ctx, []string{"--rootfs", rf, "--data-dir", dd}, "sh", "-c", "echo ready; exec sleep 60")
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	stdout.Read(buf)
	if got := containersIn(dd); len(got) != 1 {
		t.Fatalf("expected one live container directory, got %v", got)
	}
	cmd.Process.Kill()
	cmd.Wait()
	time.Sleep(300 * time.Millisecond) // lifeline kills the container
	if got := containersIn(dd); len(got) != 1 {
		t.Fatalf("a killed run should leave its directory for pruning, got %v", got)
	}
	if _, _, code := run([]string{"--rootfs", rf, "--data-dir", dd}, "true"); code != 0 {
		t.Fatal("next run failed")
	}
	if got := containersIn(dd); len(got) != 0 {
		t.Fatalf("stale directory not pruned: %v", got)
	}
}

func TestConcurrentContainersDoNotInterfere(t *testing.T) {
	rf, dd := rootfs(t), dataDir(t)
	const n = 8
	var wg sync.WaitGroup
	results := make([]string, n)
	codes := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out, _, code := run([]string{"--rootfs", rf, "--data-dir", dd, "--hostname", fmt.Sprintf("c%d", i)},
				"sh", "-c", fmt.Sprintf("echo %d > /id; sleep 0.3; cat /id; hostname", i))
			results[i], codes[i] = strings.Join(strings.Fields(out), " "), code
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if codes[i] != 0 || results[i] != fmt.Sprintf("%d c%d", i, i) {
			t.Errorf("container %d: code=%d out=%q (writable layers or hostnames mixed up)", i, codes[i], results[i])
		}
	}
	if left := containersIn(dd); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}
