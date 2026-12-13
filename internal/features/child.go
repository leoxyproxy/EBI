//go:build linux

package features

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"ebi/internal/namespaces"
)

// ProbeEnv marks a legitimate probe child.
const ProbeEnv = "EBI_PROBE"

// outcome is what a probe child reports on stdout.
type outcome struct {
	OK      bool   `json:"ok"`
	Errno   int    `json:"errno,omitempty"`
	Message string `json:"message,omitempty"`
}

// RunChild is the hidden `ebi probe MODE [ARGS]` stage. It runs inside the
// namespaces chosen by the parent, attempts one operation and reports.
func RunChild(mode string, args []string) int {
	if os.Getenv(ProbeEnv) != "1" {
		fmt.Fprintln(os.Stderr, "ebi: 'probe' is internal")
		return 125
	}
	var err error
	switch mode {
	case "noop":
	case "pid":
		if os.Getpid() != 1 {
			err = fmt.Errorf("not PID 1 in the new PID namespace (pid %d)", os.Getpid())
		}
	case "uts":
		err = namespaces.SetHostname("ebi-probe")
	case "mnt":
		err = namespaces.MakeMountsPrivate()
	case "proc":
		if err = namespaces.MakeMountsPrivate(); err == nil {
			err = namespaces.MountProc()
		}
	case "overlay":
		if len(args) != 1 {
			err = errors.New("overlay probe needs a directory")
		} else {
			err = overlayProbe(args[0])
		}
	default:
		err = fmt.Errorf("unknown probe %q", mode)
	}
	o := outcome{OK: err == nil}
	if err != nil {
		o.Message = err.Error()
		var errno syscall.Errno
		if errors.As(err, &errno) {
			o.Errno = int(errno)
		}
	}
	json.NewEncoder(os.Stdout).Encode(o)
	if err != nil {
		return 1
	}
	return 0
}

// overlayProbe mounts an overlay over empty directories below dir. It runs in
// a private mount namespace owned by a user namespace, so the mount vanishes
// with the process.
func overlayProbe(dir string) error {
	if strings.ContainsAny(dir, ",:\\") {
		return fmt.Errorf("data directory %q contains a character overlayfs options cannot express (',' ':' or '\\')", dir)
	}
	for _, d := range []string{"lower", "upper", "work", "merged"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			return err
		}
	}
	if err := namespaces.MakeMountsPrivate(); err != nil {
		return err
	}
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s",
		filepath.Join(dir, "lower"), filepath.Join(dir, "upper"), filepath.Join(dir, "work"))
	merged := filepath.Join(dir, "merged")
	// Mounts made from a user namespace must use user.overlay.* xattrs
	// (userxattr, kernel 5.11+). EINVAL means the option itself is unknown, so
	// only then retry without it; any other error is the real answer.
	err := syscall.Mount("overlay", merged, "overlay", 0, opts+",userxattr")
	if errors.Is(err, syscall.EINVAL) {
		err = syscall.Mount("overlay", merged, "overlay", 0, opts)
	}
	if err != nil {
		return fmt.Errorf("mount overlay: %w", err)
	}
	return nil
}
