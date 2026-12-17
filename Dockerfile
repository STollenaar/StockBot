# syntax=docker/dockerfile:1.7

# duckdb-go (github.com/duckdb/duckdb-go, DuckDB 2.0) links a precompiled
# DuckDB built against glibc, so the build needs cgo+gcc and the runtime a
# glibc base with libstdc++ (headless-shell is Debian bookworm). The binary is
# linked dynamically: a static binary can't load DuckDB extensions, and the
# quack server needs two.

FROM golang:1.25-bookworm AS builder
WORKDIR /src

ENV CGO_ENABLED=1 \
    GOFLAGS="-trimpath -mod=mod"

RUN apt-get update && apt-get install -y --no-install-recommends \
    gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*

# Cache the module graph separately from the source so editing code doesn't
# re-download dependencies on every build.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags='-s -w' -o /out/stockbot ./cmd

# The read-only database server (see QUACK_LISTEN) needs the quack and httpfs
# extensions, which aren't built into the driver. Install them now with the
# same DuckDB version and platform, so the container never downloads code at
# runtime. Keep the list in step with quackExtensions in
# internal/database/quack.go.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go run ./cmd/duckdb-ext /out/duckdb_extensions quack httpfs


FROM chromedp/headless-shell:140.0.7327.6 AS runtime

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /out/stockbot /app
COPY --from=builder /out/duckdb_extensions /opt/duckdb_extensions

# 9494: read-only DuckDB server (quack), only when QUACK_LISTEN is set.
EXPOSE 9494
ENV DUCKDB_EXTENSION_DIRECTORY=/opt/duckdb_extensions

ENTRYPOINT ["/app"]
