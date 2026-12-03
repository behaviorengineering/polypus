# Polypus documentation

Polypus is an **OpenAI-compatible gateway**: your apps call **one address**, and Polypus routes each call to the right backend. The [README](../README.md) explains why it exists.

## What it does

| Capability | How |
|------------|-----|
| Chat and vision | `POST /v1/chat/completions`, streamed or not, with tools |
| Embeddings | `POST /v1/embeddings` |
| Speech | `POST /v1/audio/speech`, `/v1/audio/transcriptions`, `GET /v1/audio/voices` |
| Batches | `POST /v1/files` and `/v1/batches` over the provider's own batch API |
| SystemOne | A structured evaluation on `POST /v1/systemone`; the model in that call is a **decider** |
| Model catalogue | `GET /v1/models`, with an optional allow list per backend |
| Routers | `model: router/<name>`: stage router, LLM classifier, random, passthrough, fallback |
| Access keys | Optional lock with gateway keys (`polypus admin-key`) |
| Failure dumps | `GET /debug/failures/<trace id>` returns what went wrong, readable by an agent: the failure dump as it is, or `{trace_id, failure, stream_chunks[]}` when a stream also dropped chunks |

`polypus deploy` runs the whole stack with Docker Compose, which includes the gateway, Switchyard, an OTLP collector, Phoenix, HyperDX and Tailscale. **Nothing in the stack publishes a host port.** People reach the gateway at `https://polypus-<identifier>.<tailnet>`, so **only machines on your tailnet** can call it. The binary carries its own stack, so you don't need a Polypus checkout. Each environment is its own compose project, Tailscale host and keyring service, so several can run side by side on one machine.

```bash
polypus deploy init                       # a starting environment under ~/.config/polypus/deploy/
polypus deploy secret set TS_AUTHKEY      # each secret goes to the OS keyring
polypus deploy run --dry-run              # prints the plan; writes nothing
polypus deploy run                        # deploys, then checks health and smoke tests every router
polypus deploy client-key                 # optional: locks the gateway with a client key
```

## Documentation index

- [Quick start](quick-start.md): one message to paste into a coding agent such as Claude Code.
- [Run your own Polypus on your tailnet](setup.md): the same steps by hand, from **an empty machine** to a working gateway.
- [Install a release binary](install.md) to get the `polypus` command.
- [Keys and secrets](security.md) for the keyring, SOPS, and how the deploy chooses a secret.
- [Run Polypus on your machine](run-locally.md) if you are changing the gateway source.
- [Choosing a Switchyard routing type](switchyard/README.md) to pick a router per route.
- [Observability graph catalog](observability-graphs.md) for which charts fit each operator audience and which signals back them.
- [How releases reach binaries and images](releases.md) for release and image tags.
