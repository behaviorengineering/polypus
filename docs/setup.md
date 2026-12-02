# Run your own Polypus on your tailnet

This guide takes you from nothing to your own Polypus gateway. The gateway runs in Docker on the computer you work on, and only your own Tailscale network can reach it. It calls the models through OpenRouter, with a key from your own account.

You end up with one address, `https://polypus-<identifier>.<tailnet>`, that speaks the OpenAI API. Only devices on your tailnet can reach it, and the gateway holds the OpenRouter key, so no tool ever sees it.

If you use Claude Code or another coding agent, the [quick start](quick-start.md) gives you one message to paste into it. The agent then follows the setup skill at [ai-copilots/skills/polypus-setup/SKILL.md](../ai-copilots/skills/polypus-setup/SKILL.md). It checks your machine before each step of this guide, and leaves every secret for you to type into your own terminal.

## Before you start, set up four things

### Docker

Any Docker engine that runs Compose v2 works: Docker Desktop, OrbStack or Colima on a Mac, Docker Desktop on Windows. Polypus starts its services as containers, so the engine must be running whenever you deploy.

### Tailscale, signed in to your own tailnet

Install the Tailscale app on this computer and sign in. The deploy checks your gateway through its tailnet address, so it fails when this machine is not on the tailnet. Each person uses their own tailnet, which keeps your gateway and its traces visible only to your own devices.

In the Tailscale admin console, open DNS and check two settings there. MagicDNS must be on, and HTTPS certificates must be enabled, so the gateway can answer on `https://` with a real certificate. The same page shows your tailnet name, such as `tail1234.ts.net`, which you need in step 3.

### A Tailscale auth key for the gateway

The gateway joins your tailnet as its own device, named `polypus-<identifier>`, and it uses an auth key to join the first time. In the admin console, open Settings, then Keys, and generate an auth key. Leave Ephemeral off, because an ephemeral device disappears from the tailnet when it goes offline. A one-off key is enough: the gateway keeps its identity in a Docker volume after the first join, so later deploys never use the key again.

### An OpenRouter account with credits

Every model call goes through OpenRouter and spends your OpenRouter credits. Sign up on OpenRouter and add credits to your account before you deploy.

> At Digizoo, ask in the `#chapter-ai` channel on Digizoo's Slack for an invite to Digizoo's OpenRouter organisation instead. The organisation pays for every call from one shared credit pool.

## 1. Install polypus

The `polypus` command is the deployer. It writes the Docker Compose stack for your environment, starts it and checks it, and every release carries the images it deploys. Install it with Go 1.27 or newer:

```bash
go install github.com/behaviorengineering/polypus/cmd/polypus@latest
polypus version
```

Go puts the binary in `$(go env GOPATH)/bin`, so add that folder to your `PATH` if `polypus version` is not found.

## 2. Create your own OpenRouter key

Create an API key on OpenRouter's Keys page and give it a **credit limit**: the most the key can spend. The limit acts as a circuit breaker, so a runaway agent stops at that amount instead of spending your whole balance.

Keep the key in your clipboard for step 4 and nowhere else. Polypus stores it in your operating system's keyring.

> At Digizoo, accept the invite, then create the key under the Digizoo organisation. Each person creates and keeps their own key, so revoking one never stops anyone else's gateway, and spend shows per person. Your account also carries a weekly guardrail, a spending allowance that resets each week, so normal work should stay well under it.

## 3. Write your environment with `polypus deploy init`

```bash
polypus deploy init
```

`init` writes two files into `~/.config/polypus/deploy/`, and it never overwrites them unless you pass `--force`. Open `config.yaml` and set two values:

| Setting | What to put there |
| --- | --- |
| `identifier` | A short name for this environment, such as `laptop`, in lower-case letters, digits and hyphens. It names the containers, the tailnet device (`polypus-laptop`) and the keyring entries, so pick it once and keep it. |
| `tailnet` | Your tailnet name from the Tailscale DNS page, such as `tail1234.ts.net`. |

Keep `observability: true`. It runs Phoenix, HyperDX and an OpenTelemetry collector beside the gateway, so every call is traced and you can see exactly what your tools sent and got back. Phoenix answers at `https://<gateway-host>:6006` and HyperDX at `https://<gateway-host>:8080` (Tailscale Serve TLS). OTLP stays TCP on `:4317` and `:4318`.

The second file, `gateway.yaml`, is the gateway's own configuration. It runs every model through OpenRouter and defines `router/turno`, a chat route that goes to Claude Sonnet and that Digizoo's own tools use for chat. You can deploy it as it is.

## 4. Store your two secrets

```bash
polypus deploy secret set TS_AUTHKEY
polypus deploy secret set OPENROUTER_API_KEY
```

Each command asks for the value at a hidden prompt and stores it in your keyring under the service `polypus-<identifier>`: the macOS Keychain, or Windows Credential Manager. Always store secrets with this command. A value saved by another tool can carry a stray character that breaks the deploy later.

The deploy looks for each secret in three places, in order. It checks your shell first, then the keyring, then an optional SOPS file at `~/.config/polypus-<identifier>/secrets.enc.yaml`. The SOPS file only fills a secret that neither of the others holds, and its age key must come from `SOPS_AGE_KEY`, `SOPS_AGE_KEY_FILE` or the SOPS default key file.

