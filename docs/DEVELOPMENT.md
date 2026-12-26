# Development

[Back to README](../README.md)

## Build images

Run from this repository:

```sh
make build   # full image, then development image
make base    # only opencode2:latest (the full image)
make sandbox # only the sandbox stage: fast, no MCP or plugin builds
make dev     # only opencode2-dev:latest; base must already exist
```

The Containerfile has two runtime stages. `sandbox` holds everything the
launcher and the sandbox policy need: the nested engine, the entrypoint and its
loader, the launcher, the baked config and the image labels. `full`, the last
stage and so the image a plain `podman build -f Containerfile .` produces, adds
the MCP servers, their plugins and slash commands, and the ai-devtools plugin
with `aid`. `make base`, `make build` and the release all build that full image.

`make sandbox` stops at the first stage, so it skips the Go and Rust builds of
those components and is much faster. CI builds it because it publishes no image
and only needs to prove the sandbox; use it locally when you are changing the
sandbox rather than the MCP servers or the plugin.

These are plain Podman builds with the host UID, GID, and username passed as
build arguments. Build the launcher from this checkout with `make launcher`,
which writes `bin/opencode-container`; install it on your `PATH` with
`go install github.com/danweinerdev/podman-opencode2/cmd/opencode-container@latest`.
The launcher can also build the image selected by a project's
`build` block:

```sh
./bin/opencode-container build
./bin/opencode-container build --force
```

The first command reuses an existing image unless that image records a
local-provider checksum and a present catalog differs from it. An image built by
`make` records no checksum and is used as built, with a warning. `--force`
rebuilds either way. Catalog contents never enter the build; see
[local providers](LOCAL_PROVIDERS.md).

To choose a fully qualified image name, omit the tag:

```sh
make build IMAGE=quay.io/example/opencode2
./bin/opencode-container build --image quay.io/example/custom
./bin/opencode-container run --image quay.io/example/custom
```

Both forms tag the selected build with `latest` and an eight-character Git
commit hash. The launcher runs the hash-tagged image and requires a build
context with at least one commit. `--image` changes the name, not the configured
Containerfile. `make build IMAGE=...` names the base image and builds the dev
image on top; `DEV_IMAGE` can override the dev image's name.

The base image ships the rootless Podman engine that the default `containers`
mode needs. `NESTED_PODMAN` defaults to `1`; `0` builds an engine-free image,
which is smaller but cannot run the default mode, so a project using it must set
`containers` to `false` or `"host"`:

```sh
podman build --build-arg NESTED_PODMAN=0 \
  --build-arg "USER_UID=$(id -u)" --build-arg "USER_GID=$(id -g)" \
  --build-arg "USERNAME=$(id -un)" -t opencode2:latest -f Containerfile .
```

Either way the image labels the result `io.opencode.nested-podman`, and the
launcher reads that label before allowing the default mode; derived images
inherit it.

## Extend the runtime

```dockerfile
FROM opencode2:latest
USER root
# Install project tools or copy additional skills here.
USER dev
```

Replace `dev` with the username used to build your base image. Child images
inherit the tools, plugins, config, and environment settings. Use
[Containerfile.dev](../Containerfile.dev) as a working example.

That example installs `podman-remote`, the Go toolchain with the pinned
`golangci-lint`, and `make`, then re-runs the setuid policy. It bakes no
`CONTAINER_HOST`/`DOCKER_HOST`: the launcher sets both in host mode, and a
baked value would point the nested engine's `podman` at a socket that does not
exist. Its `podman` is the base image's full engine, which
also follows `CONTAINER_HOST`; only an engine-free base (`NESTED_PODMAN=0`) gets
a `podman` symlink to `podman-remote`.

The base image builds the launcher in its own Go stage and uses separate Go and
Rust builder stages for ai-devtools and the MCP servers, keeping those build
toolchains out of the runtime. The final Fedora image includes the pinned
OpenCode2 and Claude Code CLIs, Node, LLDB, and runtime utilities.
See [Containerfile](../Containerfile) for dependency versions and source refs.

## Runtime layout

| Path | Contents |
| --- | --- |
| `/opt/mcp/bin/` | `code-graph-mcp`, `debug-mcp`, `search-mcp`, and `aid`, all on `PATH` |
| `/usr/local/bin/claude` | The pinned Claude Code CLI (auto-update disabled) |
| `/usr/local/bin/claude-login` | [`tools/claude-login`](../tools/claude-login): signs in to Claude Code and connects OpenCode's `claude-agent` provider; `CLAUDE_CONFIG_DIR` keeps the login on the data volume |
| `/opt/opencode/plugins/` | code-graph, debug, search, the ai-devtools plugin, and the sandbox skills |
| `/opt/opencode/sandbox/` | Launcher and sandbox setup templates |
| `/opt/opencode/config/opencode/agent/` | Root-owned agent directory; the ai-devtools plugin registers its agents at load time |
| `/opt/opencode/config/opencode/command/` | Code-graph slash commands |
| `/opt/opencode/config/opencode/opencode.json` | Optional local-provider catalog mount |
| `/etc/opencode/container-config.json` | Baked config selected by `OPENCODE_CONFIG`; owned by the image user, so a session can edit it |
| `/etc/opencode/container-config.schema.json` | Schema for the pinned container config |
| `/usr/local/libexec/` | `opencode-entrypoint` (the image `ENTRYPOINT`), `opencode-agent-env` (the loader that applies the agent environment file after the drop), and `opencode-setuid-policy` |
| `/etc/opencode-nested-podman` | `1` when the image ships the nested Podman engine, `0` otherwise |
| `/var/lib/opencode-containers` | Mount point of the nested engine's per-project store volume; `/etc/containers/storage.conf` puts the rootless store inside it |

