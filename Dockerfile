FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS frontend
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM golang:1.25.10-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
COPY Makefile main.go ./
COPY internal/ internal/
COPY web/assets.go web/
COPY --from=frontend /src/web/dist web/dist
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    make -j"$(nproc)" backend OUTPUT=/out/juicefs-console

FROM --platform=$BUILDPLATFORM golang:1.25.10-bookworm AS cli
ARG TARGETARCH
WORKDIR /tmp/cli
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) digest=79648a0a67145bf42ca4e8336578c13a5bbc9a0bd34df340b3b93dac1e975247 ;; \
      arm64) digest=19f72a30d3642a2f7971c8c4a31d2647de62f19520716e85c3a777de5f4c9036 ;; \
      *) echo "Unsupported JuiceFS architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    curl -fLsS --retry 3 -o cli.tar.gz \
      "https://github.com/juicedata/juicefs/releases/download/v1.4.2/juicefs-1.4.2-linux-${TARGETARCH}.tar.gz"; \
    echo "$digest  cli.tar.gz" | sha256sum -c -; \
    tar -xzf cli.tar.gz; install -m 0755 juicefs /usr/local/bin/juicefs

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates fuse3 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=backend /out/juicefs-console /usr/local/bin/juicefs-console
COPY --from=cli /usr/local/bin/juicefs /usr/local/bin/juicefs
EXPOSE 19120
ENTRYPOINT ["/usr/local/bin/juicefs-console"]
CMD ["-config", "/etc/juicefs-console/console.json", "-listen", ":19120", "-tls-cert", "/etc/juicefs-console/tls.crt", "-tls-key", "/etc/juicefs-console/tls.key"]
