# AGENTS.md

Guidance for coding agents (and humans) working in this repository.

## What this is

`model-router` is an OpenAI-compatible HTTP proxy that sits in front of one or
more local inference servers and switches which model is loaded based on the
`model` field of each request. Backends that share a resource (for example one
GPU) are put in the same *group*; only one model per group is active at a time,
and the router serialises switches so in-flight requests are never interrupted.

## Layout

```
cmd/model-router/      entry point: flags, signal handling
internal/config/       JSON config schema, defaults, validation
internal/backend/      backend lifecycle drivers (systemd, command, static) and readiness probe
internal/scheduler/    per-group switching queue
internal/proxy/        HTTP routing, field injection, streaming relay, /v1/models
internal/auth/         bearer-token checks
internal/metrics/      Prometheus text-format metrics
internal/server/       wires config into a running server; integration tests live here
nix/module.nix         generic NixOS module
examples/              example configuration
```

## Commands

```sh
scripts/check.sh                     # every Go gate CI runs: gofmt, vet, staticcheck, govulncheck, race tests, coverage
go build ./...                       # build
go test -run Fuzz -fuzz=FuzzParse -fuzztime=30s ./internal/config   # fuzz one target
go test -bench . -run '^$' ./internal/proxy                          # benchmarks
nix build                            # package
nix flake check                      # tests + NixOS module evaluation
docker build -t model-router .       # container image
```

## Rules

- **Standard library only.** Do not add third-party Go modules. This keeps the
  supply chain minimal and the Nix build (`vendorHash = null`) simple. If a
  dependency is ever unavoidable, discuss it first.
- **Nothing environment-specific in the repository.** This is a public project:
  no real hostnames, domains, IP addresses (other than loopback and documentation
  ranges such as `192.0.2.0/24`), usernames, home paths, or personal details in
  code, docs, examples, tests or commit messages. Use `example.org`, `127.0.0.1`
  and placeholder unit names such as `llm-backend.service`. A test in
  `internal/repocheck` enforces the patterns on tracked files. To also check a
  private banned-word list, set `MODEL_ROUTER_BANNED_WORDS_FILE` to it and opt
  in to the pre-commit hook with `git config core.hooksPath .githooks`.
- **Configurable, not hard-coded.** Ports, paths, unit names, model names,
  timeouts and limits come from the config file. Defaults must be safe
  (loopback listen address, bounded body sizes, finite timeouts).
- **Security first.**
  - Never invoke a shell. External commands run via `exec.CommandContext` with
    an argv array; user-controlled values (variants) are validated against the
    config and substituted as whole arguments only.
  - Never log request or response bodies, tokens or `Authorization` headers.
  - Compare secrets with `crypto/subtle`.
  - Every network and process action has a timeout.
- **Performance.** The non-switching request path must not take a global lock
  or re-encode the body unless a field is injected. Responses are streamed
  (`FlushInterval: -1`); never buffer a full upstream response.
- **Tests accompany changes.** New behaviour needs unit tests; anything touching
  request flow needs an integration test in `internal/server`. Run with `-race`.

## Before finishing a change

- Run `scripts/check.sh` before declaring a change done, and report failures
  with their output.
- Commit messages are not scanned: keep them free of environment-specific
  details too.

## Commit style

Conventional Commits: `<type>(<scope>): <summary>`, imperative, at most 72
characters, with a body that explains why. One logical change per commit.
Types: `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`, `ci`, `chore`.

## Agent skills

### Issue tracker

Issues are tracked in GitHub Issues for this repo, managed with the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default triage labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`), each named after its role. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.
