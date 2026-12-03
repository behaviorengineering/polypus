# Keys and secrets

Store deploy secrets with `polypus deploy secret set`. The usual first two are `TS_AUTHKEY` and `OPENROUTER_API_KEY`. Each command asks for the value at a hidden prompt and writes it to the **OS keyring** under the service `polypus-<identifier>`: the macOS Keychain, or Windows Credential Manager.

Always store secrets with this command. A value saved by another tool can carry a stray character that breaks the deploy later. The [setup guide](setup.md) walks through the first two keys in order.

## How the deploy finds a secret

The deploy looks for each secret in **three places**, in order. It checks your shell first, then the keyring, then an optional SOPS file at `~/.config/polypus-<identifier>/secrets.enc.yaml`. The SOPS file only fills a secret that neither of the others holds, and its age key must come from `SOPS_AGE_KEY`, `SOPS_AGE_KEY_FILE` or the SOPS default key file.

A secret in your shell can differ from the one in the keyring, for example when the shell was set up for another environment. The deploy **never picks one silently**. On a terminal it asks which to use for this run. Without a terminal it stops and names the secret.

Choose ahead of time with `--secrets-from env` (this shell only) or `--secrets-from keyring` (the keyring, then the SOPS file), or set `POLYPUS_SECRETS_FROM` to `env` or `keyring`. `deploy run`, `deploy smoke`, `deploy export-env` and `deploy client-key` all take the flag.

If you see `<NAME> is set in this shell and differs from keyring service polypus-<identifier>`, run `unset <NAME>` to use the keyring, or pick a source for the run with `--secrets-from keyring` or `--secrets-from env`.

## CI and runners with no keyring

A CI job on a runner with no keyring, such as a Linux runner without a Secret Service, sets `POLYPUS_SECRETS_FROM=env`. The deploy then reads each secret from the job's environment only and never touches the keyring. Fill that environment from the runner's own secret store. Secrets never go in the repository or in CI variables.
