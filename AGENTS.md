# Agent guidance

## PRDs

The PRDs define how this project behaves. Find the one that governs your work in this table and read it before you change behaviour.

| PRD | Covers | Code | Status |
|---|---|---|---|
| [OpenCode Container Launcher](docs/PRDs/OpencodeContainerLauncher-PRD.md) | The `opencode-container` Go command that builds and runs the OpenCode2 sandbox image for a workspace under rootless Podman, plus `tag-image` for publishing that image. | `go.mod`, `cmd/opencode-container`, `cmd/tag-image`, `internal`, `Makefile`, `.github/workflows/ci.yml`, `.github/workflows/release.yml` | active |

**The written PRD rules.** Any change to a PRD, and any difference between a PRD and the code, the request, or your own plan, goes to the user for a ruling before you act on it. Never settle it yourself, in the code or in the document.

## Toolchain

Go is held at 1.26.11, the toolchain Fedora ships with `GOTOOLCHAIN=local` on the host and in the dev image. `go.mod`'s `go` line and both `golang:` builder stages in the Containerfile must name the same version, and Renovate leaves them alone. Raise all three together, deliberately.

## Checks

`make lint test` before every commit. `make smoke` (live, needs Podman and `make build`) for changes to the launcher's run path, the image or the entrypoint. Never run the launcher against the real Podman from a test or a probe: use the contract harness's mocks.
