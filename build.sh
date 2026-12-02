#!/usr/bin/env bash

set -euo pipefail

export CGO_ENABLED=0

cd "$(dirname "$0")"

echo "building dist/plane-sync"
go build -v -o dist/plane-sync ./cmd/plane-sync
