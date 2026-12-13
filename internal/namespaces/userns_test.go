//go:build linux

package namespaces

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func writeSysctl(t *testing.T, root, rel, val string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(val+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestClassifyCloneError(t *testing.T) {
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.ENOSPC, syscall.EINVAL} {
		var ue *UserNSError
		if !errors.As(ClassifyCloneError(&os.PathError{Op: "fork/exec", Err: e}), &ue) {
			t.Errorf("%v should classify as UserNSError", e)
		}
	}
	other := &os.PathError{Op: "fork/exec", Err: syscall.ENOENT}
	if got := ClassifyCloneError(other); got != error(other) {
		t.Errorf("ENOENT must pass through unchanged, got %v", got)
	}
}

func TestReadSysctl(t *testing.T) {
	root := t.TempDir()
	writeSysctl(t, root, "user/max_user_namespaces", "15000")
	writeSysctl(t, root, "kernel/garbage", "x")
	if v, ok := ReadSysctl(root, "user/max_user_namespaces"); !ok || v != 15000 {
		t.Errorf("got %d %v", v, ok)
	}
	if _, ok := ReadSysctl(root, "kernel/garbage"); ok {
		t.Error("garbage must read as absent")
	}
	if _, ok := ReadSysctl(root, "kernel/missing"); ok {
		t.Error("missing must read as absent")
	}
}

func TestSetupHint(t *testing.T) {
	root := t.TempDir()
	if h := SetupHint(root, "hostname", syscall.EPERM); h != "" {
		t.Errorf("no sysctl, hostname stage: want no hint, got %q", h)
	}
	if h := SetupHint(root, "mount-proc", syscall.EPERM); !strings.Contains(h, "/proc") {
		t.Errorf("mount-proc EPERM should explain /proc, got %q", h)
	}
	writeSysctl(t, root, "kernel/apparmor_restrict_unprivileged_userns", "1")
	if h := SetupHint(root, "hostname", syscall.EPERM); !strings.Contains(h, "apparmor") {
		t.Errorf("want AppArmor hint, got %q", h)
	}
	if h := SetupHint(root, "hostname", syscall.ENOENT); h != "" {
		t.Errorf("non-EPERM must not hint, got %q", h)
	}
}

func TestSysProcAttr(t *testing.T) {
	a := SysProcAttr(1000, 1001)
	if a.Cloneflags != CloneFlags {
		t.Error("clone flags")
	}
	if a.Cloneflags&syscall.CLONE_NEWUSER == 0 {
		t.Error("user namespace must always be requested")
	}
	if len(a.UidMappings) != 1 || a.UidMappings[0] != (syscall.SysProcIDMap{ContainerID: 0, HostID: 1000, Size: 1}) {
		t.Errorf("uid map: %+v", a.UidMappings)
	}
	if len(a.GidMappings) != 1 || a.GidMappings[0] != (syscall.SysProcIDMap{ContainerID: 0, HostID: 1001, Size: 1}) {
		t.Errorf("gid map: %+v", a.GidMappings)
	}
	if a.GidMappingsEnableSetgroups {
		t.Error("setgroups must stay denied for unprivileged mapping")
	}
}

func TestValidateHostname(t *testing.T) {
	good := []string{"a", "ebi", "web-1", "a.b.c", strings.Repeat("a", 64)}
	bad := []string{"", "-a", "a-", ".a", "a b", "a/b", "a_b", "héllo", strings.Repeat("a", 65)}
	for _, h := range good {
		if err := ValidateHostname(h); err != nil {
			t.Errorf("%q should be valid: %v", h, err)
		}
	}
	for _, h := range bad {
		if err := ValidateHostname(h); err == nil {
			t.Errorf("%q should be invalid", h)
		}
	}
}
