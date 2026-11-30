# CLAUDE.md

@AGENTS.md

## Claude-specific notes

- Run `gofmt -l .`, `go vet ./...` and `go test -race ./...` before declaring a
  change done, and report failures with their output.
- This repository is public. Before committing, check the diff for anything
  environment-specific (hostnames, domains, non-documentation IPs, usernames,
  home paths); see the rules in AGENTS.md.

## Agent skills

### Issue tracker

Issues are tracked in GitHub Issues for this repo, managed with the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five default triage labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`), each named after its role. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: one `GLOSSARY.md` and `docs/adr/` at the repo root. See `docs/agents/domain.md`.
