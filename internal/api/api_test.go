//go:build linux

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeBackend struct {
	calls   atomic.Int64
	block   chan struct{}
	started chan struct{}
}

func (f *fakeBackend) Dispatch(ctx context.Context, method string, params json.RawMessage) (any, *Error) {
	f.calls.Add(1)
	switch method {
	case "echo":
		var v map[string]any
		json.Unmarshal(params, &v)
		return v, nil
	case "boom":
		panic("kaboom")
	case "fail":
		return nil, &Error{Code: CodeConflict, Message: "nope"}
	case "block":
		f.started <- struct{}{}
		<-f.block
		return "released", nil
	}
	return nil, &Error{Code: CodeMethodNotFound, Message: "unknown method " + method}
}

func startServer(t *testing.T, b Backend) (string, *Server) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ebiapi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	srv := &Server{Backend: b, Socket: filepath.Join(dir, "run", "api.sock"), Version: "test"}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return srv.Socket, srv
}

func TestSocketAndDirectoryPermissions(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	st, err := os.Stat(sock)
	if err != nil || st.Mode().Perm() != 0o600 || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket must be a 0600 socket: %v %v", st, err)
	}
	dst, _ := os.Stat(filepath.Dir(sock))
	if dst.Mode().Perm() != 0o700 {
		t.Fatalf("socket directory must be 0700, got %v", dst.Mode().Perm())
	}
}

func TestListenFixesLoosePermissionsAndRefusesLiveServer(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "d")
	os.Mkdir(sub, 0o755)
	srv := &Server{Backend: &fakeBackend{}, Socket: filepath.Join(sub, "s.sock")}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(sub); st.Mode().Perm() != 0o700 {
		t.Fatalf("directory not tightened: %v", st.Mode().Perm())
	}
	go srv.Serve(context.Background(), ln)
	time.Sleep(50 * time.Millisecond)
	if _, err := (&Server{Backend: &fakeBackend{}, Socket: srv.Socket}).Listen(); err == nil || !strings.Contains(err.Error(), "already listening") {
		t.Fatalf("a live server must not be replaced: %v", err)
	}
	ln.Close()
	os.Remove(srv.Socket)
	// A stale socket file (nobody listening) is replaced.
	l2, _ := net.Listen("unix", srv.Socket)
	l2.(*net.UnixListener).SetUnlinkOnClose(false)
	l2.Close()
	if ln3, err := (&Server{Backend: &fakeBackend{}, Socket: srv.Socket}).Listen(); err != nil {
		t.Fatalf("stale socket must be replaced: %v", err)
	} else {
		ln3.Close()
	}
}

func TestListenRefusesNonSocketFile(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0o700)
	f := filepath.Join(dir, "api.sock")
	os.WriteFile(f, []byte("x"), 0o600)
	if _, err := (&Server{Backend: &fakeBackend{}, Socket: f}).Listen(); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("must not clobber a regular file: %v", err)
	}
}

func TestHelloAndCalls(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	cl, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if cl.Hello.Hello != Magic || cl.Hello.Protocol != Protocol || cl.Hello.Version != "test" || cl.Hello.PID != os.Getpid() {
		t.Fatalf("hello: %+v", cl.Hello)
	}
	var out map[string]any
	if err := cl.Call(context.Background(), "echo", map[string]any{"a": 1}, &out); err != nil || out["a"] != float64(1) {
		t.Fatalf("echo: %v %v", out, err)
	}
	err = cl.Call(context.Background(), "fail", nil, nil)
	if e, ok := err.(*Error); !ok || e.Code != CodeConflict {
		t.Fatalf("error must carry its code: %#v", err)
	}
	err = cl.Call(context.Background(), "nosuch", nil, nil)
	if e, ok := err.(*Error); !ok || e.Code != CodeMethodNotFound {
		t.Fatalf("%#v", err)
	}
}

