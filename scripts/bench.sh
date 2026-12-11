#!/bin/sh
set -eu
. "$(dirname "$0")/environment.sh"
export GOMAXPROCS="${GOMAXPROCS:-4}"
export GOMEMLIMIT="${GOMEMLIMIT:-512MiB}"
exec go run . bench "$@"
