#!/bin/sh
# Prints a short hash of the sources of Iwato's sandbox image at HEAD. image.yml
# tags what it publishes with it (main-src-HASH on main, src-HASH for a pull
# request) and skips an image whose tag exists, and the published exes pin
# the images of their own commit by it (image-digests.sh). Only what goes
# into an image counts: a CI-only change does not change its digest, which
# would offer the owners a new image.
set -eu
cd "$(dirname "$0")/.."
case ${1:-} in
  gateway) echo ef082f260e9430ab; exit ;; # the last one, published: until image.yml names it no more
  sandbox) set -- sandboximage cmd/iwato-entrypoint internal/agentsmd internal/termd internal/rootsftp go.mod go.sum scripts/build-entrypoint.sh ;;
  *) echo "usage: $0 gateway|sandbox" >&2; exit 2 ;;
esac
git ls-tree HEAD -- "$@" | sha256sum | cut -c1-16
