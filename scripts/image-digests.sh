#!/bin/sh
# Prints the digests of the images of HEAD's sources, as build-exe.sh's
# --image-digests takes them, once image.yml has published them (docs/adr/0044).
# main takes only the images main built (main-src-HASH); any also a pull
# request's (src-HASH), when main has none. Looks TRIES times, a minute apart.
# Usage: REGISTRY=ghcr.io/OWNER scripts/image-digests.sh main|any TRIES
set -eu
case "${1:-} ${2:-}" in
  "main "[1-9]*) prefixes="main-src-" ;;
  "any "[1-9]*) prefixes="main-src- src-" ;;
  *) echo "usage: REGISTRY=ghcr.io/OWNER $0 main|any TRIES" >&2; exit 2 ;;
esac
find_digest() {
  for p in $prefixes; do
    d=$(docker buildx imagetools inspect "$REGISTRY/$1:$p$2" --format '{{json .Manifest}}' 2>/dev/null | jq -r .digest) || true
    if echo "$d" | grep -Eqx 'sha256:[0-9a-f]{64}'; then echo "$d"; return; fi
  done
  return 1
}
digests=""
for name in iwato-gateway iwato-sandbox; do
  hash=$("$(dirname "$0")/image-sources.sh" "${name#iwato-}")
  i=1
  until d=$(find_digest "$name" "$hash"); do
    [ "$i" -lt "$2" ] || { echo "$name of sources $hash is not published (image.yml)" >&2; exit 1; }
    echo "waiting for $name of sources $hash (image.yml)" >&2
    i=$((i + 1))
    sleep 60
  done
  digests="$digests${digests:+,}$name=$d"
done
echo "$digests"
