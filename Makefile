.PHONY: build build-all package clean lint test

BINARY=plugin
PLATFORMS=linux/amd64 linux/arm64 darwin/arm64
GO ?= go
VERSION ?= $(shell sed -n 's/.*"version": "\([^"]*\)".*/\1/p' manifest.json)
LDFLAGS=-s -w -X main.version=$(VERSION)

build:
	GOWORK=off $(GO) build -mod=readonly -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) .

build-all:
	@mkdir -p dist
	@set -e; for platform in $(PLATFORMS); do \
		GOOS=$${platform%%/*} GOARCH=$${platform##*/} CGO_ENABLED=0 \
		GOWORK=off $(GO) build -mod=readonly -trimpath -ldflags="$(LDFLAGS)" -o dist/$(BINARY)-$${platform%%/*}-$${platform##*/} .; \
	done

package:
	python3 scripts/package_release.py --go "$(GO)"

test:
	GOWORK=off $(GO) test ./...

lint:
	golangci-lint run ./...

clean:
	rm -f $(BINARY)
	rm -rf dist
