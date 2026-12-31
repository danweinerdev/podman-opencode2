---
title: OpenCode Container Launcher
summary: The `opencode-container` Go command that builds and runs the OpenCode2 sandbox image for a workspace under rootless Podman, plus `tag-image` for publishing that image.
status: active
tags: [launcher, go, podman, cli]
code:
  - go.mod
  - cmd/opencode-container
  - cmd/tag-image
  - internal
  - Makefile
  - .github/workflows/ci.yml
  - .github/workflows/release.yml
parent: null
children: []
related: []
updated: 2026-12-10
---

# OpenCode Container Launcher

## Overview

`opencode-container` is the host-side launcher for the OpenCode2 sandbox. It reads the workspace's `.opencode-sandbox.json` and validates it against the sandbox policy. It builds the configured image when needed, then runs the container with `podman run`, using the mounts, environment, secrets, capabilities and container-engine mode the policy allows. It is a single static Go binary. The only tools it needs on the host are `podman` (4.3 or later), `git` and `id`. It also uses `getsubids` for nested mode and the host `opencode2` or `opencode` CLI for credential seeding, each only when present.

It installs with:

```
go install github.com/danweinerdev/podman-opencode2/cmd/opencode-container@latest
```

From a checkout, `make launcher` builds it to `bin/opencode-container`, which is not tracked. The image carries the same binary at `/opt/opencode/sandbox/opencode-container` for the baked sandbox-setup skill.

`tag-image` is a small companion command. It tags the local `opencode2:latest` image into a registry path under the 8-character commit hash and `latest`, and can push both.

What the sandbox does at runtime is described in docs/SANDBOX.md, docs/SETUP.md, docs/CREDENTIALS.md and docs/LOCAL_PROVIDERS.md. This PRD owns the launcher that implements it. Behaviour is the contract: what is accepted or refused, the podman commands run and their arguments, the files created and their modes, and the exit codes. Messages are consistent rather than fixed text. Every refusal names the setting or entry at fault and the reason, in one format. Where the documents quote a message, they quote the launcher's current wording.

### Non-Goals

- Changing the sandbox policy, the config schema or the image contents beyond the build-only authentication options below. The launcher implements the policy the docs describe.
- Removing Python from the runtime image. The image's own `python3` and `PyYAML` serve agents inside the container, not the launcher.
- Prebuilt release binaries. `go install` and `make launcher` are the supported ways to get it.
- Windows and macOS hosts. The launcher targets Linux with rootless Podman.

## How It Works

```mermaid
flowchart TD
  A[parse CLI] -->|secrets add/remove| S[secrets: podman secret + config opt-in rewrite]
  A -->|run / shell / build| C[load .opencode-sandbox.json or warn + defaults]
  C --> V1[validate top level: schema, image, build, workspace, workdir]
  V1 --> I[image: resolve tag, catalog digest, build if missing / forced / stale]
  I -->|build| X0[exit]
  I --> R[run flags: seccomp, engine mode, persistence, seeding, tty, network, capabilities, runtime_args]
  R --> M[mounts] --> E[env + provider secrets + agent-env file] --> G[git worktree metadata]
  G --> K[command selection] --> P[podman run as child; forward signals to every child; clean temp files; exit with child status]
```

Validation runs in this order, and the first failure decides the message. The image build and credential seeding happen before the capability, mount, env and git checks, so a config that is refused later may already have built an image or seeded the data volume. `create: true` mount directories are made entry by entry, after each entry passes its checks.

