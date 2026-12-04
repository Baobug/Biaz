#!/bin/sh
# Double-click this file in Finder to start Baiz from a source checkout.
set -eu
cd "$(dirname "$0")"
exec ./scripts/start.sh "$@"
