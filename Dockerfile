# syntax=docker/dockerfile:1

# ---- Frontend build: Svelte SPA is embedded into the Go binary ----
FROM node:22-alpine AS web
WORKDIR /src
COPY web/package.json web/package-lock.json ./web/
RUN npm --prefix web ci --no-audit --no-fund
COPY web ./web
RUN npm --prefix web run build

# ---- Go build ----
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
ARG COMMIT=unknown
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X main.commit=${COMMIT}" \
    -o /out/databasement ./cmd/databasement

# ---- Runtime ----
# Includes database client binaries used by the backup/restore engine:
# MariaDB/MySQL, PostgreSQL, Redis and Firebird. MongoDB Database Tools and
# Microsoft sqlpackage/sqlcmd are not packaged in Debian; provide those
# binaries in a derived image (or use an agent host) if you back up MongoDB
# or Microsoft SQL Server inside the container.
FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        tzdata \
        mariadb-client \
        postgresql-client \
        redis-tools \
        firebird3.0-utils \
    && rm -rf /var/lib/apt/lists/*

RUN useradd --system --uid 10001 --create-home --home-dir /home/databasement databasement \
    && mkdir -p /data \
    && chown databasement:databasement /data

COPY --from=build /out/databasement /usr/local/bin/databasement

USER databasement
ENV DATABASEMENT_ADDR=:2226 \
    DATABASEMENT_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 2226
ENTRYPOINT ["databasement"]
