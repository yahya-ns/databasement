# syntax=docker/dockerfile:1

# ---- Frontend build: Svelte SPA is embedded into the Go binary ----
# Build platform-independent assets on the build host instead of emulating
# Node.js for linux/arm64 through QEMU, where npm ci can stall or time out.
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src
COPY web/package.json web/package-lock.json ./web/
RUN npm --prefix web ci --no-audit --no-fund
COPY web ./web
RUN npm --prefix web run build

# ---- Go build ----
# Cross-compile the static binary on the build host for the target platform.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
ARG COMMIT=unknown
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w -X main.commit=${COMMIT}" \
    -o /out/databasement ./cmd/databasement

# ---- Runtime ----
# Includes database client binaries used by the backup/restore engine:
# MariaDB/MySQL, PostgreSQL, Redis and Firebird. MongoDB Database Tools and
# Microsoft sqlpackage/sqlcmd are not packaged in Debian; provide those
# binaries in a derived image (or use an agent host) if you back up MongoDB
# or Microsoft SQL Server inside the container.
FROM debian:bookworm-slim
# PostgreSQL clients are installed from PGDG with every supported major so the
# engine can run pg_dump/pg_restore matching the server version (Debian's
# bookworm package only ships the 15 client). Backing up a newer server with an
# older pg_dump aborts with "server version mismatch".
RUN DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o Acquire::ForceIPv4=true update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && install -d /usr/share/postgresql-common/pgdg \
    && curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc \
        -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc \
    && echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt bookworm-pgdg main" \
        > /etc/apt/sources.list.d/pgdg.list \
    && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o Acquire::ForceIPv4=true update \
    && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o Acquire::ForceIPv4=true install -y --no-install-recommends \
        tzdata \
        mariadb-client \
        postgresql-client-16 \
        postgresql-client-17 \
        postgresql-client-18 \
        redis-tools \
        firebird3.0-utils \
        p7zip-full \
    && rm -rf /var/lib/apt/lists/* \
    && /usr/lib/postgresql/16/bin/pg_dump --version \
    && /usr/lib/postgresql/17/bin/pg_dump --version \
    && /usr/lib/postgresql/18/bin/pg_dump --version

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
