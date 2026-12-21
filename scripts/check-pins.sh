#!/bin/sh
# Checks the pinned downloads against their sources
# (docs/dev/development.md#bumping-pinned-versions):
#  - OpenShell's runtime images (internal/openshell/wslc/driver.go and
#    internal/openshell/gateway/gateway-docker.toml): the pinned digest is the
#    one quay.io serves for the tag of OpenShellVersion;
#  - OpenShell's release tarballs (internal/openshell/gateway/Dockerfile): the
#    pinned SHA-256 are those of the release's *-checksums-sha256.txt;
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

ver=$(sed -n 's/^\s*OpenShellVersion\s*= "\(.*\)"$/\1/p' internal/openshell/wslc/driver.go)
[ -n "$ver" ] || { echo "no OpenShellVersion in driver.go" >&2; exit 1; }
for name in supervisor sandbox; do
  pinned=$(sed -n "s/^\s*${name}ImageDigest\s*= \"\(.*\)\"$/\1/p" internal/openshell/wslc/driver.go)
  if ! got=$(digest "https://quay.io/v2/auth?service=quay.io&scope=repository:ai-openshell/$name:pull" "https://quay.io/v2/ai-openshell/$name/manifests/$ver"); then
    unavailable "the digest of quay.io/ai-openshell/$name:$ver"
  elif [ "$got" = "$pinned" ]; then echo "ok   quay.io/ai-openshell/$name:$ver@$got"; else bad "quay.io/ai-openshell/$name:$ver is $got, driver.go pins $pinned"; fi
  grep -q "\"quay.io/ai-openshell/$name:$ver@$pinned\"" internal/openshell/gateway/gateway-docker.toml ||
    bad "gateway-docker.toml does not pin quay.io/ai-openshell/$name:$ver@$pinned"
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
published=1
: >"$tmp/raw"
for p in openshell openshell-gateway openshell-sandbox openshell-supervisor; do
  # Into a file of its own: a retry starts it again instead of appending.
  if fetch -o "$tmp/$p.txt" "https://github.com/ai-openshell/openshell/releases/download/v$ver/$p-checksums-sha256.txt"; then
    cat "$tmp/$p.txt" >>"$tmp/raw"
  else
    unavailable "$p-checksums-sha256.txt of v$ver"
    published=0
  fi
done
# The Docker driver comes from the older release the gateway Dockerfile names.
dv=$(sed -n 's|.* \(v[0-9.]*\)/openshell-driver-docker-.*|\1|p' internal/openshell/gateway/Dockerfile)
if fetch -o "$tmp/driver.txt" "https://github.com/ai-openshell/openshell/releases/download/$dv/openshell-checksums-sha256.txt"; then
  grep ' \*\{0,1\}openshell-driver-docker-' "$tmp/driver.txt" >>"$tmp/raw"
else
  unavailable "openshell-checksums-sha256.txt of $dv"
  published=0
fi
sed 's/ \*/  /' "$tmp/raw" >"$tmp/published"
grep -o "'[0-9a-f]\{64\}  openshell[^']*\.tar\.gz'" internal/openshell/gateway/Dockerfile | tr -d "'" >"$tmp/pinned"
[ "$(wc -l <"$tmp/pinned")" -eq 10 ] || bad "the gateway Dockerfile pins $(wc -l <"$tmp/pinned") tarballs, not 10"
if [ $published = 1 ]; then
  while read -r sum file; do
    if grep -qx "$sum  $file" "$tmp/published"; then echo "ok   $file $sum"; else bad "$file: pinned $sum, v$ver publishes $(grep " $file\$" "$tmp/published" | cut -d' ' -f1)"; fi
  done <"$tmp/pinned"
fi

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
for f in sandboximage/Dockerfile internal/openshell/gateway/Dockerfile; do
  for pinned in $(sed -n 's/^FROM ubuntu:24\.04@\(sha256:[0-9a-f]*\).*/\1/p' "$f" | sort -u); do
    if [ "$pinned" = "$now" ]; then echo "ok   $f ubuntu:24.04@$pinned"; else echo "note $f pins ubuntu:24.04@$pinned; ubuntu:24.04 is now $now (Dependabot proposes the update)"; fi
  done
done
exit $fail
