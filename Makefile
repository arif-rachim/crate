BINARY  := crate
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOFLAGS := CGO_ENABLED=0

.PHONY: all build cross test fmt vet install clean

all: build

build:
	$(GOFLAGS) go build -ldflags "$(LDFLAGS)" -o dist/$(BINARY) .

## cross builds the two binaries that matter: Linux and Windows, both static.
cross:
	$(GOFLAGS) GOOS=linux   GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/$(BINARY) .
	$(GOFLAGS) GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/$(BINARY).exe .
	@ls -lh dist/

test:
	go test ./...

fmt:
	gofmt -w .

vet:
	go vet ./...

install: build
	install -D -m 0755 dist/$(BINARY) $(HOME)/.local/bin/$(BINARY)
	@echo "terpasang di $(HOME)/.local/bin/$(BINARY)"

clean:
	rm -rf dist
