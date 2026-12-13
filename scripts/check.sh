#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
project="${PANGOLIN_PROJECT:-pangolin-ci-linux}"
exec python3 scripts/verify.py verify --project "$project" --race