func TestPanicInHandlerBecomesInternalError(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	cl, _ := Dial(sock)
	defer cl.Close()
	err := cl.Call(context.Background(), "boom", nil, nil)
	if e, ok := err.(*Error); !ok || e.Code != CodeInternal {
		t.Fatalf("%#v", err)
	}
	if err := cl.Call(context.Background(), "echo", map[string]any{}, nil); err != nil {
		t.Fatalf("the connection must survive a handler panic: %v", err)
	}
}

func rawConn(t *testing.T, sock string) (net.Conn, *bufio.Reader) {
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	r := bufio.NewReader(c)
	if _, err := r.ReadString('\n'); err != nil { // hello
		t.Fatal(err)
	}
	return c, r
}

func TestMalformedInputIsReportedNotFatal(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	c, r := rawConn(t, sock)
	read := func() Response {
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var resp struct {
			ID    json.RawMessage `json:"id"`
			Error *Error          `json:"error"`
		}
		json.Unmarshal([]byte(line), &resp)
		return Response{ID: resp.ID, Error: resp.Error}
	}
	c.Write([]byte("this is not json\n"))
	if resp := read(); resp.Error == nil || resp.Error.Code != CodeParse {
		t.Fatalf("%+v", resp)
	}
	c.Write([]byte(`{"id":7}` + "\n"))
	if resp := read(); resp.Error == nil || resp.Error.Code != CodeInvalidRequest || string(resp.ID) != "7" {
		t.Fatalf("%+v", resp)
	}
	c.Write([]byte("\n\n"))
	c.Write([]byte(`{"id":"x","method":"echo","params":{}}` + "\n"))
	if resp := read(); resp.Error != nil || string(resp.ID) != `"x"` {
		t.Fatalf("the connection must still work after bad input: %+v", resp)
	}
}

func TestOversizedRequestClosesTheConnection(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	c, r := rawConn(t, sock)
	go c.Write([]byte(`{"id":1,"method":"echo","params":{"x":"` + strings.Repeat("a", MaxLineBytes+10) + `"}}` + "\n"))
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := r.ReadString('\n')
	if err != nil || !strings.Contains(line, "too long") {
		t.Fatalf("want a 'too long' error, got %q %v", line, err)
	}
	if _, err := r.ReadString('\n'); err == nil {
		t.Fatal("connection must be closed after an oversized request")
	}
}

func TestConcurrentRequestsAndOutOfOrderResponses(t *testing.T) {
	fb := &fakeBackend{block: make(chan struct{}), started: make(chan struct{}, 4)}
	sock, _ := startServer(t, fb)
	cl, _ := Dial(sock)
	defer cl.Close()
	slow := make(chan error, 1)
	go func() {
		var s string
		err := cl.Call(context.Background(), "block", nil, &s)
		if err == nil && s != "released" {
			err = os.ErrInvalid
		}
		slow <- err
	}()
	<-fb.started
	// A fast call completes while the slow one is still in flight.
	var out map[string]any
	if err := cl.Call(context.Background(), "echo", map[string]any{"k": "v"}, &out); err != nil || out["k"] != "v" {
		t.Fatalf("%v %v", out, err)
	}
	select {
	case <-slow:
		t.Fatal("the blocked call returned early")
	default:
	}
	close(fb.block)
	if err := <-slow; err != nil {
		t.Fatal(err)
	}
}

func TestManyParallelCallsGetTheirOwnAnswers(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	cl, _ := Dial(sock)
	defer cl.Close()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for {
				var out map[string]any
				err := cl.Call(context.Background(), "echo", map[string]any{"i": i}, &out)
				if e, ok := err.(*Error); ok && e.Code == CodeTooBusy {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if err != nil || out["i"] != float64(i) {
					t.Errorf("call %d got %v, %v", i, out, err)
				}
				return
			}
		}(i)
	}
	wg.Wait()
}

