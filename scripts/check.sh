#!/bin/sh
# Runs the Go gates of CI's Go job, in the same order. CI calls this script,
# so a green local run means those gates pass in CI too. The fuzz and
# benchmark smoke steps stay in CI only, to keep this quick.
#
# The staticcheck and govulncheck versions live only here. Keep each one as a
# literal `go run <module>/cmd/<tool>@<version>` so Renovate can update it.
set -eu

cd "$(dirname "$0")/.."

min_coverage=80

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

step() { printf '==> %s\n' "$1"; }
fail() {
	printf 'check failed: %s\n' "$1" >&2
	exit 1
}

step gofmt
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
	printf '%s\n' "$unformatted" >&2
	fail "gofmt needed on the files above"
fi

step "go vet"
go vet ./... || fail "go vet"

step staticcheck
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./... || fail staticcheck

step govulncheck
go run golang.org/x/vuln/cmd/govulncheck@v1.3.0 ./... || fail govulncheck

step "test (race, coverage)"
go test -race -count=1 -coverprofile="$tmp/coverage.out" -covermode=atomic ./... || fail "go test"

step "coverage gate (internal packages >= ${min_coverage}%)"
go tool cover -func="$tmp/coverage.out" | tail -n 1
grep -v '/cmd/' "$tmp/coverage.out" >"$tmp/coverage.internal.out"
pct="$(go tool cover -func="$tmp/coverage.internal.out" | awk '/^total:/ {sub("%", "", $3); print $3}')"
echo "internal coverage: ${pct}%"
awk -v p="$pct" -v m="$min_coverage" 'BEGIN { exit (p >= m) ? 0 : 1 }' ||
	fail "internal coverage ${pct}% is below ${min_coverage}%"

step "all checks passed"
