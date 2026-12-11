.PHONY: build base dev launcher test lint smoke

# Fully qualified base-image name (no tag). When set, the base is tagged
# $(IMAGE):<git short hash, 8 chars> and $(IMAGE):latest, and the dev image
# is built on top of $(IMAGE):latest.
IMAGE ?=

BASE_IMAGE ?= $(if $(strip $(IMAGE)),$(IMAGE),opencode2):latest
DEV_IMAGE ?= opencode2-dev:latest

# Base runtime image, rebuilt from Containerfile. Machine-local provider
# catalogs are mounted by the launcher at runtime, never included in builds.
base:
	podman build \
		--build-arg "USER_UID=$$(id -u)" \
		--build-arg "USER_GID=$$(id -g)" \
		--build-arg "USERNAME=$$(id -un)" \
		$(if $(strip $(IMAGE)),-t $(IMAGE):$$(git rev-parse --short=8 HEAD) -t $(IMAGE):latest,-t opencode2:latest) \
		-f Containerfile .

# Development/test image built on top of the base (podman-remote client, Go
# toolchain and golangci-lint for the launcher and its tests). The base must
# exist locally first.
dev:
	podman build --pull=never \
		--build-arg "BASE_IMAGE=$(BASE_IMAGE)" \
		--build-arg "USER_UID=$$(id -u)" \
		--build-arg "USER_GID=$$(id -g)" \
		--build-arg "USERNAME=$$(id -un)" \
		-t $(DEV_IMAGE) -f Containerfile.dev .

# Full rebuild: base, then dev.
build: base dev

# The opencode-container launcher, built from this checkout. bin/ is not tracked.
launcher:
	go build -o bin/opencode-container ./cmd/opencode-container

# Run the test suite: the contract, image-contract and unit tests.
test:
	go test ./...

# Formatting, vet and lint, in the same order CI runs them.
lint:
	test -z "$$(gofmt -l .)"
	go vet ./...
	golangci-lint run

# Live nested-Podman smoke test. It needs `make build` first
# (localhost/opencode2:latest) and skips (exit 0) when podman or that image is
# missing, so CI greps for a PASS line instead of trusting the exit code.
smoke:
	go test -v -count=1 -tags smoke ./internal/smoke