Podman runs as a child process, not with exec. The launcher stays alive so it can delete the agent-env file afterwards. Every process it starts (podman build, the credential-seeding containers, the host CLI's export, podman run) is tracked while it runs, and no new one starts once the launcher has begun to exit. SIGINT, SIGTERM and SIGHUP are forwarded to every running child, and the launcher waits for them. It then exits with podman run's status, or `128+n` when that child was killed by signal `n`. After a forwarded signal during any other step, and for a signal that arrives when no child is running, it runs the exit cleanups (the agent-env file, a half-written config) and exits `128+n`. An interrupt exits with 130. A second interrupt while children are still running exits 130 at once, without waiting.

## Layout

```
go.mod                         module github.com/danweinerdev/podman-opencode2; spf13/cobra is its only direct dependency
cmd/opencode-container/        main: wires cli → config → image → run; the black-box contract tests
cmd/tag-image/                 main for the image tagging companion
internal/cli/                  the cobra command tree: subcommands, flags, help, usage errors (exit 2)
internal/config/               sandbox config load, ${VAR} expansion, typed accessors, containers mode, opt-in rewrite
internal/policy/               pure policy tables and rules: reserved roots, path overlap, env names, capabilities,
                               runtime-arg prefixes, provider secret map, local provider catalog validation
internal/host/                 resolves every external command (id, git, podman, getsubids, host opencode CLI)
                               through PATH; host-state discovery, subid counts, engine socket discovery, realpath
internal/image/                --image FQN, sha8 tags, provenance label, podman build
internal/run/                  podman run argv assembly, mounts, env and agent-env file, worktree metadata,
                               credential seeding, child process, signal forwarding, exit mapping
internal/secrets/              the secrets subcommand
internal/ui/                   messages (refusals, warnings, notices, status lines), exit-time cleanup and
                               signal handling, the exit and output-stream seams the tests replace
internal/imagecontract/        test-only package: image files (Containerfile, entrypoint, loader) agree with policy constants
internal/smoke/                live nested-Podman smoke test, behind the `smoke` build tag
```

`internal/policy` does no I/O. `internal/host` resolves every external tool through `PATH`, never through `os/user`, syscalls or absolute paths, and owns host discovery. `image`, `run` and `secrets` start podman, and `run` the host opencode CLI, only at the path `host` resolved and only through `internal/ui`, which tracks every running child for signal forwarding. The contract tests replace every tool by putting mocks first on `PATH`.

## Features

### Commands

- `opencode-container` with no arguments builds the image if needed and runs the configured command, or `opencode2 --standalone` when none is configured.
- `run [CMD...]` runs `CMD` in place of the configured command. Everything after the first command token belongs to the command, including tokens that look like flags. One leading `--` is dropped.
- `shell` runs `bash -l`.
- `build [--force]` builds the image if missing, or always with `--force`. A build that is due needs a `build` block. When nothing is due, it prints that the image already exists and exits 0.
- `--ssh-agent` without the opt-in is refused even when nothing needs building.
- Combining `--ssh-agent` and `--github-auth` is a usage error (exit 2).
- `opencode-container build --github-auth` uses the host's authenticated GitHub CLI to supply a temporary Podman build secret instead of forwarding the SSH agent. The credential is available only to build instructions explicitly requesting it. It is never written into image layers, build arguments, logs or the running sandbox. Authentication failure stops the build without silently selecting another credential source.
- `OPENCODE_CONTAINER_GH` selects the host GitHub CLI executable for builds using `--github-auth`. It defaults to `gh` on `PATH`. Relative paths resolve from the launcher's invocation directory. The executable is invoked directly, without shell evaluation. Neither the override nor its credentials are forwarded to the running sandbox.
- `--github-auth` requires a local Podman engine. If Podman is remote or the launcher cannot confirm it is local, the build is refused before requesting a GitHub credential. Other builds are unaffected.
- `run`, `shell` and `build` accept `--image FQN`. This is a fully qualified name without a tag, and `registry:port/name` is allowed. The build context must be a git repository with at least one commit. The image is tagged `<FQN>:<sha8>` and `<FQN>:latest`, and the hash-pinned reference is the one built or run.
- `secrets add NAME [--in FILE|-]` creates the Podman secret and lists it in the workspace's `provider_secrets`, creating the config file if it doesn't exist. The value comes from `--in FILE`, from stdin (`--in -`), or from a no-echo terminal prompt. It is never placed in argv.
- `secrets remove NAME` deletes the secret and its opt-in.

### Sandbox config

The optional `build.ssh_agent` boolean defaults to `false`. SSH agent forwarding requires both `build.ssh_agent: true` and explicit host authorization through `build --ssh-agent`. Automatic builds never forward the agent. If authentication is required, the launcher directs the user to perform an explicit authenticated build.

When authorized, the launcher forwards the host SSH agent to Podman during image builds using `--ssh default`. A requested SSH build fails clearly if the agent socket is unavailable. The agent is available only to build instructions explicitly requesting an SSH mount. No private keys are copied into the image, and the agent is not forwarded to the running sandbox.

The schema, defaults and refusals are those in docs/SANDBOX.md § Settings reference. Every JSON file the launcher reads (the sandbox config, the local overlay, global `aid.json`, the local providers catalog) goes through the standard JSON decoder into typed structures that mirror its schema. A file must be UTF-8 holding one top-level object with no trailing data. A BOM, `NaN` or `Infinity` is refused with `invalid <label>: <path>`, and when a key is repeated, the last value wins. A setting that is `null` or absent takes its default. `command` keeps empty-string arguments, and a `null` inside it is a wrong type. A value of the wrong type is refused, and the refusal names the setting and the type it must be. `false` is accepted only where the schema gives it a meaning (`containers`, and the boolean settings). Unknown keys are ignored in the sandbox config and refused in the overlay. A missing config produces a warning, and the launcher runs the baked defaults against the current directory.

`secrets add` and `secrets remove` change only `provider_secrets`. Key names match the way the decoder matches them, ignoring case, and the edit applies to the last such key, the one the launcher reads. The result is written once, as `provider_secrets`, at the first such key's position. Every other key and value, unknown keys included, keeps its original top-level order. A command that changes nothing leaves the file untouched. A change is written with two-space indentation, keeps the mode (0644 for a new file), and goes through a symlinked config to its target, so the link stays a link. A dangling link is refused. Concurrent secrets commands are serialised by an exclusive lock on the directory holding the config (its target's directory for a symlink), held from reading the config until the command finishes, so none of them loses another's edit.

