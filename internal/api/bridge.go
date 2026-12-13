//go:build linux

package api

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// EnsureServer makes sure a server listens on socket, starting a detached,
// idle-exiting one if necessary. Containers do not depend on the server (each
// has its own monitor), so it is safe for it to come and go.
func EnsureServer(socket, dataDir string, allowRoot bool) error {
	if c, err := net.DialTimeout("unix", socket, time.Second); err == nil {
		c.Close()
		return nil
	}
	args := []string{"api", "--socket", socket, "--idle-timeout", "10m"}
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if allowRoot {
		args = append(args, "--allow-root")
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(filepath.Join(filepath.Dir(socket), "api.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command("/proc/self/exe", args...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start API server: %w", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("unix", socket, 500*time.Millisecond); err == nil {
			c.Close()
			return nil
		}
		select {
		case <-exited:
			// Another starter may have won the race; check once more.
			if c, err := net.DialTimeout("unix", socket, time.Second); err == nil {
				c.Close()
				return nil
			}
			return fmt.Errorf("the API server exited at startup (see %s)", filepath.Join(filepath.Dir(socket), "api.log"))
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errors.New("timed out waiting for the API server")
}

// Bridge relays a byte stream (stdio) to the API socket, byte for byte. The
// server's hello line and all JSON pass through untouched, so Windows-side code
// speaks the same protocol as any local client. It returns when either side
// closes; closing stdin (the Windows app exiting) ends the session.
func Bridge(socket string, in io.Reader, out io.Writer) error {
	c, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	defer c.Close()
	errc := make(chan error, 2)
	go func() { _, err := io.Copy(c, in); errc <- err }()
	go func() { _, err := io.Copy(out, c); errc <- err }()
	return <-errc
}
