# Build, test and release photo-frame-server. `make help` lists the targets.

# The version baked into the binary: the nearest tag, how many commits past
# it, the commit, and "-dirty" with uncommitted changes. The release workflow
# sets it to the tag being released.
VERSION ?= $(shell git describe --tags --always --dirty)
# The commit, for -version and the revision label on service_build_info.
REVISION ?= $(shell git rev-parse HEAD)

# The platforms `make dist` builds, as GOOS/GOARCH. The linux ones also go
# into the container image.
PLATFORMS := linux/amd64 linux/arm64 darwin/arm64

BINARY := photo-frame-server
PKG    := ./cmd/photo-frame-server
DIST   := dist
IMAGE  ?= ghcr.io/directionless/photo-frame-server

VERSION_PKG := github.com/prometheus/common/version
LDFLAGS := -s -w -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Revision=$(REVISION)

# Static, path-free binaries, the same wherever they're built.
export CGO_ENABLED := 0
GOBUILD := go build -trimpath -ldflags '$(LDFLAGS)'

# Pinned; to move it, `go list -m golang.org/x/vuln@latest` and write that
# version here and in .pre-commit-config.yaml, never @latest.
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0

.PHONY: help build test lint vuln check dist image clean release-major release-minor release-patch

help:
	@echo "make build    build ./$(BINARY) for this machine"
	@echo "make test     run the tests with the race detector"
	@echo "make lint     gofmt, go vet, and go.mod/go.sum tidiness"
	@echo "make vuln     govulncheck (needs the network)"
	@echo "make check    lint, test and vuln: what CI runs"
	@echo "make dist     release binaries and SHA256SUMS in $(DIST)/"
	@echo "make image    build the container image from $(DIST)/ (docker buildx)"
	@echo "make release-patch|minor|major   tag the next version and push the tag"
	@echo "version: $(VERSION)"

build:
	$(GOBUILD) -o $(BINARY) $(PKG)

test:
	go test -race ./...

lint:
	@out=$$(gofmt -l .); [ -z "$$out" ] || { echo "gofmt needed:"; echo "$$out"; exit 1; }
	go vet ./...
	go mod tidy -diff

vuln:
	go run $(GOVULNCHECK) ./...

check: lint test vuln

# One binary per platform, plus SHA256SUMS: what goes on a GitHub release.
dist:
	rm -rf ./$(DIST)
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		name=$(BINARY)_$(VERSION)_$${os}_$${arch}; \
		echo "building $$name"; \
		GOOS=$$os GOARCH=$$arch $(GOBUILD) -o $(DIST)/$$name $(PKG); \
	done
	cd $(DIST) && shasum -a 256 * > SHA256SUMS
	@cat $(DIST)/SHA256SUMS

# The image copies the linux binaries from $(DIST)/, so run `make dist` first.
# Locally this loads a single-platform image; the release workflow builds
# both platforms and pushes them.
image:
	docker buildx build --load --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) -f Dockerfile $(DIST)

clean:
	rm -rf ./$(BINARY) ./$(DIST)

# Cut a release: bump the newest vX.Y.Z tag, tag HEAD with it and push the
# tag. The push starts .github/workflows/release.yml, which builds, pushes the
# image and publishes the GitHub release.
release-major release-minor release-patch:
	@[ -z "$$(git status --porcelain --untracked-files=no)" ] || { echo "uncommitted changes"; exit 1; }
	git fetch --tags origin
	@last=$$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || echo v0.0.0); \
	next=$$(echo "$$last" | awk -F. -v part=$(@:release-%=%) '{ \
		sub(/^v/, "", $$1); \
		if (part == "major") { $$1++; $$2 = 0; $$3 = 0 } \
		else if (part == "minor") { $$2++; $$3 = 0 } \
		else { $$3++ } \
		printf "v%d.%d.%d", $$1, $$2, $$3 }'); \
	echo "$$last -> $$next"; \
	git tag -a "$$next" -m "$$next" && git push origin "$$next"
