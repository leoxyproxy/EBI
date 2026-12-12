#!/bin/sh
# Run this on WSL2 (or any Linux) to see which features work there and to run
# the full test suite. Skipped tests print the reason.
set -eu
cd "$(dirname "$0")/.."
make build
echo "== ebi doctor =="
./bin/ebi doctor || true
echo
echo "== tests =="
go test -count=1 -v ./... 2>&1 | grep -E '^(--- (FAIL|SKIP)|ok|FAIL)|_test.go:[0-9]+' || true
echo
echo "cgroup limit tests need a delegated cgroup. Run them with:"
echo "  systemd-run --user --scope -p Delegate=yes go test -count=1 -v ./tests -run 'Limit|Stats|Memory|Pids|CPU'"
echo "Bridge networking tests need root: sudo -E env \"PATH=\$PATH\" go test -count=1 -v ./tests -run Bridge"
