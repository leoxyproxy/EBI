//go:build linux

package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	binPath    string
	skipUserNS string // non-empty: reason rootless runs are unavailable here
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ebi-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Chmod(dir, 0o755)
	binPath = filepath.Join(dir, "ebi")
	build := exec.Command("go", "build", "-o", binPath, "./cmd/ebi")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.Exit(1)
	}
	os.Chmod(binPath, 0o755)

	if _, stderr, code := run(nil, "--", "true"); code != 0 {
		skipUserNS = fmt.Sprintf("rootless run unavailable (exit %d): %s", code, strings.TrimSpace(stderr))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func command(ctx context.Context, flags []string, argv ...string) *exec.Cmd {
	args := append([]string{"run"}, flags...)
	args = append(args, argv...)
	cmd := exec.CommandContext(ctx, binPath, args...)
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000}}
	}
	return cmd
}

// run executes ebi with a 20s timeout and returns stdout, stderr, exit code.
func run(flags []string, argv ...string) (string, string, int) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := command(ctx, flags, argv...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		code = -1
		e.WriteString(err.Error())
	}
	return o.String(), e.String(), code
}

func needUserNS(t *testing.T) {
	t.Helper()
	if skipUserNS != "" {
		t.Skip(skipUserNS)
	}
}
