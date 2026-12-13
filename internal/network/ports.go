//go:build linux

package network

import (
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

// PortMapping publishes a container TCP port on the host.
type PortMapping struct {
	HostIP        string
	HostPort      int
	ContainerPort int
}

// ParsePort parses "[hostip:]hostport:containerport[/tcp]". The host IP
// defaults to 127.0.0.1. UDP is not supported and is rejected explicitly.
func ParsePort(s string) (PortMapping, error) {
	spec := s
	if i := strings.IndexByte(spec, '/'); i >= 0 {
		proto := strings.ToLower(spec[i+1:])
		if proto != "tcp" {
			return PortMapping{}, fmt.Errorf("port %q: protocol %q is not supported (only tcp)", s, proto)
		}
		spec = spec[:i]
	}
	parts := strings.Split(spec, ":")
	pm := PortMapping{HostIP: "127.0.0.1"}
	switch len(parts) {
	case 2:
	case 3:
		ip := net.ParseIP(parts[0])
		if ip == nil || ip.To4() == nil {
			return PortMapping{}, fmt.Errorf("port %q: %q is not an IPv4 address", s, parts[0])
		}
		pm.HostIP = ip.To4().String()
		parts = parts[1:]
	default:
		return PortMapping{}, fmt.Errorf("port %q: want [hostip:]hostport:containerport", s)
	}
	var err error
	if pm.HostPort, err = parsePortNumber(parts[0]); err != nil {
		return PortMapping{}, fmt.Errorf("port %q: host %w", s, err)
	}
	if pm.ContainerPort, err = parsePortNumber(parts[1]); err != nil {
		return PortMapping{}, fmt.Errorf("port %q: container %w", s, err)
	}
	return pm, nil
}

func parsePortNumber(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("port %q is not in 1-65535", s)
	}
	return n, nil
}

// Forwarder accepts host connections and relays them to the container through
// sockets that the container's init opens inside its own network namespace.
// This needs no privileges and no iptables rules.
type Forwarder struct {
	ctl    *Control
	target string
	lns    []net.Listener

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// StartForwarders binds every host port before returning, so bind errors are
// reported synchronously. targetHost is the address init dials inside the
// container (127.0.0.1, or the container's bridge address).
func StartForwarders(ctl *Control, targetHost string, ports []PortMapping) (*Forwarder, error) {
	f := &Forwarder{ctl: ctl, target: targetHost, conns: map[net.Conn]struct{}{}}
	for _, p := range ports {
		ln, err := net.Listen("tcp", net.JoinHostPort(p.HostIP, strconv.Itoa(p.HostPort)))
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("publish %s:%d: %w", p.HostIP, p.HostPort, err)
		}
		f.lns = append(f.lns, ln)
		f.wg.Add(1)
		go f.accept(ln, p.ContainerPort)
	}
	return f, nil
}

func (f *Forwarder) track(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.conns[c] = struct{}{}
	return true
}

func (f *Forwarder) untrack(c net.Conn) {
	f.mu.Lock()
	delete(f.conns, c)
	f.mu.Unlock()
	c.Close()
}

func (f *Forwarder) accept(ln net.Listener, containerPort int) {
	defer f.wg.Done()
	for {
		client, err := ln.Accept()
		if err != nil {
			return
		}
		f.wg.Add(1)
		go f.relay(client, containerPort)
	}
}

func (f *Forwarder) relay(client net.Conn, containerPort int) {
	defer f.wg.Done()
	if !f.track(client) {
		client.Close()
		return
	}
	defer f.untrack(client)
	up, err := f.ctl.Dial(net.JoinHostPort(f.target, strconv.Itoa(containerPort)))
	if err != nil {
		return
	}
	if !f.track(up) {
		up.Close()
		return
	}
	defer f.untrack(up)

	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		done <- struct{}{}
	}
	go pipe(up, client)
	go pipe(client, up)
	<-done
	<-done
}

// Close stops listening, drops active connections and waits for the relays.
func (f *Forwarder) Close() {
	f.mu.Lock()
	f.closed = true
	for c := range f.conns {
		c.Close()
	}
	f.mu.Unlock()
	for _, ln := range f.lns {
		ln.Close()
	}
	f.wg.Wait()
}