func TestClientDetectsClosedConnection(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	cl, _ := Dial(sock)
	cl.c.Close()
	if err := cl.Call(context.Background(), "echo", map[string]any{}, nil); err == nil {
		t.Fatal("a call on a closed connection must fail")
	}
}

func TestIdleTimeoutStopsTheServer(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{Backend: &fakeBackend{}, Socket: filepath.Join(dir, "r", "s.sock"), IdleTimeout: 300 * time.Millisecond}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { srv.Serve(context.Background(), ln); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("idle server did not exit")
	}
	if _, err := os.Stat(srv.Socket); !os.IsNotExist(err) {
		t.Fatal("socket must be removed on exit")
	}
}

func TestActiveConnectionPreventsIdleExit(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{Backend: &fakeBackend{}, Socket: filepath.Join(dir, "r", "s.sock"), IdleTimeout: 300 * time.Millisecond}
	ln, _ := srv.Listen()
	done := make(chan struct{})
	go func() { srv.Serve(context.Background(), ln); close(done) }()
	cl, err := Dial(srv.Socket)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("server exited while a client was connected")
	case <-time.After(900 * time.Millisecond):
	}
	cl.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not exit after the client left")
	}
}

// The bridge must relay bytes untouched in both directions.
func TestBridgeRelaysTheProtocol(t *testing.T) {
	sock, _ := startServer(t, &fakeBackend{})
	inR, inW := net.Pipe()
	outR, outW := net.Pipe()
	go Bridge(sock, inR, outW)
	// Speak the protocol through the bridge using a Client over the pipe pair.
	cl, err := NewClient(&duplex{r: outR, w: inW})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	var out map[string]any
	if err := cl.Call(context.Background(), "echo", map[string]any{"via": "bridge"}, &out); err != nil || out["via"] != "bridge" {
		t.Fatalf("%v %v", out, err)
	}
}

type duplex struct {
	r net.Conn
	w net.Conn
}

func (d *duplex) Read(p []byte) (int, error)         { return d.r.Read(p) }
func (d *duplex) Write(p []byte) (int, error)        { return d.w.Write(p) }
func (d *duplex) Close() error                       { d.r.Close(); return d.w.Close() }
func (d *duplex) LocalAddr() net.Addr                { return d.r.LocalAddr() }
func (d *duplex) RemoteAddr() net.Addr               { return d.r.RemoteAddr() }
func (d *duplex) SetDeadline(t time.Time) error      { d.r.SetDeadline(t); return d.w.SetDeadline(t) }
func (d *duplex) SetReadDeadline(t time.Time) error  { return d.r.SetReadDeadline(t) }
func (d *duplex) SetWriteDeadline(t time.Time) error { return d.w.SetWriteDeadline(t) }

func TestDecodeIsStrict(t *testing.T) {
	var p idParams
	if e := decode(json.RawMessage(`{"id":"a"}`), &p); e != nil || p.ID != "a" {
		t.Fatalf("%v", e)
	}
	for _, bad := range []string{``, `null`, `{"id":"a","extra":1}`, `{"id":5}`, `[1]`, `{"id":"a"} {"id":"b"}`} {
		if e := decode(json.RawMessage(bad), &p); e == nil || e.Code != CodeInvalidParams {
			t.Errorf("%q must be rejected, got %v", bad, e)
		}
	}
	if noParams(json.RawMessage(`{"x":1}`)) == nil || noParams(nil) != nil || noParams(json.RawMessage(`{}`)) != nil {
		t.Error("noParams")
	}
}

// A connected client (like the desktop bridge) must not keep a stopping server alive.
func TestShutdownClosesConnectedClients(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{Backend: &fakeBackend{}, Socket: filepath.Join(dir, "r", "s.sock")}
	ln, _ := srv.Listen()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, ln); close(done) }()
	cl, err := Dial(srv.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the server hung on an open connection after shutdown was requested")
	}
	if err := cl.Call(context.Background(), "echo", map[string]any{}, nil); err == nil {
		t.Fatal("the client's connection must have been closed")
	}
}
