#!/bin/sh
# Installs mise and starship, verified by SHA-256. Change versions and
# checksums together. mise lives in a directory dev owns, so `mise
# self-update` works without sudo (until the sandbox is created again).
set -eu
MISE_VERSION=2026.12.14
STARSHIP_VERSION=1.28.1
case "$(uname -m)" in
  x86_64) mt=x64; ms=46491100ac629d2f9c1419c19c54384d0cc6e1b432a93cca792591dbc7c210a0
          st=x86_64; ss=e37c84a07c3ed34da273934c2474380ddac1f1c67a6593051e8a938b04e3e168 ;;
  aarch64) mt=arm64; ms=c6d5b49b9b11d80c833deb0e41d1230d9d489c6a65d32ea8d988d0c70392d132
          st=aarch64; ss=d75976c3c9dc52da148657e7615ac04f7aa93ae0c87e5c67cd938e252812bdb4 ;;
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