An uncommitted `.opencode-sandbox.local.json` in the invocation directory adds machine-local mounts, with or without a sandbox config. Its only key is `mounts`, an array of `source[:target[:opts]]` strings. An absent `mounts` adds nothing, and `null` is refused. `opts` is a comma-separated list of `ro`, `rw` and `create`. Each string becomes an ordinary mount entry (`source`, optional `target`, `read_only`, `create`). It is split on `:` outside `${…}`, so overlay entries can use `${NAME}` and `${NAME:-fallback}` like any other mount. The overlay's mounts come after the configured ones, and the whole list then goes through variable expansion and every mount check. The overlay is parsed as strictly as `aid.json`, with the label `local sandbox config`. The launcher refuses it when it has any key other than `mounts`, when `mounts` isn't an array, or when an entry is empty or not a string, has more than two `:`, has no source, has an unknown option, or sets both `ro` and `rw`. `secrets add` never writes to it. The repository's `.gitignore` and `.containerignore` list it, so it stays out of Git and out of image build contexts.

### Policy

Mount, workspace and state-overlap rules, reserved environment names, capability allow and refusal lists, the runtime-arg allow-list, and engine modes (nested, host, none) follow docs/SANDBOX.md. The capability allow-list and the agent-env path are shared with `image/opencode-entrypoint` and `image/opencode-agent-env`. `internal/imagecontract` fails when they disagree.

### Publishing

`tag-image REGISTRY_PATH [--push]` accepts a bare registry path (`host:port/team` is allowed) or a full `<path>/opencode2:<tag>`. It tags the local `opencode2:latest` image as `<path>/opencode2:<sha8>` and `<path>/opencode2:latest`, and pushes both with `--push`. It prints each tag and push, then lists the images it created.

Pushing a tag that matches `v*` runs `.github/workflows/release.yml`. It builds the `full` stage of the `Containerfile` for `linux/amd64` with the Containerfile's default image user (`1000:1000`, `dev`), squashed into a single layer (`--squash-all`). It runs `go test ./...`, the image-user label check and the live nested smoke test against that squashed image, and only when all pass pushes it to `ghcr.io/danweinerdev/podman-opencode2` as `<tag>`, `<sha8>` and `latest`, using the workflow's `GITHUB_TOKEN` with `packages: write`. The image carries the OCI `source`, `revision` and `version` labels. The dev image is not published.

