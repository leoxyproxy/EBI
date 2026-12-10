package process

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"ebi/internal/namespaces"
)

// RunInit is the hidden `ebi init` stage. It runs as PID 1 inside the new
// namespaces, finishes the setup, starts the workload as its child, forwards
// signals, reaps orphans and returns the exit code to use.
func RunInit(args []string) int {
	if os.Getpid() != 1 || os.Getenv(InitEnv) != "1" {
		fmt.Fprintln(os.Stderr, "ebi: 'init' is internal and must not be run directly")
		return ExitRuntimeFailure
	}
	os.Unsetenv(InitEnv) // do not leak into the workload

	if !fdValid(StatusFD) || !fdValid(LifelineFD) {
		fmt.Fprintln(os.Stderr, "ebi init: missing status/lifeline descriptors")
		return ExitRuntimeFailure
	}
	// The workload must not inherit either pipe end.
	syscall.CloseOnExec(StatusFD)
	syscall.CloseOnExec(LifelineFD)
	status := os.NewFile(StatusFD, "status")
	lifeline := os.NewFile(LifelineFD, "lifeline")

	fs_ := flag.NewFlagSet("init", flag.ContinueOnError)
	hostname := fs_.String("hostname", "", "")
	if err := fs_.Parse(args); err != nil {
		return fail(status, StageHostname, err, ExitRuntimeFailure)
	}
	argv := fs_.Args()
	if len(argv) == 0 {
		return fail(status, StageWorkloadFind, errors.New("no command"), ExitRuntimeFailure)
	}
	if err := namespaces.ValidateHostname(*hostname); err != nil {
		return fail(status, StageHostname, err, ExitRuntimeFailure)
	}

	if err := namespaces.SetHostname(*hostname); err != nil {
		return fail(status, StageHostname, err, ExitRuntimeFailure)
	}
	if err := namespaces.MakeMountsPrivate(); err != nil {
		return fail(status, StageMountPrivate, err, ExitRuntimeFailure)
	}
	if err := namespaces.MountProc(); err != nil {
		return fail(status, StageMountProc, err, ExitRuntimeFailure)
	}

	path, err := exec.LookPath(argv[0])
	if err != nil {
		code := ExitCannotInvoke
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			code = ExitNotFound
		}
		return fail(status, StageWorkloadFind, err, code)
	}

	// Signal handling must be armed before the workload exists so no SIGCHLD
	// or forwarded signal can be lost.
	sigc := make(chan os.Signal, 32)
	signal.Notify(sigc, syscall.SIGCHLD, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	pid, err := syscall.ForkExec(path, argv, &syscall.ProcAttr{
		Env:   os.Environ(),
		Files: []uintptr{0, 1, 2},
	})
	if err != nil {
		code := ExitCannotInvoke
		if errors.Is(err, syscall.ENOENT) {
			code = ExitNotFound
		}
		return fail(status, StageWorkloadStart, err, code)
	}
	if err := json.NewEncoder(status).Encode(Status{Stage: StageRunning, PID: pid}); err != nil {
		syscall.Kill(pid, syscall.SIGKILL)
		return ExitRuntimeFailure
	}

	// Parent death: the parent keeps the write end open for its lifetime, so
	// EOF here means it is gone. Kill the workload; init then exits and the
	// kernel tears down the rest of the PID namespace.
	go func() {
		io.Copy(io.Discard, lifeline)
		syscall.Kill(pid, syscall.SIGKILL)
	}()

	for sig := range sigc {
		if sig == syscall.SIGCHLD {
			if code, done := reap(pid); done {
				return code
			}
			continue
		}
		syscall.Kill(pid, sig.(syscall.Signal))
	}
	return ExitRuntimeFailure
}

// reap collects every exited child. It reports the workload's exit code when
// the workload is among them. Orphans reparented to PID 1 are reaped here.
func reap(workload int) (code int, done bool) {
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || pid <= 0 {
			return code, done
		}
		if pid == workload {
			code, done = ExitCode(ws), true
		}
	}
}

func fail(status *os.File, stage string, err error, code int) int {
	st := Status{Stage: stage, Message: err.Error()}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		st.Errno = int(errno)
	}
	json.NewEncoder(status).Encode(st)
	return code
}

func fdValid(fd int) bool {
	_, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	return e == 0
}
