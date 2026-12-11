#!/bin/sh
# A process-local environment. This script never installs or downloads tools.
set -eu
RR_ROOT=$(CDPATH= cd "$(dirname "$0")/.." && pwd)
export GO111MODULE=off
export GOTOOLCHAIN=local
export GOPROXY=off
export GOSUMDB=off
export GOWORK=off
export GOENV=off
export GOFLAGS=
export CGO_ENABLED=0
export GOPATH="$RR_ROOT/.local/go-path"
export GOMODCACHE="$RR_ROOT/.local/no-modules"
export GOCACHE="${RR_GO_CACHE:-$RR_ROOT/.local/go-cache}"
if ! command -v go >/dev/null 2>&1; then
    echo "Go 1.21 or newer must already be installed. No installer is run by this project." >&2
    exit 1
fi
cd "$RR_ROOT"
mkdir -p .local