A secret in your shell can differ from the one in the keyring, for example when the shell was set up for another environment. The deploy never picks one silently. On a terminal it asks which to use for this run. Without a terminal it stops and names the secret. Choose ahead of time with `--secrets-from env` (this shell only) or `--secrets-from keyring` (the keyring, then the SOPS file), or set `POLYPUS_SECRETS_FROM` to `env` or `keyring`. `deploy run`, `deploy smoke`, `deploy export-env` and `deploy client-key` all take the flag.

## 5. Deploy

Check the plan first, then deploy:

```bash
polypus deploy run --dry-run
polypus deploy run
```

The dry run prints what the deploy would do and changes nothing. The real run pulls the images, starts the gateway and the Tailscale container, then checks `https://polypus-<identifier>.<tailnet>/health` and runs short smoke checks, including a chat through `router/turno`. A good run ends with every smoke line marked `pass`.

The first deploy of a new environment can run past the two-minute health wait while Tailscale sets up the new device. We believe this is the HTTPS certificate being issued, though we have not confirmed it. Run `polypus deploy run` again, and the second run passes.

## 6. Point your tools at your gateway

Use these settings in any tool that speaks the OpenAI API:

| Setting | Value |
| --- | --- |
| Base URL | `https://polypus-<identifier>.<tailnet>/v1` |
| API key | Any text, such as `polypus`. The gateway accepts any key until you lock it. |
| Chat model | `router/turno` |

`/v1/models` lists every other model the gateway allows. Two that are useful beside chat are `openrouter/baai/bge-m3` for embeddings and `openrouter/fish-audio/transcribe-1-pro` for speech to text. Transcripts from the speech model can start with a speaker tag such as `<|speaker:0|>`, so strip it if your tool shows the text as it is.

## Lock the gateway if others share your tailnet

Your tailnet already decides who reaches your gateway, so a gateway that only your own devices can reach needs no key. Lock it when someone else's device is on your tailnet, or when you share the gateway's device with another person in Tailscale, so their tools cannot spend on your OpenRouter key:

```bash
polypus deploy client-key
```

This creates a **client key** inside your running gateway, stores it in your keyring as `POLYPUS_API_KEY`, and then checks that the gateway refuses calls without it. From then on every call needs the key, so put it in your tools' API key setting in place of the placeholder. On a Mac, print the key when a tool asks for it:

```bash
security find-generic-password -s polypus-<identifier> -a POLYPUS_API_KEY -w
```

## Keep it up to date

A new Polypus release reaches you when you install the newer binary and deploy again:

```bash
go install github.com/behaviorengineering/polypus/cmd/polypus@latest
polypus deploy run
```

The binary carries its own image versions, so the deploy moves the whole stack to that release. Your config, secrets, tailnet device and any client key all stay as they are.

The gateway and Switchyard images run as a non-root user, uid and gid 10001. An older image ran as root, so its volumes belong to root. Before the gateway starts, each deploy runs a one-shot `volume-owner` service that hands those volumes to uid 10001. Your gateway's state and failure dumps carry over without any step from you.

## When something goes wrong

| What you see | What to do |
| --- | --- |
| Every model call fails after working for a while | Your key has probably reached its credit limit, or your OpenRouter balance has run out. Raise the limit or add credits on OpenRouter. At Digizoo, the weekly guardrail has probably tripped, and OpenRouter refuses calls until it resets; if normal work trips it, ask in `#chapter-ai` for the limit to be looked at. |
| `<NAME> is set in this shell and differs from keyring service polypus-<identifier>` | Your shell holds a different value from the keyring. Run `unset <NAME>` to use the keyring, or pick a source for the run with `--secrets-from keyring` or `--secrets-from env`. |
| The health check times out on the first deploy | Run `polypus deploy run` again; see step 5. |
| The health check times out later | Check that Tailscale is connected on this computer, then look at the containers with `docker compose -p polypus-<identifier> ps` and `docker compose -p polypus-<identifier> logs gateway`. |
| You want to re-test a running gateway | `polypus deploy smoke` sends the same chat checks without deploying. |
| HyperDX has no traces, Phoenix still does; `polypus deploy smoke-collector` names missing `__hdx_materialized_*` columns | A ClickStack image bump left an old ClickHouse volume. Run `polypus deploy run --dry-run --recreate-hyperdx-clickhouse`, then `polypus deploy run --recreate-hyperdx-clickhouse`. That discards HyperDX traces only; Phoenix, Tailscale and gateway state stay. Do not run `docker compose down -v`. |

## Later, a server of your own

A gateway on a home server or a spare machine stays up when your laptop sleeps. Set it up as a **new environment** with its own identifier, such as `server`, rather than moving your laptop's setup across. Each environment has its own tailnet device and keyring entries, so the two never interfere.

On the server, follow the same steps as its login user. Store the secrets as that user, because Polypus reads them from that user's keyring.

You can deploy a server by hand, or from your own environments repository and pipeline. That repository holds each environment's two files under `envs/<name>/` and a CI job that runs a pinned release:

```bash
go run github.com/behaviorengineering/polypus/cmd/polypus@vX.Y.Z deploy run --config envs/<name>/config.yaml
```

The runner that executes this job must run as the server's login user, not as a system service account, so the job can read that user's keyring. When Polypus publishes a release, change the pinned version in a merge request; its merge deploys the new release. Secrets never go in the repository or in CI variables.

A CI job on a runner with no keyring, such as a Linux runner without a Secret Service, sets `POLYPUS_SECRETS_FROM=env` instead. The deploy then reads each secret from the job's environment only and never touches the keyring. Fill that environment from the runner's own secret store, never from the repository.
