//go:build linux

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Backend is what the API exposes. *container.Manager satisfies a superset;
// tests use fakes.
type Backend interface {
	Dispatch(ctx context.Context, method string, params json.RawMessage) (any, *Error)
}

// Server serves the API on a Unix socket.
type Server struct {
	Backend     Backend
	Socket      string
	Version     string
	IdleTimeout time.Duration // exit after this long without connections; 0 = never
	Logf        func(format string, a ...any)

	mu       sync.Mutex
	conns    int
	active   map[net.Conn]struct{}
	lastIdle time.Time
}

// DefaultSocket is $XDG_RUNTIME_DIR/ebi/api.sock, else ~/.local/state/ebi/api.sock.
func DefaultSocket() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return filepath.Join(d, "ebi", "api.sock")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	return filepath.Join(home, ".local", "state", "ebi", "api.sock")
}

func (s *Server) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
	}
}

// Listen prepares the socket directory (0700, owned by the caller), removes a
// stale socket, refuses to replace a live server, and listens with mode 0600.
func (s *Server) Listen() (net.Listener, error) {
	dir := filepath.Dir(s.Socket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create socket directory: %w", err)
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(sys.Uid) != os.Getuid() {
		return nil, fmt.Errorf("socket directory %s must be a real directory owned by the current user", dir)
	}
	if st.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, fmt.Errorf("socket directory %s is accessible to other users and cannot be fixed: %w", dir, err)
		}
	}
	if fi, err := os.Lstat(s.Socket); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", s.Socket)
		}
		if c, err := net.DialTimeout("unix", s.Socket, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("an EBI API server is already listening on %s", s.Socket)
		}
		os.Remove(s.Socket) // stale
	}
	ln, err := net.Listen("unix", s.Socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(s.Socket, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve accepts connections until ctx ends or the idle timeout expires.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		ln.Close()
		// Shutting down: connected clients (for example a bridge) would otherwise
		// keep the server alive forever.
		s.mu.Lock()
		for c := range s.active {
			c.Close()
		}
		s.mu.Unlock()
	}()
	s.mu.Lock()
	s.lastIdle = time.Now()
	s.mu.Unlock()
	if s.IdleTimeout > 0 {
		go func() {
			t := time.NewTicker(s.IdleTimeout / 10)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.mu.Lock()
					idle := s.conns == 0 && time.Since(s.lastIdle) >= s.IdleTimeout
					s.mu.Unlock()
					if idle {
						s.logf("idle for %v, exiting", s.IdleTimeout)
						cancel()
						return
					}
				}
			}
		}()
	}
	defer os.Remove(s.Socket)
	var wg sync.WaitGroup
	for {
		c, err := ln.Accept()
		if err != nil {
			wg.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.mu.Lock()
		if s.conns >= MaxConnections {
			s.mu.Unlock()
			c.Close()
			continue
		}
		s.conns++
		if s.active == nil {
			s.active = map[net.Conn]struct{}{}
		}
		s.active[c] = struct{}{}
		s.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.handle(ctx, c)
			s.mu.Lock()
			delete(s.active, c)
			s.conns--
			s.lastIdle = time.Now()
			s.mu.Unlock()
		}()
	}
}

// peerUID returns the uid of the process on the other end of a Unix socket.
func peerUID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var serr error
	if err := raw.Control(func(fd uintptr) {
		cred, serr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if serr != nil {
		return 0, serr
	}
	return int(cred.Uid), nil
}

func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	// Socket permissions already restrict access; SO_PEERCRED is the second,
	// independent check (it also stops root-owned or inherited descriptors).
	uid, err := peerUID(c)
	if err != nil || uid != os.Getuid() {
		s.logf("rejected a connection (peer uid %d, error %v)", uid, err)
		return
	}
	var wmu sync.Mutex
	enc := json.NewEncoder(c)
	send := func(v any) {
		wmu.Lock()
		defer wmu.Unlock()
		c.SetWriteDeadline(time.Now().Add(30 * time.Second))
		enc.Encode(v)
	}
	send(Hello{Hello: Magic, Protocol: Protocol, Version: s.Version, PID: os.Getpid()})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, MaxConcurrent)
	var wg sync.WaitGroup
	defer wg.Wait()

	r := bufio.NewReaderSize(c, 64<<10)
	for {
		line, err := readLine(r, MaxLineBytes)
		if err != nil {
			if errors.Is(err, errLineTooLong) {
				send(Response{ID: json.RawMessage("null"), Error: &Error{Code: CodeInvalidRequest, Message: "request line too long"}})
			}
			return
		}
		if len(line) == 0 {
			continue
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			send(Response{ID: json.RawMessage("null"), Error: &Error{Code: CodeParse, Message: "invalid JSON: " + err.Error()}})
			continue
		}
		if len(req.ID) == 0 {
			req.ID = json.RawMessage("null")
		}
		if req.Method == "" {
			send(Response{ID: req.ID, Error: &Error{Code: CodeInvalidRequest, Message: "method is required"}})
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			send(Response{ID: req.ID, Error: &Error{Code: CodeTooBusy, Message: "too many requests in flight"}})
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			rctx, rcancel := context.WithTimeout(ctx, 2*time.Minute)
			defer rcancel()
			res, e := safeDispatch(rctx, s.Backend, req.Method, req.Params)
			if e != nil {
				send(Response{ID: req.ID, Error: e})
				return
			}
			send(Response{ID: req.ID, Result: res})
		}()
	}
}

func safeDispatch(ctx context.Context, b Backend, method string, params json.RawMessage) (res any, e *Error) {
	defer func() {
		if r := recover(); r != nil {
			res, e = nil, &Error{Code: CodeInternal, Message: fmt.Sprintf("internal error: %v", r)}
		}
	}()
	return b.Dispatch(ctx, method, params)
}

var errLineTooLong = errors.New("line too long")

// readLine reads one line without ever buffering more than max bytes.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var out []byte
	for {
		part, isPrefix, err := r.ReadLine()
		if err != nil {
			if err == io.EOF && len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		out = append(out, part...)
		if len(out) > max {
			return nil, errLineTooLong
		}
		if !isPrefix {
			return out, nil
		}
	}
}
