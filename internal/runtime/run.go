// Package runtime orchestrates a foreground container run from the host side.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"ebi/internal/features"
	"ebi/internal/namespaces"
	"ebi/internal/process"
)

const (
	sysctlRoot  = "/proc/sys"
	stopGrace   = 10 * time.Second
	initArgv0   = "ebi-init"
	selfExePath = "/proc/self/exe"
)

// Options configures one container run.
type Options struct {
	Hostname  string
	Command   []string
	AllowRoot bool
}

// Run starts the container and blocks until it exits. It returns the exit
// code to use; a non-nil error describes a runtime failure (not a non-zero
// workload exit).
func Run(opts Options) (int, error) {
	euid := os.Geteuid()
	if euid == 0 && !opts.AllowRoot {
		return process.ExitRuntimeFailure, errors.New("refusing to run as root: EBI is rootless-first; run as an unprivileged user or pass --allow-root explicitly")
	}
	if len(opts.Command) == 0 {
		return process.ExitRuntimeFailure, errors.New("no command given")
	}
	if err := namespaces.ValidateHostname(opts.Hostname); err != nil {
		return process.ExitRuntimeFailure, err
	}
	// Detect unavailable kernel features before doing anything else. Probes
	// attempt the real operations, so a pass here means the run can start.
	if err := features.NewProber("").Run(context.Background(), features.RunRequired).Err(); err != nil {
		return process.ExitRuntimeFailure, err
	}

	statusR, statusW, err := os.Pipe()
	if err != nil {
		return process.ExitRuntimeFailure, err
	}
	defer statusR.Close()
	lifeR, lifeW, err := os.Pipe()
	if err != nil {
		statusW.Close()
		return process.ExitRuntimeFailure, err
	}
	// The write end must stay open until init has exited; closing it is the
	// parent-death signal init listens for.
	defer lifeW.Close()

	args := append([]string{"init", "--hostname", opts.Hostname, "--"}, opts.Command...)
	cmd := exec.Command(selfExePath, args...)
	cmd.Args[0] = initArgv0
	cmd.Env = append(os.Environ(), process.InitEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{statusW, lifeR} // become fds 3 and 4
	cmd.SysProcAttr = namespaces.SysProcAttr(os.Getuid(), os.Getgid())

	// Arm signal capture before the child exists so none is lost.
	sigc := make(chan os.Signal, 8)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigc)

	if err := cmd.Start(); err != nil {
		statusW.Close()
		lifeR.Close()
		return process.ExitRuntimeFailure, namespaces.ClassifyCloneError(err)
	}
	statusW.Close()
	lifeR.Close()

	stop := make(chan struct{})
	fwdDone := make(chan struct{})
	go forward(cmd.Process, sigc, stop, fwdDone)

	statusCh := make(chan process.Status, 1)
	go func() {
		var st process.Status
		if err := json.NewDecoder(statusR).Decode(&st); err != nil {
			close(statusCh) // init exited without reporting
			return
		}
		statusCh <- st
	}()

	waitErr := cmd.Wait()
	close(stop)
	<-fwdDone

	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return process.ExitRuntimeFailure, waitErr
	}
	code := exitCode(cmd.ProcessState)

	st, reported := <-statusCh
	switch {
	case !reported:
		return process.ExitRuntimeFailure, fmt.Errorf("init exited (code %d) before reporting status", code)
	case st.IsError():
		if code == 0 {
			code = process.ExitRuntimeFailure
		}
		hint := namespaces.SetupHint(sysctlRoot, st.Stage, syscall.Errno(st.Errno))
		return code, fmt.Errorf("container setup failed at stage %q: %s%s", st.Stage, st.Message, hint)
	}
	return code, nil
}

// forward relays termination signals to init. SIGTERM arms a grace timer that
// SIGKILLs init (and with it the whole PID namespace); a second SIGTERM kills
// immediately. SIGINT and SIGHUP are relayed as-is.
func forward(p *os.Process, sigc <-chan os.Signal, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	termSeen := false
	for {
		select {
		case sig := <-sigc:
			if sig == syscall.SIGTERM {
				if termSeen {
					p.Kill()
					continue
				}
				termSeen = true
				timer = time.AfterFunc(stopGrace, func() { p.Kill() })
			}
			p.Signal(sig)
		case <-stop:
			return
		}
	}
}

func exitCode(ps *os.ProcessState) int {
	if c := ps.ExitCode(); c >= 0 {
		return c
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok {
		return process.ExitCode(ws)
	}
	return process.ExitRuntimeFailure
}
