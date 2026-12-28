#!/bin/sh
# Checks the pinned downloads against their sources
# (docs/dev/development.md#bumping-pinned-versions):
#  - Selkies' .deb (sandboximage/Dockerfile), when gh is there: the pinned
#    SHA-256 are the release assets' digests.
# It also prints the digest ubuntu:24.04 has now next to the pinned one (the
# tag moves with Ubuntu's updates: a difference is an update to take, not an
# error). Needs curl and jq. Downloads are retried; one that still fails is
# reported as UNAVAILABLE, not as a mismatch. Exits 1 on either.
set -eu
cd "$(dirname "$0")/.."
fail=0
bad() { echo "MISMATCH: $*" >&2; fail=1; }
unavailable() { echo "UNAVAILABLE: $*" >&2; fail=1; }
fetch() { curl -fsSL --retry 4 --retry-all-errors --retry-delay 3 "$@"; }
accept='application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
# digest TOKEN_URL MANIFEST_URL: the registry's digest of a tag (its index);
# fails when it cannot be read.
digest() {
  token=$(fetch "$1" | jq -r .token) && [ -n "$token" ] && [ "$token" != null ] || return 1
  d=$(fetch -I -H "Authorization: Bearer $token" -H "Accept: $accept" "$2" | tr -d '\r' | sed -n 's/^[Dd]ocker-[Cc]ontent-[Dd]igest: *//p')
  [ -n "$d" ] && echo "$d"
}

if command -v gh >/dev/null; then
  sv=$(sed -n 's/^ARG SELKIES_VERSION=//p' sandboximage/Dockerfile)
  for a in amd64 arm64; do
    pinned=$(sed -n "s/^ *$sv-$a) want=\([0-9a-f]*\) ;;.*/\1/p" sandboximage/Dockerfile)
    if ! got=$(gh api "repos/selkies-project/selkies/releases/tags/$sv" --jq ".assets[] | select(.name == \"selkies-$sv-ubuntu24.04-$a.deb\") | .digest"); then
      unavailable "selkies $sv's release"
    elif [ "$got" = "sha256:$pinned" ]; then echo "ok   selkies-$sv-ubuntu24.04-$a.deb $pinned"; else bad "selkies-$sv-ubuntu24.04-$a.deb: pinned $pinned, the release has $got"; fi
  done
else
  echo "skip selkies (no gh)"
fi

now=$(digest "https://auth.docker.io/token?service=registry.docker.io&scope=repository:library/ubuntu:pull" "https://registry-1.docker.io/v2/library/ubuntu/manifests/24.04") || now="(unreadable)"
f=sandboximage/Dockerfile
for pinned in $(sed -n 's/^FROM ubuntu:24\.04@\(sha256:[0-9a-f]*\).*/\1/p' "$f" | sort -u); do
  if [ "$pinned" = "$now" ]; then echo "ok   $f ubuntu:24.04@$pinned"; else echo "note $f pins ubuntu:24.04@$pinned; ubuntu:24.04 is now $now (Dependabot proposes the update)"; fi
done
exit $fail
