#!/bin/sh
# Builds the Windows exes and the macOS and Linux binaries into dist/
# (windows-<arch>/iwato.exe, darwin-arm64/iwato, linux-<arch>/iwato).
# Release build by default; --debug keeps the debug option
# (/?font=fallback) for investigating a problem. Neither has the fake
# backend of the browser checks (serve -fake, build tag uitest).
# Images: the exes only pull them (docs/adr/0024). By default they pull the
# images main last published, ghcr.io/mtsmfm/iwato-sandbox:edge
# (.github/workflows/image.yml), when they have none (a newer sandbox image
# only on request). --images REGISTRY makes them pull from REGISTRY, tagged
# with the version or --image-tag TAG (pr-N: a pull request's images); with
# --image-digests iwato-sandbox=sha256:... they pull
# it as tag@digest (release.yml, and build.yml's edge exes).
# --channel edge|release|pr-N --repo OWNER/REPO: the published exes, which
# offer updates from that repository's releases (update.go; pr-N: pull
# request N's pre-release).
set -eu
release="-X main.buildRelease=1"
images=""
registry="" tag="" digests="" channel="" repo=""
while [ $# -gt 0 ]; do
  case "$1" in
    --debug) release="" ;;
    --images) [ $# -ge 2 ] || { echo "--images needs a registry" >&2; exit 2; }; registry=$2; images="-X main.imageRegistry=$2 -X main.imageTag="; shift ;;
    --image-tag) [ $# -ge 2 ] || { echo "--image-tag needs a tag" >&2; exit 2; }; tag=$2; shift ;;
    --image-digests) [ $# -ge 2 ] || { echo "--image-digests needs a list" >&2; exit 2; }; digests=$2; shift ;;
    --channel) [ $# -ge 2 ] || { echo "--channel needs edge, release or pr-N" >&2; exit 2; }; channel=$2; shift ;;
    --repo) [ $# -ge 2 ] || { echo "--repo needs OWNER/REPO" >&2; exit 2; }; repo=$2; shift ;;
    *) echo "usage: $0 [--debug] [--images REGISTRY [--image-tag TAG] [--image-digests NAME=sha256:HEX,...] [--channel edge|release|pr-N --repo OWNER/REPO]]" >&2; exit 2 ;;
  esac
  shift
done
if [ -n "$tag" ]; then
  [ -n "$registry" ] || { echo "--image-tag needs --images" >&2; exit 2; }
  echo "$tag" | grep -Eqx '[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}' || { echo "bad image tag: $tag" >&2; exit 2; }
  images="$images -X main.imageTag=$tag"
fi
if [ -n "$digests" ]; then
  [ -n "$registry" ] || { echo "--image-digests needs --images" >&2; exit 2; }
  for d in $(echo "$digests" | tr ',' ' '); do
    echo "$d" | grep -Eqx 'iwato-sandbox=sha256:[0-9a-f]{64}' || { echo "bad image digest: $d" >&2; exit 2; }
  done
  echo ",$digests" | grep -q ",iwato-sandbox=" || { echo "--image-digests has no iwato-sandbox" >&2; exit 2; }
  images="$images -X main.imageDigests=$digests"
fi
if [ -n "$channel$repo" ]; then
  [ -n "$digests" ] || { echo "--channel needs --image-digests" >&2; exit 2; }
  echo "$channel" | grep -Eqx 'edge|release|pr-[1-9][0-9]{0,8}' || { echo "bad channel: $channel" >&2; exit 2; }
  echo "$repo" | grep -Eqx '[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+' || { echo "bad repo: $repo" >&2; exit 2; }
  images="$images -X main.buildChannel=$channel -X main.buildRepo=$repo"
fi
cd "$(dirname "$0")/.."
# The page shows the commit and build time of the running server.
commit=$(git rev-parse --short=7 HEAD 2>/dev/null || echo unknown)
[ -z "$(git status --porcelain 2>/dev/null)" ] || commit="$commit-dirty"
built=$(date -u +%Y-%m-%dT%H:%M:%SZ)
# Each exe carries iwato-init and iwato-netd for Linux on its own architecture
# (internal/termbin). The targets build in
# parallel, so each exe sees its own ones in internal/termbin/bin/ through a
# go build -overlay, and the files themselves are never written. Each pipeline logs to its own file, printed when it
# ends, so the output does not interleave.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# The page's text files go in compressed, under their own names (web/embed.go).
page=""
for f in $(find web -name '*.html' -o -name '*.js' -o -name '*.css' -o -name '*.svg' -o -name '*.txt'); do
  mkdir -p "$tmp/page/$(dirname "$f")"
  gzip -9nc "$f" >"$tmp/page/$f"
  page="$page,\"$PWD/$f\":\"$tmp/page/$f\""
done
# The macOS build carries the arm64 one: the engine's VM runs Linux on the
# Mac's architecture.
build() {
  os=${1%-*} a=${1#*-}
  out=dist/$1/iwato gui=""
  # Windows: a GUI program in the notification area, without a console window.
  [ "$os" = windows ] && out=$out.exe gui="-H windowsgui"
  bin=$PWD/internal/termbin/bin
  mkdir "$tmp/$1" &&
    CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$tmp/$1/" ./cmd/iwato-init ./cmd/iwato-netd &&
    gzip -9n "$tmp/$1/iwato-init" "$tmp/$1/iwato-netd" || return
  # The rented machines are amd64.
  worker=""
  if [ "$a" != amd64 ]; then
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$tmp/$1/iwato-init-amd64" ./cmd/iwato-init &&
      gzip -9n "$tmp/$1/iwato-init-amd64" || return
    worker=",\"$bin/iwato-init-amd64.gz\":\"$tmp/$1/iwato-init-amd64.gz\""
  fi
  printf '{"Replace":{"%s":"%s","%s":"%s"%s%s}}\n' "$bin/iwato-init.gz" "$tmp/$1/iwato-init.gz" "$bin/iwato-netd.gz" "$tmp/$1/iwato-netd.gz" "$worker" "$page" >"$tmp/overlay-$1.json" &&
    CGO_ENABLED=0 GOOS=$os GOARCH=$a go build -overlay "$tmp/overlay-$1.json" -buildvcs=false -trimpath -ldflags="-s -w $gui -X main.buildCommit=$commit -X main.buildTime=$built $release $images" -o "$out" .
}
targets="windows-amd64 windows-arm64 darwin-arm64 linux-amd64 linux-arm64"
for t in $targets; do
  build $t >"$tmp/log-$t" 2>&1 &
  eval "pid_${t%-*}_${t#*-}=\$!"
done
failed=""
for t in $targets; do
  eval "pid=\$pid_${t%-*}_${t#*-}"
  wait "$pid" || failed="$failed $t"
  cat "$tmp/log-$t" >&2
done
[ -z "$failed" ] || { echo "build failed for:$failed" >&2; exit 1; }
