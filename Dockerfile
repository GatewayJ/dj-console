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
COPY juicefs/ juicefs/
RUN apt-get update && apt-get install -y --no-install-recommends python3 patch && rm -rf /var/lib/apt/lists/*
COPY web/assets.go web/
COPY --from=frontend /src/web/dist web/dist
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    make -j"$(nproc)" backend cli OUTPUT=/out/juicefs-console CLI_OUTPUT=/out/juicefs

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates fuse3 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=backend /out/juicefs-console /usr/local/bin/juicefs-console
COPY --from=backend /out/juicefs /usr/local/bin/juicefs
COPY --from=backend /src/juicefs/LICENSE /usr/share/doc/juicefs/LICENSE
EXPOSE 19120
ENTRYPOINT ["/usr/local/bin/juicefs-console"]
CMD ["-config", "/etc/juicefs-console/console.json", "-listen", ":19120", "-tls-cert", "/etc/juicefs-console/tls.crt", "-tls-key", "/etc/juicefs-console/tls.key"]
