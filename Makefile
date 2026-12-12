.PHONY: build test vet clean rootfs verify

ROOTFS ?= $(HOME)/.local/share/ebi/rootfs/busybox

build:
	go build -o bin/ebi ./cmd/ebi

vet:
	go vet ./...

test: vet
	go test -count=1 ./...

# Minimal root filesystem for `ebi run --rootfs` (needs busybox-static).
rootfs:
	scripts/mkrootfs.sh $(ROOTFS)

verify:
	scripts/verify-wsl2.sh

clean:
	rm -rf bin

desktop-build:
	cd desktop && npm install && npm run build

desktop-test: build
	cd desktop && EBI_BIN=$(CURDIR)/bin/ebi EBI_ROOTFS=$(ROOTFS) npm test
