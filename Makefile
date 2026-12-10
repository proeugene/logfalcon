VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT  := $(shell git rev-parse HEAD 2>/dev/null || echo "unknown")
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.BuildCommit=$(COMMIT)

.PHONY: build build-pi build-pi2 simulator-linux test lint clean

build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -o bin/logfalcon ./cmd/logfalcon

build-pi:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build -ldflags="$(LDFLAGS)" -o bin/logfalcon-arm6 ./cmd/logfalcon

build-pi2:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o bin/logfalcon-arm64 ./cmd/logfalcon

# Portable, unprivileged simulator for an amd64 Linux host behind SSH.
simulator-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags="-s -w" -o bin/logfalcon-sim-linux-amd64 ./cmd/logfalcon-sim

test:
	go test -race -v -cover ./...

lint:
	golangci-lint run ./...

clean:
	rm -rf bin/