## Interfaces

- **Output.** Refusals print `opencode-container: <message>` on stderr and exit 1. Warnings print `opencode-container: warning: <message>` on stderr. Notices (the credential-seeding outcome, or why it was skipped) print `opencode-container: <message>` on stderr, so a piped container command's stdout is unchanged. Status lines (`building …`, `built …`, image already exists, secret created or removed, opt-in added or already present) print `opencode-container: <message>` on stdout.
- **Exit codes.** 0 on success or help. 1 on a refusal. 2 on a usage error (unknown command or flag, wrong argument count, a flag missing its value), which prints `opencode-container: <error>` and a pointer to `--help` on stderr. Otherwise the exit code of podman build or podman run, `128+n` when the child dies by signal `n`, and 130 on an interrupt.
- **tag-image output.** It prints unprefixed lines on stdout: `tagged <target>` and `pushed <target>` as it goes, then a blank line, `images created:` and each target indented two spaces. A failed command prints `error: <command> failed:` and that command's stderr on stderr, and exits 1. An argument with no registry path left in it exits 1. Usage errors exit 2, and `-h`/`--help` print help on stdout and exit 0. The commit hash is the first 8 characters of `git rev-parse HEAD`.
- **Flags** are parsed by cobra and matched exactly: there are no prefix abbreviations. `--flag=value` and `--flag value` are both accepted. `-h`, `--help` and `help` print the generated help to stdout.
- **Files.** The agent-env file is a 0600 file in a 0700 directory under `$XDG_RUNTIME_DIR`, or the system temp directory when that isn't set or the directory can't be created there. It is removed on exit.
- **Image.** The Containerfile builds the launcher in a Go builder stage and installs it at `/opt/opencode/sandbox/opencode-container`. Its `sandbox` stage holds everything the launcher and the sandbox policy rely on: the nested engine, the entrypoint and loader, the launcher, the baked config and the image labels. Its last stage, `full`, adds the MCP servers (code-graph, debug, search), their plugins and commands, and the ai-devtools plugin with `aid` on top of `sandbox`. `full` is the image people run and the release publishes (`make build`). `make sandbox` builds only the `sandbox` stage, which skips the MCP and plugin builds. It records the image user's ids as the labels `io.opencode.image-uid` and `io.opencode.image-gid`. The launcher runs every container, the credential-seeding ones included, with `--userns=keep-id:uid=<image uid>,gid=<image gid>` taken from those labels, so the host user appears inside the container as the image user whatever the host uid is: the workspace and the agent-env file belong to the user the agent runs as. An image without the labels runs with plain `--userns=keep-id`. A locally built image bakes in the caller's own ids, so for it the two forms are the same.
- **Checks.** `gofmt` is clean, `go vet ./...` passes, `golangci-lint run` passes (at the release CI pins in `GOLANGCI_LINT_VERSION`, with default settings), `go build ./...` passes, and `go test ./...` runs the unit, contract and image-contract suites. The JSON config files and examples parse with `jq`, and `shellcheck` passes on `image/*`. The Makefile's `lint`, `test` and `smoke` targets run the same commands. `go test -v -count=1 -tags smoke ./internal/smoke` runs the live smoke test. It prints `nested-smoke: PASS` on success and `nested-smoke: skipped: <reason>` when podman or the image is missing. CI builds only the `sandbox` stage (`make sandbox`), because it never publishes the image, and runs the smoke test against it. It fails unless a line starting with `nested-smoke: PASS` appears, so a skip counts as a failure. The release builds `full` and runs the same smoke test against the image it pushes, so the MCP and plugin layers are checked against the image policy (no setuid files, no file capabilities) before publishing. `-count=1` stops a cached result from standing in for a live run. CI runs all of these.

## Open Questions

None.
