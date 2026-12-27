# The OpenShell gateway (official release binaries). For WSLc the compute
# driver runs on Windows; socat relays the gateway's driver socket to it
# over mutual TLS through host.wslc.internal (Windows' loopback, as WSLc
# relays it). On a Docker-compatible engine (COMPUTE_DRIVER=docker) the
# gateway launches upstream's Docker driver (gateway-docker.toml), a binary of
# its own in /usr/libexec/openshell, where the gateway looks for drivers.
#
# OPENSHELL_TAG picks the release: v0.1.14, or dev for OpenShell's rolling
# build of main. For dev the sandbox and supervisor images are built here
# too (--target sandbox / supervisor), as the official images of main are
# not tagged.
#
# OPENSHELL_PATCH picks the supervisor: release (the release's binary), or
# patched (v0.1.14's source with openshell.patch, built here with Rust; only
# for v0.1.14). The gateway image carries the same supervisor at
# /openshell-supervisor, so it serves as the sandboxes' supervisor image too
# (gateway.PatchedSupervisor).
ARG OPENSHELL_TAG=v0.1.14
ARG OPENSHELL_PATCH=patched

FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391 AS base
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl socat openssh-client publicsuffix \
    && rm -rf /var/lib/apt/lists/*

FROM base AS fetch
ARG OPENSHELL_TAG
# The release for the machine building (amd64 or arm64; also under emulation).
# Each tarball's SHA-256 is pinned here per release and architecture (from the
# release's *-checksums-sha256.txt, docs/dev/development.md#bumping-pinned-versions)
# and checked before it is extracted: the gateway built from them holds every
# provider's credential. A release with no pins fails the build. dev is a
# rolling build with nothing to pin: it is checked only against the checksum
# files published with it (a broken download, not a replaced release).
# The Docker driver is v0.1.12's whatever the tag: later releases publish none
# (it moved to ai-openshell/desktop, which has no release yet; docs/TODO.md).
RUN set -e; base=https://github.com/ai-openshell/openshell/releases/download; mkdir /out /dl; cd /dl; a=$(uname -m); \
    files="$OPENSHELL_TAG/openshell-gateway-$a-unknown-linux-gnu v0.1.12/openshell-driver-docker-$a-unknown-linux-gnu $OPENSHELL_TAG/openshell-$a-unknown-linux-musl $OPENSHELL_TAG/openshell-sandbox-$a-unknown-linux-musl $OPENSHELL_TAG/openshell-supervisor-$a-unknown-linux-gnu"; \
    case "$OPENSHELL_TAG" in \
      v0.1.14) printf '%s\n' \
        'dea9e6ea4c58f6e9fc67146a3da3ed5429ce4c7ffb644521da808f0fe2fcecd5  openshell-gateway-x86_64-unknown-linux-gnu.tar.gz' \
        'b83cc5b7fdc0ffb9ac0e8482e3c809ad9ae7574437b61bec1a394e77206f7219  openshell-gateway-aarch64-unknown-linux-gnu.tar.gz' \
        '227cdf8cc2f02441002e8a4d5a85292acc2ee2dc83446233e6f14f57f64dbfbb  openshell-x86_64-unknown-linux-musl.tar.gz' \
        'e6f350c18270e96a6eea9a1c921b2a76f4280f1ee399f7248118e21bd3b4a1f0  openshell-aarch64-unknown-linux-musl.tar.gz' \
        '6678b6d0df037469099d1a189f537dc07fb6868f8ce79ab0907e20e2382de079  openshell-sandbox-x86_64-unknown-linux-musl.tar.gz' \
        '01b777375b1ac189438a3c5c85c3af51b38d6a2b0db279005619587da429bde6  openshell-sandbox-aarch64-unknown-linux-musl.tar.gz' \
        '371f0954e70cd21ab8fd7d6344caad9fe39ca931e1c6329e0e57f0b43c9bc5c8  openshell-supervisor-x86_64-unknown-linux-gnu.tar.gz' \
        '46b74b304c0062bad8557376b6f21d5230136dcab22688cb7c1efc6c0c2b3b85  openshell-supervisor-aarch64-unknown-linux-gnu.tar.gz' \
        > pinned.sha256 ;; \
      dev) echo "WARNING: OpenShell dev is not pinned; checking it against the checksums published with it"; \
        for p in openshell openshell-gateway openshell-sandbox openshell-supervisor; do curl -fsSL --retry 5 --retry-all-errors "$base/dev/$p-checksums-sha256.txt"; done > pinned.sha256 ;; \
      *) echo "no SHA-256 pinned for OpenShell $OPENSHELL_TAG: add them to internal/openshell/gateway/Dockerfile" >&2; exit 1 ;; \
    esac; \
    printf '%s\n' \
      'ac78851c1913aebde0fa952266f8cdd77515b67941ed3abaa165e81fd4733efc  openshell-driver-docker-x86_64-unknown-linux-gnu.tar.gz' \
      '4e9e7d5cf543296038d632f5d9b785417246a631b7d93c766fc61215632632de  openshell-driver-docker-aarch64-unknown-linux-gnu.tar.gz' \
      >> pinned.sha256; \
    for f in $files; do n=${f#*/}; \
      want=$(awk -v f="$n.tar.gz" '$2 == f || $2 == "*" f { print $1; exit }' pinned.sha256); \
      [ -n "$want" ] || { echo "no SHA-256 for $n.tar.gz ($OPENSHELL_TAG)" >&2; exit 1; }; \
      curl -fsSL --retry 5 --retry-all-errors -o "$n.tar.gz" "$base/$f.tar.gz"; \
      echo "$want  $n.tar.gz" | sha256sum --check --strict - || { echo "$n.tar.gz does not match the pinned SHA-256 $want" >&2; exit 1; }; \
      tar xzf "$n.tar.gz" -C /out; done; \
    cd /; rm -rf /dl; /out/openshell-gateway --version; /out/openshell --version

