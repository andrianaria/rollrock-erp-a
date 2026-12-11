#!/bin/sh
set -eu
. "$(dirname "$0")/environment.sh"
if [ -e go.mod ] || [ -e go.sum ]; then
    echo "This distribution is expected to run with modules disabled and no module manifests." >&2
    exit 1
fi
RR_NONSTANDARD=$(go list -deps -f '{{if not .Standard}}{{.Dir}}{{end}}' . | sed '/^$/d')
if [ "$RR_NONSTANDARD" != "$RR_ROOT" ]; then
    echo "Unexpected dependency outside the standard library and project root:" >&2
    echo "$RR_NONSTANDARD" >&2
    exit 1
fi
echo "Verified: only the project root and Go standard-library packages are in the import graph."
go test -count=1 ./...
mkdir -p .local/bin
go build -trimpath -o .local/bin/rollrock .
GOOS=linux GOARCH=amd64 go build -trimpath -o .local/bin/rollrock-linux-amd64 .
echo "Native and Linux amd64 builds passed with modules, proxy and CGo disabled."