### Image scripts

[`image/opencode-entrypoint`](../image/opencode-entrypoint) is the image
`ENTRYPOINT`. Started as the image user, it only `exec`s the command. Started as
uid 0 — the nested mode launcher's `--user 0` — it verifies the image's
setuid/file-capability policy, delegates the cgroup controllers to the image
user, repoints `HOME`/`USER`/`LOGNAME`, hands over the terminal, checks that the
data volume is writable by that user, and drops with
`setpriv --inh-caps=-all,+<cap> --ambient-caps=-all,+<cap>`: exactly the
capabilities the launcher configured, never a remainder of the pre-drop
process's own. After the drop it runs
[`image/opencode-agent-env`](../image/opencode-agent-env), which applies the
launcher's agent environment file and `exec`s the command. Any failure there
stops the container, because a nested engine whose resource limits are silently
ignored is worse than none. A root start without the prelude is debugging only:
`podman run --rm -it --user 0 --entrypoint '' opencode2:latest bash`.

[`image/opencode-setuid-policy`](../image/opencode-setuid-policy) clears every
setuid/setgid bit on the root filesystem, then sets setuid on `newuidmap` and
`newgidmap` only when `NESTED_PODMAN=1` (the inner engine's id maps need it), and
fails the build if any other setuid file remains. So `sudo`, `su`, `passwd`, and
`mount` are not paths to container root. A derived image that installs packages
must re-run the policy with the value in `/etc/opencode-nested-podman`;
[Containerfile.dev](../Containerfile.dev) does.

The global provider filename must be `opencode.json`; an arbitrary
`provider.json` fragment is not loaded. For ai-devtools internals, read the
upstream `.opencode-plugin/README.md` at the pinned commit
(<https://github.com/danweinerdev/ai-devtools>).

## Run checks

From the repository root:

```sh
make lint   # gofmt, go vet, golangci-lint
make test   # go test ./...: unit, contract and image-contract suites
make smoke  # the live nested-Podman smoke test
jq empty container-config.json container-config.schema.json examples/*.example
```

`make test` runs `go test ./...`. The unit tests sit next to their packages. The
black-box launcher contract tests are in `cmd/opencode-container`: they run the
launcher against mocked `podman`, `id`, `git`, and `getsubids`, so no container
engine is needed. The image-contract suite in `internal/imagecontract` checks
the image files against the policy constants: it pins the image `CMD` and
`ENTRYPOINT`, the two runtime stages (the `sandbox` stage and the `full` stage
that inherits it), which stage each MCP and plugin layer belongs to, the
`NESTED_PODMAN` build argument and its label, the setuid policy in every image,
and that no `CONTAINER_HOST`/`DOCKER_HOST` is baked into the dev image.

`make smoke` runs `go test -v -count=1 -tags smoke ./internal/smoke`, the live
counterpart: it drives the real launcher against a real Podman and the image
tagged `localhost/opencode2:latest`. It needs both, and `make base`,
`make build` and `make sandbox` each leave an image under that name, so the
same test proves whichever one you built. On success it prints
`nested-smoke: PASS`; when podman or the image is missing it prints
`nested-smoke: skipped: <reason>` and exits 0. CI runs it after `make sandbox`
and fails unless a line starting with `nested-smoke: PASS` appears, so a skip
does not pass the build.

To publish the image, the `tag-image` companion (`cmd/tag-image`) tags the local
`opencode2:latest` image into a registry path and optionally pushes it:

```sh
go run ./cmd/tag-image REGISTRY_PATH [--push]
```

## Releases

Release tags are `vMAJOR.MINOR.PATCH`, optionally with a `-prerelease` suffix
(`v1.2.3`, `v1.2.3-rc.1`). Build metadata such as `v1.2.3+build.1` is refused,
because `+` is not valid in an OCI tag. Push a tag and
[the release workflow](../.github/workflows/release.yml) builds the full base
image with its default user, runs `go test ./...` and the live nested smoke test
against that image, and only when both pass publishes it to
`ghcr.io/danweinerdev/podman-opencode2` as the tag, the first eight characters
of the commit hash, and — only when this is the highest stable tag in the
repository — `latest`. A pre-release, a re-run of an older tag, or a tag pushed
after a newer one never moves `latest`. The dev image is not published. The
published image is squashed into a single layer (`podman build --squash-all`),
so the layers a local build keeps for caching never reach the registry.

A GHCR package is private on its first publish; make it public once under the
repository's package settings so anonymous `podman pull` works.

The published image runs as `dev` (1000:1000), and the launcher maps any host
user onto that user, so the workspace belongs to the agent whatever the host uid
is. The launcher runs with `--pull=never`, so pull the tag before using it, then
point the project at it:

```sh
podman pull ghcr.io/danweinerdev/podman-opencode2:vX.Y.Z
```

```json
{ "image": "ghcr.io/danweinerdev/podman-opencode2:vX.Y.Z" }
```