FROM fetch AS supervisor-release

# v0.1.14's source (the tag's commit) with openshell.patch applied, built as
# the release builds openshell-supervisor (crates' version set to the
# release's, default features, glibc) with the repository's toolchain, 1.95.0.
# rustup-init is pinned by SHA-256 per architecture; rustup checks the
# toolchain itself.
# openshell.patch is the diff of the iwato/v0.1.14 branch of
# github.com/mtsmfm/openshell (2929398f3198) from v0.1.14, regenerated with
#   git diff v0.1.14 2929398f3198642ec7164ab49758c7d276f78200
# (HTTP/2 for opted-in endpoints, routing by method beside WebSocket
# endpoints, a 64 MiB gRPC receive limit in the supervisor's client, and
# the host guard for iwato_open_network).
FROM base AS supervisor-patched
ARG OPENSHELL_TAG
RUN apt-get update && apt-get install -y --no-install-recommends git build-essential clang cmake pkg-config \
    && rm -rf /var/lib/apt/lists/*
RUN set -e; [ "$OPENSHELL_TAG" = v0.1.14 ] || { echo "openshell.patch is for OpenShell v0.1.14, not $OPENSHELL_TAG" >&2; exit 1; }; \
    a=$(uname -m); case "$a" in \
      x86_64) want=5be191e8c70a5007074254cb74d78dbfdd25cd5a61c27de7b8e5410122ec24f4 ;; \
      aarch64) want=a9c168dbea81a84671c6b7a5c1795cb0eb699020110d107ddfca427bd797e697 ;; \
      *) echo "unsupported architecture $a" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --retry 5 --retry-all-errors -o /tmp/rustup-init "https://static.rust-lang.org/rustup/archive/1.29.2/$a-unknown-linux-gnu/rustup-init"; \
    echo "$want  /tmp/rustup-init" | sha256sum --check --strict -; \
    chmod +x /tmp/rustup-init; /tmp/rustup-init -y --no-modify-path --profile minimal --default-toolchain 1.95.0; rm /tmp/rustup-init
ENV PATH=/root/.cargo/bin:$PATH RUSTUP_TOOLCHAIN=1.95.0
WORKDIR /src
# The version is set in Cargo.lock too (only the workspace's crates are at
# 0.0.0), so --locked holds.
RUN git init -q . && git fetch -q --depth 1 https://github.com/ai-openshell/openshell.git 7cccb5afd881b06427c0aa0f053f8e429befd348 \
    && git checkout -q FETCH_HEAD \
    && sed -i 's/^version = "0\.0\.0"$/version = "0.1.14"/' Cargo.toml Cargo.lock \
    && cargo fetch --locked
# The unpatched build, in a layer the patch does not invalidate: a change to
# the patch rebuilds only the crates it touches and those depending on them.
RUN cargo build --release --locked --offline -p openshell-supervisor --bin openshell-supervisor
COPY openshell.patch /tmp/
# OPENSHELL_HTTP2_ENDPOINTS: the destinations offered HTTP/2, iwato-modal's
# endpoints (TestHTTP2EndpointsAreModals); hosts may be patterns.
RUN git apply /tmp/openshell.patch \
    && OPENSHELL_HTTP2_ENDPOINTS=api.modal.com:443,api.modal2.com:443,input-plane.*.modal.com:443 \
       cargo build --release --locked --offline -p openshell-supervisor --bin openshell-supervisor \
    && mkdir /out && cp target/release/openshell-supervisor /out/ \
    && rm -rf target && /out/openshell-supervisor --version

FROM supervisor-${OPENSHELL_PATCH} AS supervisor-bin

# As deploy/docker/Dockerfile.sandbox and Dockerfile.supervisor upstream.
FROM scratch AS sandbox
COPY --from=fetch --chmod=0555 /out/openshell-sandbox /openshell-sandbox
USER 65532:65532
ENTRYPOINT ["/openshell-sandbox"]

FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391 AS supervisor
COPY --from=base /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=base /usr/share/publicsuffix/public_suffix_list.dat /usr/share/publicsuffix/public_suffix_list.dat
COPY --from=supervisor-bin --chmod=0555 /out/openshell-supervisor /openshell-supervisor
USER 65534:65534
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=3 \
    CMD ["/openshell-supervisor", "health", "--socket", "/run/openshell/health.sock"]
ENTRYPOINT ["/openshell-supervisor"]

FROM base AS gateway
COPY --from=fetch /out/openshell-gateway /out/openshell /usr/local/bin/
COPY --from=fetch /out/openshell-driver-docker /usr/libexec/openshell/
COPY --from=supervisor-bin --chmod=0555 /out/openshell-supervisor /openshell-supervisor
COPY gateway.toml gateway-docker.toml entrypoint.sh /etc/openshell/
RUN chmod 0755 /etc/openshell/entrypoint.sh
# The CLI inside this container (wslc container exec ... openshell ...)
# reaches the gateway with the client certificate the entrypoint installs.
ENV OPENSHELL_GATEWAY=iwato OPENSHELL_GATEWAY_ENDPOINT=https://127.0.0.1:17670 OPENSHELL_TELEMETRY_ENABLED=false
ENTRYPOINT ["/etc/openshell/entrypoint.sh"]
