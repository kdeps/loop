VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test lint windows snapshot

build:
	go build -ldflags "$(LDFLAGS)" -o loop .

test:
	go test -race ./...

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...
	GOOS=windows go vet ./...

# loop.exe is the command line program. loop-window.exe is the same program
# with no console: a double click opens the window.
windows:
	GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/loop.exe .
	GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS) -H=windowsgui" -o dist/loop-window.exe .

# Every download of a release, in dist/, without a tag and without publishing.
snapshot:
	TAP_TOKEN= AUR_KEY= WINGET_TOKEN= goreleaser release --snapshot --clean --skip=sign,sbom
