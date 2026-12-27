#!/usr/bin/env bash
# Exercise the checkout exactly as a separate downstream Go application.
set -euo pipefail
export GOWORK=off
root=$(cd "$(dirname "$0")/.." && pwd)
export GOTOOLCHAIN=$(cd "$root" && go env GOVERSION)
consumer=$(mktemp -d)
trap 'rm -rf "$consumer"' EXIT
cp "$root/host/consumer_test.go" "$consumer/"
cd "$consumer"
go mod init example.org/embedded
go mod edit -require=github.com/oines/astral@v0.0.0 -replace="github.com/oines/astral=$root"
go mod tidy
# Core must be resolved from the pinned, checksummed module in both builds.
format='{{if .Replace}}replaced{{else}}{{.Version}} {{.Sum}}{{end}}'
actual=$(go list -m -f "$format" github.com/oines/astral-core)
expected=$(cd "$root" && go list -m -f "$format" github.com/oines/astral-core)
echo "Consumer astral-core $actual"
test "$actual" != replaced && test "$actual" = "$expected" || exit 1
go test -count=1 .
