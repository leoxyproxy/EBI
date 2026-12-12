#!/bin/sh
# Build a minimal root filesystem from a static busybox.
# EBI has no image support yet (OCI images come later); this gives `ebi run --rootfs` something to run.
# Usage: scripts/mkrootfs.sh DIR      (needs busybox-static: sudo apt install busybox-static)
set -eu
dir=${1:?usage: mkrootfs.sh DIR}
bb=$(command -v busybox) || { echo "busybox not found: install busybox-static" >&2; exit 1; }
if ldd "$bb" >/dev/null 2>&1; then
	echo "$bb is dynamically linked: install busybox-static" >&2
	exit 1
fi
mkdir -p "$dir/bin" "$dir/etc" "$dir/proc" "$dir/dev" "$dir/tmp" "$dir/root"
cp "$bb" "$dir/bin/busybox"
for applet in $("$dir/bin/busybox" --list); do
	[ -e "$dir/bin/$applet" ] || ln -s busybox "$dir/bin/$applet"
done
chmod 1777 "$dir/tmp"
printf 'root:x:0:0:root:/root:/bin/sh\n' > "$dir/etc/passwd"
printf 'root:x:0:\n' > "$dir/etc/group"
echo "rootfs ready: $dir"
