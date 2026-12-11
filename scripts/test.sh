#!/bin/sh
set -eu
. "$(dirname "$0")/environment.sh"
go test -count=1 ./...
