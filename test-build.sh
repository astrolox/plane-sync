#!/usr/bin/env bash

# Check that everything compiles and the tests pass; output goes to dist/test/.

set -euo pipefail

export CGO_ENABLED=0

cd "$(dirname "$0")"

go vet ./...
go test ./...
go build -v -o dist/test/plane-sync ./cmd/plane-sync
echo "Done"
