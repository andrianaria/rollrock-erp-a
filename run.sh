#!/bin/sh
set -eu
RR_ROOT=$(CDPATH= cd "$(dirname "$0")" && pwd)
export GO111MODULE=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOWORK=off GOENV=off CGO_ENABLED=0
export GOFLAGS=
export GOPATH="$RR_ROOT/.local/go-path"
export GOMODCACHE="$RR_ROOT/.local/no-modules"
export GOCACHE="${RR_GO_CACHE:-$RR_ROOT/.local/go-cache}"
cd "$RR_ROOT"
if ! command -v go >/dev/null 2>&1; then
    echo "Go 1.21 or newer must already be installed. Nothing is downloaded automatically." >&2
    exit 1
fi
exec go run . serve "$@"
