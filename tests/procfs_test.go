//go:build linux

package tests

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestRunWithOverMountedProc(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to over-mount /proc")
	}
	script := `mount --make-rprivate / && mount --make-rshared / &&
mount -t tmpfs none /proc/sys/fs/binfmt_misc &&
mount -t tmpfs none /proc/sys/fs/binfmt_misc &&
mount --bind /dev/null /proc/sys/kernel/random/boot_id &&
before=$(grep -c " /proc/sys/" /proc/self/mountinfo) &&
"$0" run --allow-root -- sh -c 'echo ok; head -n1 /proc/self/status' &&
"$0" run --allow-root --network none -- true &&
"$0" doctor --data-dir "$1" >/dev/null &&
[ "$before" = "$(grep -c " /proc/sys/" /proc/self/mountinfo)" ] && echo host-intact`
	out, err := exec.Command("unshare", "--mount", "sh", "-c", script, binPath, t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{"ok\n", "Name:", "host-intact"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
