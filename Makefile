.PHONY: build test vet clean

build:
	go build -o bin/ebi ./cmd/ebi

vet:
	go vet ./...

test: vet
	go test -count=1 ./...

clean:
	rm -rf bin
