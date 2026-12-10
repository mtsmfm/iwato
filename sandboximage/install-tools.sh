#!/bin/sh
# Installs mise and starship, verified by SHA-256. Change versions and
# checksums together. mise lives in a directory dev owns, so `mise
# self-update` works without sudo (until the sandbox is created again).
set -eu
MISE_VERSION=2026.12.2
STARSHIP_VERSION=1.27.0
case "$(uname -m)" in
  x86_64) mt=x64; ms=7eda4e5dbf03d08c435a2dc1bc95c70a2f1e03575584bf3e6faa92afcfdf0fd4
          st=x86_64; ss=10c8eb4cb3b761d9bf59ea828444c2dab36c900b7d69a69e08814b286969df89 ;;
  aarch64) mt=arm64; ms=d39df3a7e7f1afca7200fb930144022e44ba6b5b2cbe29eda18e240877ce4c3f
          st=aarch64; ss=341f5cbf24699fa0b27ec88965ad25f862ea09e15d35a543fd6ffdff1d2aa00d ;;
  *) echo "unsupported architecture" >&2; exit 1 ;;
esac
# fetch FILE URL. On failure it prints the responses' headers: GitHub's
# release assets have answered with an unknown status (618).
fetch() {
  curl -fsSL --retry 5 --retry-all-errors -D /tmp/fetch-headers -o "$1" "$2" || {
    echo "cannot download $2; the last responses:" >&2
    cat /tmp/fetch-headers >&2
    exit 1
  }
  rm -f /tmp/fetch-headers
}
install -d -o dev -g dev /usr/local/lib/mise
fetch /usr/local/lib/mise/mise "https://github.com/jdx/mise/releases/download/v${MISE_VERSION}/mise-v${MISE_VERSION}-linux-${mt}-musl"
echo "${ms}  /usr/local/lib/mise/mise" | sha256sum -c -
chown dev:dev /usr/local/lib/mise/mise
chmod 755 /usr/local/lib/mise/mise
ln -s /usr/local/lib/mise/mise /usr/local/bin/mise
fetch /tmp/starship.tgz "https://github.com/starship/starship/releases/download/v${STARSHIP_VERSION}/starship-${st}-unknown-linux-musl.tar.gz"
echo "${ss}  /tmp/starship.tgz" | sha256sum -c -
tar -xzf /tmp/starship.tgz -C /usr/local/bin starship
chmod 755 /usr/local/bin/starship
rm -f /tmp/starship.tgz
