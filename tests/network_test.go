//go:build linux

package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestPublishNeedsIsolatedNetwork(t *testing.T) {
	needUserNS(t)
	_, errOut, code := run([]string{"-p", "8080:80"}, "true")
	if code != 125 || !strings.Contains(errOut, "--network") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	for _, p := range []string{"80", "8080:80/udp", "0:80", "x:y"} {
		_, errOut, code := run([]string{"--network", "none", "-p", p}, "true")
		if code != 125 || errOut == "" {
			t.Errorf("-p %s: code=%d err=%q", p, code, errOut)
		}
	}
	_, errOut, code = run([]string{"--network", "weird"}, "true")
	if code != 125 || !strings.Contains(errOut, "weird") {
		t.Errorf("unknown mode: code=%d err=%q", code, errOut)
	}
}

func TestNetworkNoneHasOnlyLoopbackAndCannotReachHost(t *testing.T) {
	hostLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hostLn.Close()
	go func() {
		for {
			c, err := hostLn.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := hostLn.Addr().(*net.TCPAddr).Port

	out, errOut, code, _ := runRootfs(t, []string{"--network", "none"}, "sh", "-c", fmt.Sprintf(
		`tail -n +3 /proc/net/dev | cut -d: -f1 | tr -d ' ' | tr '\n' ','; echo; nc -w 1 127.0.0.1 %d </dev/null >/dev/null 2>&1; echo "host_reachable_rc=$?"`, port))
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "lo,\n") || strings.Contains(out, "eth0") {
		t.Errorf("an isolated container must see only lo:\n%s", out)
	}
	if strings.Contains(out, "host_reachable_rc=0") {
		t.Errorf("the container reached a listener on the host's loopback:\n%s", out)
	}
	// Control: the same listener is reachable from the host namespace.
	if c, err := net.Dial("tcp", hostLn.Addr().String()); err != nil {
		t.Fatalf("control connection failed: %v", err)
	} else {
		c.Close()
	}
}

func TestPortForwardingWithoutPrivileges(t *testing.T) {
	port := freePort(t)
	rf, dd := rootfs(t), dataDir(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := command(ctx, []string{"--rootfs", rf, "--data-dir", dd, "--network", "none", "-p", fmt.Sprintf("127.0.0.1:%d:8080", port)},
		"sh", "-c", "echo hello-from-container | nc -l -p 8080")
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var got string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		c.SetDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		c.Close()
		if n > 0 {
			got = strings.TrimSpace(string(buf[:n]))
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got != "hello-from-container" {
		cmd.Process.Kill()
		t.Fatalf("host client got %q (stderr %q)", got, errOut.String())
	}
	if code, ok := waitExit(cmd, 5*time.Second); !ok || code != 0 {
		t.Fatalf("container did not exit cleanly: ok=%v code=%d %s", ok, code, errOut.String())
	}
	if left := containersIn(dd); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestPublishBindErrorStopsTheRun(t *testing.T) {
	busy, _ := net.Listen("tcp", "127.0.0.1:0")
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	start := time.Now()
	_, errOut, code, _ := runRootfs(t, []string{"--network", "none", "-p", fmt.Sprintf("127.0.0.1:%d:80", port)}, "sleep", "30")
	if code != 125 || !strings.Contains(errOut, "publish") || time.Since(start) > 10*time.Second {
		t.Fatalf("code=%d after %v err=%q", code, time.Since(start), errOut)
	}
}

func TestBridgeRefusedWithoutPrivileges(t *testing.T) {
	needUserNS(t)
	// run() executes ebi as an unprivileged user even under a root test runner.
	_, errOut, code := run([]string{"--data-dir", dataDir(t), "--network", "bridge"}, "true")
	if code != 125 || !strings.Contains(errOut, "veth_host_link") || !strings.Contains(errOut, "CAP_NET_ADMIN") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
}

// runRoot runs ebi as the (root) test runner itself with --allow-root.
func runRoot(t *testing.T, flags []string, argv ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append([]string{"run", "--allow-root"}, flags...)
	args = append(args, argv...)
	cmd := exec.CommandContext(ctx, binPath, args...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		code = -1
	}
	return o.String(), e.String(), code
}

func needBridge(t *testing.T) (rf string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("bridge networking needs a root test runner (CAP_NET_ADMIN)")
	}
	rf = rootfs(t)
	if _, errOut, code := runRoot(t, []string{"--network", "bridge", "--data-dir", t.TempDir()}, "true"); code != 0 {
		t.Skip("bridge networking unavailable here: " + strings.SplitN(strings.TrimSpace(errOut), "\n", 2)[0])
	}
	return rf
}

func ifaces() []string {
	entries, _ := os.ReadDir("/sys/class/net")
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestBridgeContainersCommunicate(t *testing.T) {
	rf := needBridge(t)
	dd := t.TempDir()
	flags := []string{"--rootfs", rf, "--data-dir", dd, "--network", "bridge"}
	type res struct {
		out, err string
		code     int
	}
	aDone := make(chan res, 1)
	go func() {
		o, e, c := runRoot(t, flags, "sh", "-c", "ip -4 addr show eth0 | grep -o 'inet [0-9./]*'; ip route; echo hello-from-A | nc -l -p 9000; sleep 1")
		aDone <- res{o, e, c}
	}()
	time.Sleep(1500 * time.Millisecond)
	out, errOut, code := runRoot(t, flags, "sh", "-c", "ip -4 addr show eth0 | grep -o 'inet [0-9./]*'; echo B_got=$(nc -w 3 10.88.0.2 9000); ping -c 1 -W 1 10.88.0.1 >/dev/null 2>&1 && echo gw_reachable")
	if code != 0 {
		t.Fatalf("B: code=%d %s", code, errOut)
	}
	for _, want := range []string{"inet 10.88.0.3/16", "B_got=hello-from-A", "gw_reachable"} {
		if !strings.Contains(out, want) {
			t.Errorf("B output lacks %q:\n%s", want, out)
		}
	}
	a := <-aDone
	if a.code != 0 || !strings.Contains(a.out, "inet 10.88.0.2/16") || !strings.Contains(a.out, "default via 10.88.0.1") {
		t.Errorf("A: code=%d out=%q err=%q", a.code, a.out, a.err)
	}
	// Cleanup: no veth, no bridge, no container directories.
	time.Sleep(300 * time.Millisecond)
	for _, n := range ifaces() {
		if n == "ebi0" || strings.HasPrefix(n, "ebv") {
			t.Errorf("interface %s left behind", n)
		}
	}
	if left := containersIn(dd); len(left) != 0 {
		t.Errorf("container dirs left behind: %v", left)
	}
}

func TestBridgePublishedPort(t *testing.T) {
	rf := needBridge(t)
	port := freePort(t)
	flags := []string{"--rootfs", rf, "--data-dir", t.TempDir(), "--network", "bridge", "-p", fmt.Sprintf("127.0.0.1:%d:9001", port)}
	done := make(chan string, 1)
	go func() {
		o, _, _ := runRoot(t, flags, "sh", "-c", "echo bridged | nc -l -p 9001")
		done <- o
	}()
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && got == ""; time.Sleep(150 * time.Millisecond) {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
			c.SetDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, 32)
			n, _ := c.Read(buf)
			got = strings.TrimSpace(string(buf[:n]))
			c.Close()
		}
	}
	<-done
	if got != "bridged" {
		t.Fatalf("got %q through the published port", got)
	}
}
