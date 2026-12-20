#!/bin/sh
set -eu
cd "$(dirname "$0")"
if [ "${1:-}" = "--test" ]; then
  exec go test -timeout 45s ./...
fi
exec go run . -config "${1:-gateway.json}"
