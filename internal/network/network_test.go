//go:build linux

package network

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParsePort(t *testing.T) {
	ok := map[string]PortMapping{
		"8080:80":              {"127.0.0.1", 8080, 80},
		"8080:80/tcp":          {"127.0.0.1", 8080, 80},
		"0.0.0.0:8080:80":      {"0.0.0.0", 8080, 80},
		"10.1.2.3:1:65535/TCP": {"10.1.2.3", 1, 65535},
	}
	for in, want := range ok {
		if got, err := ParsePort(in); err != nil || got != want {
			t.Errorf("ParsePort(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	bad := map[string]string{
		"80":            "want [hostip:]",
		"1:2:3:4":       "want [hostip:]",
		"0:80":          "1-65535",
		"80:65536":      "1-65535",
		"x:80":          "1-65535",
		"8080:80/udp":   "not supported",
		"::1:8080:80":   "want [hostip:]",
		"localhost:1:2": "not an IPv4",
		"300.1.1.1:1:2": "not an IPv4",
	}
	for in, frag := range bad {
		if _, err := ParsePort(in); err == nil || !strings.Contains(err.Error(), frag) {
			t.Errorf("ParsePort(%q): want error containing %q, got %v", in, frag, err)
		}
	}
}

func TestNetlinkEncoding(t *testing.T) {
	m := &msg{}
	m.attrStr(3, "eth0") // 4-byte header + "eth0\0" = 9, padded to 12
	if len(m.b) != 12 || nl.Uint16(m.b) != 9 || nl.Uint16(m.b[2:]) != 3 || string(m.b[4:9]) != "eth0\x00" {
		t.Fatalf("attr: % x", m.b)
	}
	n := &msg{}
	n.nest(18, func() {
		n.attrStr(1, "veth")
		n.nest(2, func() { n.attrU32(7, 42) })
	})
	// outer: 4 + (4+5 padded to 12) + inner(4 + 8) = 4+12+12 = 28
	if len(n.b) != 28 || nl.Uint16(n.b) != 28 || nl.Uint16(n.b[2:]) != 18 {
		t.Fatalf("nest: len=%d outer=%d", len(n.b), nl.Uint16(n.b))
	}
	if nl.Uint16(n.b[16:]) != 12 || nl.Uint16(n.b[18:]) != 2 {
		t.Fatalf("inner nest header wrong: % x", n.b[16:20])
	}
	if nl.Uint32(n.b[24:]) != 42 {
		t.Fatalf("payload: % x", n.b[20:])
	}
	ifi := ifinfomsg(5, syscall.IFF_UP, syscall.IFF_UP)
	if len(ifi) != 16 || nl.Uint32(ifi[4:]) != 5 || nl.Uint32(ifi[8:]) != syscall.IFF_UP || nl.Uint32(ifi[12:]) != syscall.IFF_UP {
		t.Fatalf("ifinfomsg: % x", ifi)
	}
	ifa := ifaddrmsg(16, 3)
	if len(ifa) != 8 || ifa[0] != syscall.AF_INET || ifa[1] != 16 || nl.Uint32(ifa[4:]) != 3 {
		t.Fatalf("ifaddrmsg: % x", ifa)
	}
	rt := rtmsg()
	if len(rt) != 12 || rt[0] != syscall.AF_INET || rt[1] != 0 || rt[4] != syscall.RT_TABLE_MAIN || rt[7] != syscall.RTN_UNICAST {
		t.Fatalf("rtmsg: % x", rt)
	}
}

func TestHostVethNameFitsInterfaceLimit(t *testing.T) {
	if n := HostVethName("123409bb1c40"); len(n) > ifaceNameSize || !strings.HasPrefix(n, "ebv") {
		t.Fatalf("%q", n)
	}
}

func TestAllocate(t *testing.T) {
	data := t.TempDir()
	subnet, gw := Subnet()
	if gw.String() != "10.88.0.1" {
		t.Fatalf("gateway %v", gw)
	}
	for id, ip := range map[string]string{"a": "10.88.0.2", "b": "10.88.0.4"} {
		os.MkdirAll(filepath.Join(data, "containers", id), 0o700)
		os.WriteFile(filepath.Join(data, "containers", id, "ip"), []byte(ip+"\n"), 0o600)
	}
	dir := filepath.Join(data, "containers", "c")
	os.MkdirAll(dir, 0o700)
	ip, err := Allocate(data, dir, subnet, gw, nil)
	if err != nil || ip.String() != "10.88.0.3" {
		t.Fatalf("want the lowest free address 10.88.0.3, got %v %v", ip, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ip")); strings.TrimSpace(string(b)) != "10.88.0.3" {
		t.Fatalf("address not recorded: %q", b)
	}
	dir2 := filepath.Join(data, "containers", "d")
	os.MkdirAll(dir2, 0o700)
	if ip2, _ := Allocate(data, dir2, subnet, gw, nil); ip2.String() != "10.88.0.5" {
		t.Fatalf("second allocation got %v", ip2)
	}
}

func TestAllocateIgnoresStoppedContainers(t *testing.T) {
	data := t.TempDir()
	subnet, gw := Subnet()
	for id, ip := range map[string]string{"live": "10.88.0.2", "stopped": "10.88.0.3"} {
		os.MkdirAll(filepath.Join(data, "containers", id), 0o700)
		os.WriteFile(filepath.Join(data, "containers", id, "ip"), []byte(ip+"\n"), 0o600)
	}
	dir := filepath.Join(data, "containers", "new")
	os.MkdirAll(dir, 0o700)
	live := func(d string) bool { return filepath.Base(d) == "live" }
	if ip, _ := Allocate(data, dir, subnet, gw, live); ip.String() != "10.88.0.3" {
		t.Fatalf("a stopped container's address must be reusable, got %v", ip)
	}
}

func TestAllocateExhaustion(t *testing.T) {
	data := t.TempDir()
	_, subnet, _ := net.ParseCIDR("10.9.0.0/30") // .1 gateway, .2 usable, .3 broadcast
	gw := net.ParseIP("10.9.0.1")
	d1 := filepath.Join(data, "containers", "x")
	os.MkdirAll(d1, 0o700)
	if ip, err := Allocate(data, d1, subnet, gw, nil); err != nil || ip.String() != "10.9.0.2" {
		t.Fatalf("%v %v", ip, err)
	}
	d2 := filepath.Join(data, "containers", "y")
	os.MkdirAll(d2, 0o700)
	if _, err := Allocate(data, d2, subnet, gw, nil); err == nil {
		t.Fatal("a full subnet must be reported")
	}
}

func TestWithLockSerialises(t *testing.T) {
	data := t.TempDir()
	inside := make(chan struct{})
	release := make(chan struct{})
	go WithLock(data, func() error { close(inside); <-release; return nil })
	<-inside
	got := make(chan struct{})
	go func() { WithLock(data, func() error { return nil }); close(got) }()
	select {
	case <-got:
		t.Fatal("second holder entered while the first held the lock")
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("lock was never released")
	}
}

func controlPair(t *testing.T) (*Control, *InitControl) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := NewControl(os.NewFile(uintptr(fds[0]), "p"))
	if err != nil {
		t.Fatal(err)
	}
	ic, err := NewInitControl(os.NewFile(uintptr(fds[1]), "i"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	return pc, ic
}

func echoServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

func TestControlDialPassesConnectedSocket(t *testing.T) {
	pc, ic := controlPair(t)
	go ic.ServeDial(func(h string) bool { return h == "127.0.0.1" })
	conn, err := pc.Dial(echoServer(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	conn.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo through the passed fd failed: %q %v", buf, err)
	}
}

func TestControlRefusesUnlistedHostsAndReportsDialErrors(t *testing.T) {
	pc, ic := controlPair(t)
	go ic.ServeDial(func(h string) bool { return h == "127.0.0.1" })
	if _, err := pc.Dial("10.1.2.3:80"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("want refusal, got %v", err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	if _, err := pc.Dial(addr); err == nil {
		t.Fatal("dialling a closed port must fail")
	}
	// The channel stays usable after errors.
	if conn, err := pc.Dial(echoServer(t)); err != nil {
		t.Fatalf("channel broken after errors: %v", err)
	} else {
		conn.Close()
	}
}

func TestControlNetConfig(t *testing.T) {
	pc, ic := controlPair(t)
	var got NetConfig
	done := make(chan error, 1)
	go func() {
		done <- ic.ReceiveNetConfig(2*time.Second, func(c NetConfig) error { got = c; return nil })
	}()
	want := NetConfig{Iface: "eth0", IP: "10.88.0.7", Prefix: 16, Gateway: "10.88.0.1"}
	if err := pc.SendNetConfig(want); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || got != want {
		t.Fatalf("got %+v, err %v", got, err)
	}

	pc2, ic2 := controlPair(t)
	go ic2.ReceiveNetConfig(2*time.Second, func(NetConfig) error { return syscall.EPERM })
	if err := pc2.SendNetConfig(want); err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("apply error must reach the parent, got %v", err)
	}
}

func TestForwarderRelaysInBothDirections(t *testing.T) {
	pc, ic := controlPair(t)
	go ic.ServeDial(func(h string) bool { return h == "127.0.0.1" })
	back := echoServer(t)
	_, backPort, _ := net.SplitHostPort(back)

	probe, _ := net.Listen("tcp", "127.0.0.1:0")
	hostPort := probe.Addr().(*net.TCPAddr).Port
	probe.Close()
	cport, _ := strconv.Atoi(backPort)
	fw, err := StartForwarders(pc, "127.0.0.1", []PortMapping{{HostIP: "127.0.0.1", HostPort: hostPort, ContainerPort: cport}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // several connections, including concurrent use of the control channel
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(hostPort)))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(2 * time.Second))
		msg := bytes.Repeat([]byte("x"), 100000) // larger than a socket buffer chunk
		go c.Write(msg)
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("round trip %d failed: %v", i, err)
		}
		c.Close()
	}
	fw.Close()
	if _, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(hostPort)), 300*time.Millisecond); err == nil {
		t.Fatal("listener must be closed after Close")
	}
}

func TestForwarderReportsBindErrors(t *testing.T) {
	pc, _ := controlPair(t)
	busy, _ := net.Listen("tcp", "127.0.0.1:0")
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	_, err := StartForwarders(pc, "127.0.0.1", []PortMapping{{HostIP: "127.0.0.1", HostPort: port, ContainerPort: 80}})
	if err == nil || !strings.Contains(err.Error(), "publish") {
		t.Fatalf("a port that is in use must be reported synchronously, got %v", err)
	}
}

// Probe must report honestly and never leave interfaces behind, whether or not
// the caller may create them.
func TestProbeLeavesNothingBehind(t *testing.T) {
	err := Probe()
	if err != nil && err.Error() == "" {
		t.Fatal("a failing probe needs a message")
	}
	if os.Geteuid() == 0 && err != nil {
		t.Logf("root probe failed (no CAP_NET_ADMIN here?): %v", err)
	}
	entries, _ := os.ReadDir("/sys/class/net")
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "ebipr") {
			t.Fatalf("probe left %s behind", e.Name())
		}
	}
}
