# Credentials

[Back to README](../README.md)

Use Podman secrets, exported provider variables, or an interactive provider
login inside OpenCode. Keep credentials out of `aid.json` and local-provider JSON.

## Add an API key

Run from the project that should receive the key. These examples assume the
launcher is on your `PATH`; install it with
`go install github.com/danweinerdev/podman-opencode2/cmd/opencode-container@latest`,
or from this repository build it with `make launcher` and use
`./bin/opencode-container`.

```sh
opencode-container secrets add openai-api-key
```

The command prompts without echoing the key, creates a Podman secret, and adds
its name to the project's `provider_secrets` list. It creates a minimal
`.opencode-sandbox.json` if needed.

You can also supply a file or standard input:

```sh
opencode-container secrets add openai-api-key --in /path/to/key.txt
printf '%s' "$OPENAI_API_KEY" | opencode-container secrets add openai-api-key --in -
```

A secret is available only to projects that list it in `provider_secrets`.
To use an existing secret in another project, add its name to that project's
list; you do not need to create it again.

```json
{
  "schema_version": 1,
  "provider_secrets": ["openai-api-key", "deepseek-api-key"]
}
```

## Remove access

To stop sharing a key with one project, remove its name from that project's
`provider_secrets` list.

To delete the stored secret as well:

```sh
opencode-container secrets remove openai-api-key
```

This deletes the Podman secret and removes the current project's selection.
Other projects referencing that secret will also lose access to it.

## Supported providers

| Secret name | Environment variable |
| --- | --- |
| `openai-api-key` | `OPENAI_API_KEY` |
| `anthropic-api-key` | `ANTHROPIC_API_KEY` |
| `deepseek-api-key` | `DEEPSEEK_API_KEY` |
| `groq-api-key` | `GROQ_API_KEY` |
| `google-api-key` | `GOOGLE_API_KEY` |
| `gemini-api-key` | `GEMINI_API_KEY` |
| `google-generative-ai-api-key` | `GOOGLE_GENERATIVE_AI_API_KEY` |
| `mistral-api-key` | `MISTRAL_API_KEY` |
| `xai-api-key` | `XAI_API_KEY` |
| `openrouter-api-key` | `OPENROUTER_API_KEY` |
| `perplexity-api-key` | `PERPLEXITY_API_KEY` |
| `cohere-api-key` | `COHERE_API_KEY` |
| `together-api-key` | `TOGETHER_API_KEY` |
| `azure-openai-api-key` | `AZURE_OPENAI_API_KEY` |

`openapi-api-key` is also accepted as a compatibility alias for `openai-api-key`.

The launcher automatically forwards these environment variables when set on
the host. A selected Podman secret takes priority over a host variable or an
`env.set` value. Forwarded values are not included in launcher process arguments.
Podman secrets also avoid storing key values in the container's saved environment
configuration. Processes inside the container can still use the supplied keys.

In the default nested mode those forwarded values also stay out of the
container's own start-up environment. The launcher writes them, with `env.pass`
and `env.set` values, to a launcher-owned 0600 file in a private directory under
`$XDG_RUNTIME_DIR` (the system temporary directory when that is unusable), mounts
it read-only, and the image applies it to the agent process after the privilege
drop. The launcher waits for the container and removes the file when the run
ends. A `SIGKILL` to the launcher skips that cleanup, so a killed launch can
leave the file behind until you remove the directory yourself.

## Saved logins

Interactive provider logins and sessions persist in this project's named volume.
The launcher does not import host OpenCode application state by default. See
[saved state](SANDBOX.md#saved-state) before moving a project or sharing a volume.

### Sign in to Claude Agent

To use a Claude login with OpenCode's `claude-agent` provider, open a shell in
the project's container and run `claude-login`:

```sh
opencode-container shell
claude-login
```

It runs `claude auth login`, passing on any arguments (such as `--console`), then
connects `claude-agent` in OpenCode. `opencode-container run claude-login` does
the same without the shell.

The image sets `CLAUDE_CONFIG_DIR` to `/var/lib/opencode-data/claude`, so the
login stays in the project's volume and is needed once per volume. It is lost on
exit when `persistence.data_volume` is `""`. Overriding `CLAUDE_CONFIG_DIR` in
`env.set` moves it; a directory outside a volume or mount does not persist.

### Seed credentials from the host

Opt in per project with:

```json
{
  "schema_version": 1,
  "persistence": {
    "seed_credentials": true
  }
}
```

When the project's data volume holds no credentials yet, the launcher copies
**all** of the host's OpenCode credentials into it, then starts the container
normally. It reads the host store with `<opencode2|opencode> auth export` and
pipes the result into the project volume with `opencode2 --standalone auth
import`. Existing credentials in the volume are never overwritten, so seeding
happens once per new volume.

The copy includes every saved login, including OAuth refresh tokens. Changes
made inside the sandbox stay inside the volume: a refreshed credential is not
written back to the host. Some OAuth providers rotate refresh tokens, so a
refresh inside the sandbox can invalidate the host's copy, or a later host
refresh can invalidate the sandbox's. Re-login on the side that stopped working
to fix it.

`persistence.seed_credentials` must be a boolean and defaults to `false`. It is
ignored with one notice when persistence is disabled (`persistence.data_volume`
is `""`), and it applies in every container-access mode. If the host CLI is
absent, the volume is not empty, or the export/import fails, the launcher warns
once and continues the launch without seeding. No credential value is printed.
