//go:build linux

package namespaces

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
)

const umountNoFollow = 0x8

func Start(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Cloneflags&syscall.CLONE_NEWNS == 0 {
		return cmd.Start()
	}
	targets, err := procSubmounts("/proc/self/mountinfo")
	if err != nil || len(targets) == 0 {
		return cmd.Start()
	}
	result := make(chan error, 1)
	go startOnDisposableThread(cmd, result)
	return <-result
}

func startOnDisposableThread(cmd *exec.Cmd, result chan<- error) {
	runtime.LockOSThread()
	if syscall.Gettid() == os.Getpid() {
		inner := make(chan error, 1)
		go startOnDisposableThread(cmd, inner)
		result <- <-inner
		runtime.UnlockOSThread()
		return
	}
	result <- startWithCleanProc(cmd)
}

func startWithCleanProc(cmd *exec.Cmd) error {
	if err := syscall.Unshare(syscall.CLONE_NEWNS); err != nil {
		if errors.Is(err, syscall.EPERM) {
			return cmd.Start()
		}
		return fmt.Errorf("unshare mount namespace: %v", err)
	}
	if err := MakeMountsPrivate(); err != nil {
		return fmt.Errorf("prepare /proc: %v", err)
	}
	targets, err := procSubmounts("/proc/thread-self/mountinfo")
	if err != nil {
		return fmt.Errorf("prepare /proc: %v", err)
	}
	for i := len(targets) - 1; i >= 0; i-- {
		err := syscall.Unmount(targets[i], syscall.MNT_DETACH|umountNoFollow)
		if err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOENT) {
			return fmt.Errorf("prepare /proc: unmount %s: %v", targets[i], err)
		}
	}
	return cmd.Start()
}

func procSubmounts(mountinfo string) ([]string, error) {
	data, err := os.ReadFile(mountinfo)
	if err != nil {
		return nil, err
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var targets []string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if target := unescape.Replace(fields[4]); strings.HasPrefix(target, "/proc/") {
			targets = append(targets, target)
		}
	}
	return targets, nil
}
