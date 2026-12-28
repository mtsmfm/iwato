#!/bin/sh
# Nothing to build: image.yml and release.yml still call this and pass the
# folder on. It goes with those steps.
set -eu
cd "$(dirname "$0")/.."
mkdir -p sandboximage/_entrypoint
echo unused >sandboximage/_entrypoint/unused
