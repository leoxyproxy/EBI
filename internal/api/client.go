//go:build linux

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Client is a connection to an API server.
type Client struct {
	c       net.Conn
	Hello   Hello
	wmu     sync.Mutex
	mu      sync.Mutex
	next    int64
	pending map[string]chan Response
	closed  chan struct{}
	err     error
}

// Dial connects to a Unix socket and reads the hello line.
func Dial(socket string) (*Client, error) {
	c, err := net.DialTimeout("unix", socket, 3*time.Second)
	if err != nil {
		return nil, err
	}
	return NewClient(c)
}

// NewClient wraps an established stream (a socket, or stdio through a bridge).
func NewClient(c net.Conn) (*Client, error) {
	r := bufio.NewReaderSize(c, 64<<10)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := readLine(r, MaxLineBytes)
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("no hello from server (it may have rejected this user): %w", err)
	}
	c.SetReadDeadline(time.Time{})
	cl := &Client{c: c, pending: map[string]chan Response{}, closed: make(chan struct{})}
	if err := json.Unmarshal(line, &cl.Hello); err != nil || cl.Hello.Hello != Magic {
		c.Close()
		return nil, errors.New("not an EBI API server")
	}
	if cl.Hello.Protocol != Protocol {
		c.Close()
		return nil, fmt.Errorf("unsupported protocol %d (this client speaks %d)", cl.Hello.Protocol, Protocol)
	}
	go cl.readLoop(r)
	return cl, nil
}

func (cl *Client) readLoop(r *bufio.Reader) {
	defer close(cl.closed)
	for {
		line, err := readLine(r, 16<<20)
		if err != nil {
			cl.mu.Lock()
			cl.err = err
			for k, ch := range cl.pending {
				close(ch)
				delete(cl.pending, k)
			}
			cl.mu.Unlock()
			return
		}
		var raw struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *Error          `json:"error"`
		}
		if json.Unmarshal(line, &raw) != nil {
			continue
		}
		cl.mu.Lock()
		ch := cl.pending[string(raw.ID)]
		delete(cl.pending, string(raw.ID))
		cl.mu.Unlock()
		if ch != nil {
			ch <- Response{ID: raw.ID, Result: raw.Result, Error: raw.Error}
		}
	}
}

// Call invokes a method; the result is decoded into out (if not nil).
func (cl *Client) Call(ctx context.Context, method string, params, out any) error {
	cl.mu.Lock()
	cl.next++
	id := fmt.Sprint(cl.next)
	ch := make(chan Response, 1)
	cl.pending[id] = ch
	cl.mu.Unlock()

	req := struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params any             `json:"params,omitempty"`
	}{json.RawMessage(id), method, params}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	cl.wmu.Lock()
	_, err = cl.c.Write(append(b, '\n'))
	cl.wmu.Unlock()
	if err != nil {
		return err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return errors.New("connection closed")
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil {
			return json.Unmarshal(resp.Result.(json.RawMessage), out)
		}
		return nil
	case <-ctx.Done():
		cl.mu.Lock()
		delete(cl.pending, id)
		cl.mu.Unlock()
		return ctx.Err()
	}
}

// Close closes the connection.
func (cl *Client) Close() { cl.c.Close() }
