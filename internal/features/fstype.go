//go:build linux

package features

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

const cgroup2Magic = 0x63677270

var fsNames = map[int64]string{
	0xEF53:     "ext4",
	0x01021994: "tmpfs",
	0x01021997: "9p",
	0x794c7630: "overlayfs",
	0x9123683e: "btrfs",
	0x58465342: "xfs",
	0x6a656a63: "virtiofs",
	0x65735546: "fuse",
	0x63677270: "cgroup2",
	0x27e0eb:   "cgroup",
	0x9fa0:     "proc",
	0x6969:     "nfs",
	0x4d44:     "vfat",
	0x5346544e: "ntfs",
}

func fsTypeName(t int64) string {
	if n, ok := fsNames[t]; ok {
		return n
	}
	return fmt.Sprintf("unknown(0x%x)", t)
}

func realStatfs(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Type), nil
}

func isWSL(osrelease string) bool {
	return strings.Contains(strings.ToLower(osrelease), "microsoft") || os.Getenv("WSL_DISTRO_NAME") != ""
}
