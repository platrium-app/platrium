# Builds the images of Platrium: engine, worker and conduit. From the root of the repository:
#
#   docker build -f deployment/docker/Dockerfile --target engine -t platrium/engine .
#
# EDITION is community or enterprise. For another platform, add --platform linux/amd64.
# Only Conduit is compiled on the platform that it is for, which is slow if that is emulated.

ARG EDITION=community

# The code of the edition. For the Community Edition, every file under the Enterprise Edition
# License is deleted before anything is built, so none of it can get into an image.
FROM --platform=$BUILDPLATFORM node:24-alpine AS source
ARG EDITION
RUN apk add --no-cache bash
WORKDIR /src
COPY . .
RUN case "$EDITION" in \
      community) \
        .github/enterprise-files.sh > /tmp/enterprise-files && xargs rm < /tmp/enterprise-files && \
        sed -i '/\bee_/d' sdk/_generated/src/apis/mod.rs sdk/_generated/src/models/mod.rs ;; \
      enterprise) ;; \
      *) echo "EDITION is community or enterprise, not '$EDITION'" >&2; exit 1 ;; \
    esac

# The part of the SDK that runs in the browser.
FROM --platform=$BUILDPLATFORM rust:1-alpine AS wasm
ARG EDITION
RUN apk add --no-cache build-base curl && rustup target add wasm32-unknown-unknown
RUN case "$(uname -m)" in \
      aarch64) sum=e17ef0806381c3a0acb9c9ddad643a49facaa5a2ecf657a421d4d8f3357a24b7 ;; \
      x86_64) sum=c09f971ecaed9a2efc80fdcea7a00ef6b53c7fadc8c57d1f61b53a6aa66b668a ;; \
    esac && \
    name="wasm-pack-v0.15.0-$(uname -m)-unknown-linux-musl" && cd /tmp && \
    curl -fsSLO "https://github.com/rustwasm/wasm-pack/releases/download/v0.15.0/$name.tar.gz" && \
    echo "$sum  $name.tar.gz" | sha256sum -c && \
    tar -xzf "$name.tar.gz" && mv "$name/wasm-pack" /usr/local/bin
WORKDIR /src/sdk
# There is none to download that runs here on every platform.
COPY sdk/Cargo.lock .
RUN cargo install --locked wasm-bindgen-cli --version "$(grep -A1 '^name = "wasm-bindgen"$' Cargo.lock | sed -n 's/^version = "\(.*\)"/\1/p')"
COPY --from=source /src/sdk .
RUN --mount=type=cache,id=platrium-cargo,target=/usr/local/cargo/registry \
    --mount=type=cache,id=platrium-wasm,target=target \
    wasm-pack build --target web --out-dir _ffi/wasm --out-name platrium_sdk \
      -- $([ "$EDITION" = enterprise ] || echo --no-default-features)

FROM --platform=$BUILDPLATFORM node:24-alpine AS web
ARG EDITION
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,id=platrium-npm,target=/root/.npm npm ci
COPY --from=source /src/api /src/api
COPY --from=source /src/web .
COPY --from=wasm /src/sdk/_ffi/wasm /src/sdk/_ffi/wasm
ENV PATH=/src/web/node_modules/.bin:$PATH
RUN if [ "$EDITION" = enterprise ]; then export VITE_EDITION=EE; fi && \
    graphql-codegen --config graphql_codegen.ts && tsc -b && vite build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go
ARG EDITION
ARG VERSION=unknown
ARG COMMIT_SHA=unknown
ARG TARGETOS TARGETARCH
RUN apk add --no-cache bash
WORKDIR /src/engine
COPY engine/go.mod engine/go.sum ./
RUN --mount=type=cache,id=platrium-gomod,target=/go/pkg/mod go mod download
COPY --from=source /src/engine .
COPY --from=web /src/web/dist /src/web/dist
RUN --mount=type=cache,id=platrium-gomod,target=/go/pkg/mod \
    --mount=type=cache,id=platrium-gobuild,target=/root/.cache/go-build \
    go generate ./internal/infra/db/... && \
    export CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOFLAGS=-trimpath ENV=production BUILT_BY=docker && \
    ./build.sh $([ "$EDITION" = enterprise ] || echo --ce)
RUN mkdir /data

FROM rust:1-alpine AS rust
RUN apk add --no-cache build-base cmake perl
WORKDIR /src/conduit
COPY --from=source /src/sdk /src/sdk
COPY --from=source /src/conduit .
ARG TARGETARCH
RUN --mount=type=cache,id=platrium-cargo,target=/usr/local/cargo/registry \
    --mount=type=cache,id=platrium-conduit-$TARGETARCH,target=target \
    cargo build --release --locked && cp target/release/platrium-conduit /

# What every image is made of: certificates, time zones, and a user that isn't root. No shell.
FROM gcr.io/distroless/static-debian13:nonroot AS runtime
ARG VERSION=unknown
ARG COMMIT_SHA=unknown
LABEL org.opencontainers.image.source=https://github.com/platrium-app/platrium \
      org.opencontainers.image.version=$VERSION \
      org.opencontainers.image.revision=$COMMIT_SHA
COPY LICENSE LICENSE-ENTERPRISE /licenses/

# Everything that a single engine keeps is in /data, unless the settings say otherwise.
FROM runtime AS engine
COPY --from=go /src/engine/bin/engine /usr/local/bin/platrium-engine
COPY --from=go --chown=nonroot:nonroot /data /data
ENV KV_BADGER_PATH=/data/kv STORAGE_ATTACHEDFS_PATH=/data/files
WORKDIR /data
VOLUME /data
EXPOSE 3000
ENTRYPOINT ["platrium-engine"]

FROM runtime AS worker
COPY --from=go /src/engine/bin/worker /usr/local/bin/platrium-worker
ENTRYPOINT ["platrium-worker"]

FROM runtime AS conduit
COPY --from=rust /platrium-conduit /usr/local/bin/platrium-conduit
EXPOSE 3100
ENTRYPOINT ["platrium-conduit"]
