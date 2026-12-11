#!/bin/sh
set -eu
. "$(dirname "$0")/environment.sh"
mkdir -p .local/bin
go build -trimpath -o .local/bin/rollrock .
echo "Built .local/bin/rollrock. Run it from this project folder to keep local state here."
