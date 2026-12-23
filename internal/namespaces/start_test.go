//go:build linux

package namespaces

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestProcSubmounts(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mountinfo")
	data := "1 0 8:1 / / rw - ext4 /dev/sda rw\n" +
		"2 1 0:5 / /proc rw - proc proc rw\n" +
		"3 2 0:6 / /proc/sys/fs/binfmt_misc rw - autofs systemd-1 rw\n" +
		"4 3 0:7 / /proc/sys/fs/binfmt_misc rw - binfmt_misc binfmt_misc rw\n" +
		"5 1 0:8 / /processes rw - tmpfs tmpfs rw\n" +
		"6 2 0:9 / /proc/a\\040b rw - tmpfs tmpfs rw\n"
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := procSubmounts(file)
	want := []string{"/proc/sys/fs/binfmt_misc", "/proc/sys/fs/binfmt_misc", "/proc/a b"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
}
