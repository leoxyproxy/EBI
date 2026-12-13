//go:build linux

package network

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

// NetConfig is the address configuration the parent sends to the container's
// init for a bridge network.
type NetConfig struct {
	Iface   string `json:"iface"`
	IP      string `json:"ip"`
	Prefix  int    `json:"prefix"`
	Gateway string `json:"gateway"`
}

type request struct {
	Op   string     `json:"op"`
	Addr string     `json:"addr,omitempty"`
	Net  *NetConfig `json:"net,omitempty"`
}

type reply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

const maxMsg = 4096

// Control is the parent's end of the control channel to the container's init:
// an AF_UNIX SOCK_SEQPACKET socketpair. Requests are serialised.
type Control struct {
	mu sync.Mutex
	c  *net.UnixConn
}

// NewControl wraps the parent's socket end. It takes ownership of f.
func NewControl(f *os.File) (*Control, error) {
	fc, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	uc, ok := fc.(*net.UnixConn)
	if !ok {
		fc.Close()
		return nil, errors.New("control socket is not a unix socket")
	}
	return &Control{c: uc}, nil
}

// Close closes the channel.
func (c *Control) Close() { c.c.Close() }

func (c *Control) roundTrip(req request, timeout time.Duration) (reply, *os.File, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := json.Marshal(req)
	if err != nil {
		return reply{}, nil, err
	}
	c.c.SetDeadline(time.Now().Add(timeout))
	defer c.c.SetDeadline(time.Time{})
	if _, err := c.c.Write(b); err != nil {
		return reply{}, nil, err
	}
	buf, oob := make([]byte, maxMsg), make([]byte, syscall.CmsgSpace(4))
	n, oobn, _, _, err := c.c.ReadMsgUnix(buf, oob)
	if err != nil {
		return reply{}, nil, err
	}
	var rep reply
	if err := json.Unmarshal(buf[:n], &rep); err != nil {
		return reply{}, nil, fmt.Errorf("bad reply from init: %w", err)
	}
	var file *os.File
	if oobn > 0 {
		msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
		if err != nil {
			return reply{}, nil, err
		}
		for _, m := range msgs {
			fds, err := syscall.ParseUnixRights(&m)
			if err != nil {
				continue
			}
			for i, fd := range fds {
				if i == 0 && file == nil {
					file = os.NewFile(uintptr(fd), "forwarded-conn")
				} else {
					syscall.Close(fd)
				}
			}
		}
	}
	return rep, file, nil
}

// SendNetConfig asks init to configure its interface and waits for the result.
func (c *Control) SendNetConfig(cfg NetConfig) error {
	rep, f, err := c.roundTrip(request{Op: "netconfig", Net: &cfg}, 15*time.Second)
	if f != nil {
		f.Close()
	}
	if err != nil {
		return err
	}
	if !rep.OK {
		return errors.New(rep.Error)
	}
	return nil
}

// Dial asks init to connect to addr inside the container's network namespace
// and returns the connected socket (passed over SCM_RIGHTS).
func (c *Control) Dial(addr string) (net.Conn, error) {
	rep, f, err := c.roundTrip(request{Op: "dial", Addr: addr}, 10*time.Second)
	if err != nil {
		return nil, err
	}
	if !rep.OK {
		if f != nil {
			f.Close()
		}
		return nil, errors.New(rep.Error)
	}
	if f == nil {
		return nil, errors.New("init replied without a socket")
	}
	conn, err := net.FileConn(f)
	f.Close()
	return conn, err
}

// InitControl is the container init's end of the control channel.
type InitControl struct{ c *net.UnixConn }

// NewInitControl wraps init's socket end. It takes ownership of f.
func NewInitControl(f *os.File) (*InitControl, error) {
	fc, err := net.FileConn(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	uc, ok := fc.(*net.UnixConn)
	if !ok {
		fc.Close()
		return nil, errors.New("control socket is not a unix socket")
	}
	return &InitControl{c: uc}, nil
}

func (i *InitControl) read() (request, error) {
	buf := make([]byte, maxMsg)
	n, err := i.c.Read(buf)
	if err != nil {
		return request{}, err
	}
	var req request
	return req, json.Unmarshal(buf[:n], &req)
}

func (i *InitControl) send(rep reply, fd int) error {
	b, _ := json.Marshal(rep)
	var oob []byte
	if fd >= 0 {
		oob = syscall.UnixRights(fd)
	}
	_, _, err := i.c.WriteMsgUnix(b, oob, nil)
	return err
}

// ReceiveNetConfig waits for the parent's address configuration, applies it
// and reports the result back.
func (i *InitControl) ReceiveNetConfig(timeout time.Duration, apply func(NetConfig) error) error {
	i.c.SetReadDeadline(time.Now().Add(timeout))
	defer i.c.SetReadDeadline(time.Time{})
	req, err := i.read()
	if err != nil {
		return fmt.Errorf("waiting for network configuration: %w", err)
	}
	if req.Op != "netconfig" || req.Net == nil {
		i.send(reply{Error: "unexpected request " + req.Op}, -1)
		return fmt.Errorf("unexpected control request %q before network configuration", req.Op)
	}
	if err := apply(*req.Net); err != nil {
		i.send(reply{Error: err.Error()}, -1)
		return err
	}
	return i.send(reply{OK: true}, -1)
}

// ServeDial answers dial requests until the channel closes. Only hosts that
// allowed() accepts (the container's loopback and its own address) are dialled.
func (i *InitControl) ServeDial(allowed func(host string) bool) {
	for {
		req, err := i.read()
		if err != nil {
			return
		}
		if req.Op != "dial" {
			i.send(reply{Error: "unsupported request " + req.Op}, -1)
			continue
		}
		host, _, err := net.SplitHostPort(req.Addr)
		if err != nil || !allowed(host) {
			i.send(reply{Error: fmt.Sprintf("refusing to dial %q", req.Addr)}, -1)
			continue
		}
		conn, err := (&net.Dialer{Timeout: 5 * time.Second}).Dial("tcp", req.Addr)
		if err != nil {
			i.send(reply{Error: err.Error()}, -1)
			continue
		}
		f, err := conn.(*net.TCPConn).File() // duplicates the descriptor
		if err != nil {
			conn.Close()
			i.send(reply{Error: err.Error()}, -1)
			continue
		}
		i.send(reply{OK: true}, int(f.Fd()))
		f.Close()
		conn.Close()
	}
}
