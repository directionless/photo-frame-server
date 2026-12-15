# Build, test and release photo-frame-server. `make help` lists the targets.

# The version baked into the binary: the nearest tag, how many commits past
# it, the commit, and "-dirty" with uncommitted changes. The release workflow
# sets it to the tag being released. "dev" before the first commit.
VERSION ?= $(or $(shell git describe --tags --always --dirty 2>/dev/null),dev)
# The commit, for -version and the revision label on service_build_info.
REVISION ?= $(shell git rev-parse --verify --quiet HEAD)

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
# version here, never @latest.
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0

# The golangci-lint version CI installs. Locally it comes from Homebrew, which
# doesn't pin, so `make lint` warns when yours differs. To move it, change it
# here and in .github/workflows/test.yml.
GOLANGCI_LINT_VERSION := 2.15.0
# The same for the workflow linters, installed by the workflows job in
# .github/workflows/test.yml.
ACTIONLINT_VERSION := 1.7.12
ZIZMOR_VERSION     := 1.33.1

.PHONY: help hooks build test lint workflows guard vuln check chart generate-placesdb dist image clean release-major release-minor release-patch

help:
	@echo "make hooks    use .githooks/ in this clone (once per clone)"
	@echo "make build    build ./$(BINARY) for this machine"
	@echo "make test     run the tests with the race detector"
	@echo "make lint     golangci-lint (gofmt, vet, staticcheck, ...) and go mod tidy"
	@echo "make workflows  actionlint and zizmor on .github/workflows"
	@echo "make guard    no private calendar URLs, home paths or big files in git"
	@echo "make vuln     govulncheck (needs the network)"
	@echo "make check    lint, workflows, guard, test and vuln (CI also runs make chart)"
	@echo "make generate-placesdb   refresh the embedded city list from GeoNames (needs the network)"
	@echo "make chart    helm lint the chart and check what it renders (needs helm)"
	@echo "make dist     release binaries and SHA256SUMS in $(DIST)/"
	@echo "make image    build the container image from $(DIST)/ (docker buildx)"
	@echo "make release-patch|minor|major   tag the next version and push the tag"
	@echo "version: $(VERSION)"

# Git then runs .githooks/pre-commit (make lint workflows guard) and .githooks/pre-push
# (make test vuln).
hooks:
	git config core.hooksPath .githooks

build:
	$(GOBUILD) -o $(BINARY) $(PKG)

# race needs cgo on linux. So we enable here, narrowly
test: CGO_ENABLED=1
test:
	go test -race ./...

lint:
	@command -v golangci-lint >/dev/null || { echo "golangci-lint not found: brew install golangci-lint"; exit 1; }
	@v=$$(golangci-lint version --short); [ "$$v" = "$(GOLANGCI_LINT_VERSION)" ] || \
		echo "warning: golangci-lint $$v here, CI uses $(GOLANGCI_LINT_VERSION)"
	golangci-lint run ./...
	go mod tidy -diff

# actionlint finds broken workflows, zizmor insecure ones. Offline, so it's
# fast enough for every commit.
workflows:
	@for t in actionlint zizmor; do command -v $$t >/dev/null || { echo "$$t not found: brew install $$t"; exit 1; }; done
	@v=$$(actionlint --version | head -1); [ "$$v" = "$(ACTIONLINT_VERSION)" ] || \
		echo "warning: actionlint $$v here, CI uses $(ACTIONLINT_VERSION)"
	@v=$$(zizmor --version | cut -d' ' -f2); [ "$$v" = "$(ZIZMOR_VERSION)" ] || \
		echo "warning: zizmor $$v here, CI uses $(ZIZMOR_VERSION)"
	actionlint
	zizmor --offline --quiet .github/workflows

guard:
	scripts/guard

vuln:
	go run $(GOVULNCHECK) ./...

check: lint workflows guard test vuln

# Not in check, so the git hooks don't need helm; CI runs it.
chart:
	scripts/chart-check

# Downloads the GeoNames dumps and rewrites pkg/chyron/places/data/.
generate-placesdb:
	go run ./pkg/chyron/places/internal/gen -out pkg/chyron/places/data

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
#
# Only from main, matching origin/main: every tag is then a commit on main,
# which is what the release page's "N commits to main since this release"
# counts from. It also warns when the repo doesn't have immutable releases on
# (needs gh, signed in with admin on the repo).
release-major release-minor release-patch:
	@[ "$$(git rev-parse --abbrev-ref HEAD)" = "main" ] || { echo "must be on main"; exit 1; }
	@[ -z "$$(git status --porcelain --untracked-files=no)" ] || { echo "uncommitted changes"; exit 1; }
	git fetch --tags origin main
	@[ "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" ] || { echo "local main is not up to date with origin/main"; exit 1; }
	@gh api 'repos/{owner}/{repo}/immutable-releases' >/dev/null 2>&1 || \
		echo "warning: couldn't confirm immutable releases are on. Turn them on with: gh api -X PUT 'repos/{owner}/{repo}/immutable-releases'"
	@last=$$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || echo v0.0.0); \
	next=$$(echo "$$last" | awk -F. -v part=$(@:release-%=%) '{ \
		sub(/^v/, "", $$1); \
		if (part == "major") { $$1++; $$2 = 0; $$3 = 0 } \
		else if (part == "minor") { $$2++; $$3 = 0 } \
		else { $$3++ } \
		printf "v%d.%d.%d", $$1, $$2, $$3 }'); \
	echo "$$last -> $$next"; \
	git tag -a "$$next" -m "$$next" && git push origin "$$next"
