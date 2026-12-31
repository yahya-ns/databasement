# Databasement v2

A lightweight rewrite of Databasement as a single Go binary: web UI, worker pool, scheduler and remote agent in one executable, backed by SQLite and an embedded Svelte 5 SPA.

The original Laravel application stays at the repository root; everything for the rewrite lives in `v2/`.

## Features

- Database servers: MySQL, MariaDB, PostgreSQL, SQLite, Firebird, Redis/Valkey, MongoDB, Microsoft SQL Server, with optional SSH tunnels.
- Backups with gzip/zstd or 7-Zip AES-256 encrypted (`encrypted`) compression, multiple storage volumes, cron schedules (in-process scheduler), retention policies (`days`, `gfs`, `forever`) and snapshot locking.
- Global backup job retry, backoff and timeout settings with per-attempt logging.
- Post-backup and post-restore hook scripts: global shell scripts run after successful jobs with context environment variables, bounded 60-second execution and output captured in job logs.
- Restore from snapshots with history (`GET /api/v1/restores`, `GET /api/v1/restores/{id}`, `POST /api/v1/restores`, `POST /api/v1/restores/{id}/cancel`, `GET /api/v1/restores/preview`), per-restore options (`force_database` drop & recreate for MySQL/PostgreSQL, `owner_user` PostgreSQL ownership transfer, `parallel_restore` `pg_restore --jobs=4` for custom-format snapshots), job history with logs, live cancellation and download of snapshot archives. `POST /api/v1/snapshots/{id}/restore` also accepts `options`.
- Snapshot file verification: periodic scheduler check and manual trigger (`POST /api/v1/snapshots/verify` or `databasement verify-files`) that checks every stored copy on its volume and flags snapshots whose archive is missing.
- Snapshot search and filters: `GET /api/v1/snapshots` supports `server_id`, `search` (database name, server name/host, filename, comment, snapshot id, database type, method) and `file_missing=true|false`; the Snapshots page exposes the same filters.
- Snapshot deletion: `DELETE /api/v1/snapshots/{id}` and `POST /api/v1/snapshots/bulk-delete` (`ids` or `all_matching` plus list filters, optional `keep_files`) run in the background worker pool. Locked snapshots and snapshots whose backup is still in progress are skipped; files are removed per volume and a volume failure records the error on that copy while keeping the snapshot. The Snapshots page supports row selection, bulk delete and select-all-matching, and `databasement cleanup-snapshots [--dry-run]` removes unlocked snapshots past their retention policy.
- Restore history records each restore with its options, linked job status and target. `POST /api/v1/restores` (or `POST /api/v1/snapshots/{id}/restore` with the same `options` object) validates compatibility before queuing; `GET /api/v1/restores/preview` returns `compatible`, errors/warnings, applicable options, snapshot `preserves_privileges`/`custom_format` flags and PostgreSQL `ownership_statements`. PostgreSQL backups with `dump_privileges` record that flag in snapshot metadata so privilege-preserving snapshots keep object owners; other options follow v1 (MySQL/PostgreSQL drop & recreate, PostgreSQL owner transfer, custom-format parallel restore). Creating or cancelling a restore requires `operate-restores`; reading history is available to every member. The Restores page lists history with cancel and rerun, and the restore modal exposes the options with compatibility warnings.
- Volume storage quotas: each volume can set `config.max_storage_bytes` (optional limit in bytes, with `config.max_storage_notify_only` to warn instead of blocking). Backups that would push a volume past its limit fail before upload with a clear error, never leave partial files, and are not retried; the Volumes page shows usage against the limit.
- Notification channel framework: organization-scoped notification channels with encrypted secrets (`GET`/`POST`/`PUT`/`DELETE /api/v1/notification-channels`, `POST /api/v1/notification-channels/{id}/test`), per-server `notification_trigger` (`all`/`success`/`failure`/`none`) and `notification_channel_selection` (`all`/`selected` + `notification_channel_ids`) routing, and automatic dispatch after local and agent backup/restore jobs. Delivery senders are pluggable per channel type.
- Remote agents: the same binary runs as an agent that claims backup/restore/discover/cleanup jobs and executes them where the database is reachable. A dedicated lighter agent image (`Dockerfile.agent`, published as `<repo>-agent`) is built without the embedded web UI.
- Organizations and roles: global role definitions stored in the database (`admin`, `member`, `operator`, `viewer` built-ins plus custom roles) with runtime-editable ability grants, per-organization role assignment, and per-organization direct user abilities additive on top of the role. `GET /api/v1/roles` (any member) lists roles with abilities/member counts; `POST /api/v1/roles`, `PUT /api/v1/roles/{id}` and `DELETE /api/v1/roles/{id}` are super-admin only (built-in roles are editable but cannot be deleted, roles still assigned to users cannot be deleted); `GET /api/v1/abilities` lists the ability catalogue. User create/update/invitation endpoints accept `abilities` (direct abilities, requiring `manage-users`) and return effective `abilities` plus `direct_abilities`. Configuration → Roles shows the role × ability matrix and the Users form has direct ability toggles. Personal API tokens, session auth and super admins remain supported.
- Password reset and email verification: unauthenticated `POST /api/v1/auth/forgot-password` (always generic, never reveals whether an address exists), `POST /api/v1/auth/reset-password` (one-time token, 60-minute expiry, invalidates existing sessions), `POST /api/v1/auth/verify-email` (one-time token), and authenticated `POST /api/v1/auth/email/verification-notification` to resend. Tokens are stored hashed; emails use the global SMTP config and link to the SPA pages `/reset-password` / `/verify-email` under `DATABASEMENT_APP_URL` (falling back to the request host). New users and changed email addresses receive a verification email; the Login page has a "Forgot your password?" flow and Settings shows verification status.
- User invitations: adding a user without a password (`POST /api/v1/users` or `POST /api/v1/invitations`, requiring `manage-users`) creates a 7-day single-use invitation and emails an `/accept-invitation?token=...` link (also returned once as `invitation_url` in case SMTP is unavailable); `GET /api/v1/invitations` lists them, `POST /api/v1/invitations/{id}/resend` rotates the token and resends, and `DELETE /api/v1/invitations/{id}` cancels. Public `GET /api/v1/auth/invitation?token=...` previews the invited identity and `POST /api/v1/auth/invitation` sets the password, creates the account with the invited role/super-admin flag and signs the user in. Invitation tokens are stored as SHA-256 hashes, expired or accepted tokens are rejected, and existing users/pending invitations for the same email are rejected. The Users page sends invitations, lists pending ones (resend/cancel) and shows the shareable link; `/accept-invitation` completes registration.
- Fully embedded frontend (`web/dist` is compiled into the binary with `go:embed`).

Supported storage volumes are local, Amazon S3/S3-compatible (including MinIO, R2, Spaces and B2), SFTP, FTP (including explicit FTPS via `ssl`), Azure Blob Storage (account name/key or a connection string, both encrypted at rest and never returned by the API; optional `endpoint`/`endpoint_suffix` for Azurite and sovereign clouds) and Google Drive (OAuth2 refresh token; `client_secret` and `refresh_token` are encrypted at rest and never returned by the API). MySQL/PostgreSQL/MSSQL/MongoDB/Redis/Firebird dumps require the matching client binaries (`mysqldump`, `pg_dump`, etc.) on the machine running the job. Encrypted backups additionally require a 7-Zip binary (`7z`/`7zz`/`7za`, overridable via `DATABASEMENT_7Z`); the encryption key comes from `DATABASEMENT_BACKUP_ENCRYPTION_KEY` or, when unset, the application key.

## Requirements

- Go 1.25+ (no CGO needed, SQLite is pure Go via `modernc.org/sqlite`)
- Node.js 20+ and npm for building the frontend
- Database client binaries for the database types you back up or restore. For PostgreSQL, install the client matching each server major (the engine picks `/usr/lib/postgresql/<major>/bin` or `/usr/libexec/postgresql<major>` when available, with a PostgreSQL 16 client used for older servers); a `pg_dump` older than the server aborts with `server version mismatch`.

## Quick start

```bash
cd v2
npm --prefix web ci      # frontend dependencies
npm --prefix web run build
go build -o bin/databasement ./cmd/databasement
./bin/databasement serve
```

Or with the Makefile:

```bash
cd v2
make install
make build
./bin/databasement serve
```

Open http://localhost:2226 and complete the first-run setup form (creates the first super admin and the default organization). The same binary serves the SPA, the JSON API under `/api/v1`, the embedded worker pool and the scheduler; no separate queue worker or cron process is needed.

`web/dist` must exist before `go build` because it is embedded. Use `make build` / `make serve` / `make agent` to rebuild the frontend automatically.

### Container image

The `Dockerfile` builds the SPA, embeds it into the Go binary and produces a runtime image with the MariaDB/MySQL, PostgreSQL (clients 16, 17 and 18 from PGDG), Redis and Firebird client binaries:

```bash
docker build -t databasement .
docker run -d --name databasement -p 2226:2226 -v databasement-data:/data databasement
```

Persist the `/data` volume (it holds the SQLite database and `app.key`). The GitHub Actions workflow (`.github/workflows/container.yml`) runs the tests on every push and pull request, builds multi-arch images (`linux/amd64`, `linux/arm64`) and publishes them to GitHub Container Registry:

- Push to any branch (for example `main`, `master` or a feature branch): publishes `ghcr.io/<owner>/databasement:<sanitized-branch-name>` and a commit SHA tag.
- Push a tag like `v2.0.0`: publishes `ghcr.io/<owner>/databasement:2.0.0`, `2.0` and `latest`.
- Pull requests: builds the image without pushing it.

MongoDB Database Tools and Microsoft `sqlpackage`/`sqlcmd` are not included in the base runtime image; extend the `Dockerfile` or run an agent on a host that provides them if you need those database types.

For frontend development, run `make dev-web` (Vite dev server proxies `/api` to `http://localhost:2226`) alongside `go run ./cmd/databasement serve` with the last built embed for the API.

### Health checks

- `GET /health` (unauthenticated) returns `status`, `version`, `commit` and the SQLite connectivity status.
- `GET /health/debug` (unauthenticated) returns runtime diagnostics: Go version/OS/arch, worker count, scheduler status, data directory, debug flag and global counts of organizations, users, database servers, volumes, snapshots and jobs. It never exposes secrets.

## Configuration

Configuration is read from environment variables. Everything else (users, servers, volumes, schedules) is stored in SQLite.

Runtime application settings live in the SQLite `settings` table and are editable from the **Configuration** page:

- `GET /api/v1/settings/application` (any authenticated member) returns the read-only environment values, the runtime settings (`adminer_enabled`, default `true`) and whether the caller may modify them.
- `PUT /api/v1/settings/application` (super admins only) updates the runtime settings.

Snapshot file verification is configured by the `backup.verify_files` (default `true`) and `backup.verify_files_cron` (default `0 5 * * *`) settings, overridden by the `DATABASEMENT_VERIFY_FILES` and `DATABASEMENT_VERIFY_FILES_CRON` environment variables. The scheduler records its last run in `backup.verify_files_last_run`. `POST /api/v1/snapshots/verify` (requires `manage-backup-settings`) runs a manual check for the caller's organization and returns the number of snapshots, files, missing files and newly missing snapshots.

New accounts and email changes trigger a verification email when SMTP is configured; the verification status is exposed as `email_verified_at` on user responses and can be resent from Settings or `POST /api/v1/auth/email/verification-notification`. Password reset tokens expire after 60 minutes and verification tokens after 24 hours; both are single-use and stored only as SHA-256 hashes. Email links use `DATABASEMENT_APP_URL` when set and otherwise the incoming request host.

Global backup job settings live in the same `settings` table and are editable from the **Configuration → Backup** tab:

- `GET /api/v1/settings/backup` (any authenticated member) returns `job_tries` (default `3`), `job_timeout` (seconds, default `7200`), `job_backoff` (seconds, default `60`), `verify_files` and `verify_files_cron`, plus whether the caller may modify them. Hook scripts (`post_backup_script`, `post_restore_script`) are returned only to super admins and are `null` for everyone else.
- `PUT /api/v1/settings/backup` (requires `manage-backup-settings`) validates and updates the job settings (`job_tries` 1-10, `job_timeout` 60-86400, `job_backoff` 0-3600, valid cron expression). The two hook script fields (max 10000 characters) are only honoured for super admins (`can.manage_post_scripts`); other callers cannot read or overwrite them.
- A failed local backup or restore job is retried up to `job_tries` attempts with `job_backoff` seconds between attempts; each attempt is bounded by `job_timeout` and a timed-out attempt is marked as such in the job logs. Agent jobs with an expired lease are retried following the same tries and backoff.

Hook scripts are global and stored in `settings` as `backup.post_backup_script` and `backup.post_restore_script`. After a successful backup or restore the configured script is saved as `post-backup-script.sh` / `post-restore-script.sh`, prefixed with `#!/bin/sh` and run with `sh` on the host executing the job (server worker or remote agent; the script is included in the agent work order). Each script has a 60-second timeout that kills its process group, its combined stdout/stderr is added to the job log (up to 64 KiB), and a non-zero exit, timeout or failure is logged as a warning without changing the job's completed status.

Notification channels live in the **Configuration → Notifications** tab and are scoped per organization. Channel types are `email`, `slack`, `discord`, `discord_webhook`, `telegram`, `pushover`, `gotify`, `pushplus` and `webhook`; sensitive config fields are encrypted at rest and blanked in API responses (`stored_secrets` lists the secrets that are stored, and blank secrets on update keep their previous value). Each type validates its config on create/update (required fields, email list, endpoint URLs with http/https and no link-local/metadata addresses, Telegram topic ID, PushPlus channel/topic). All nine senders are built in: Slack/Discord/Telegram/Pushover/Gotify/PushPlus/Webhook use the v1 payload formats (Discord/Discord Webhook embeds, Telegram HTML with optional topic and button, Gotify priority 4/8, Pushover priority 0/1, PushPlus HTML with `code` check, signed webhook `X-Webhook-Token`), and Email sends HTML through the global SMTP config below. Endpoint HTTP requests have a 10s timeout and refuse redirects; errors never include webhook URLs/tokens. `GET /api/v1/notification-channels` is available to every member; create, update, delete and `POST /api/v1/notification-channels/{id}/test` require the `manage-notifications` ability. Each database server has notification settings (`notification_trigger` default `failure`, `notification_channel_selection` default `all`, and `notification_channel_ids` when selection is `selected`). Enabled channels matching the server's trigger are notified once when a local or agent backup/restore finishes (final failure only after retries are exhausted); notification errors are logged and never fail the job.

- Backup script variables: `BACKUP_SERVER_ID`, `BACKUP_SERVER_NAME`, `BACKUP_DATABASE_NAME`, `BACKUP_DATABASE_TYPE`, `BACKUP_FILENAME`, `BACKUP_FILE_SIZE`, `BACKUP_CHECKSUM`, `BACKUP_VOLUME_NAME`.
- Restore script variables: `RESTORE_SERVER_ID`, `RESTORE_SERVER_NAME`, `RESTORE_DATABASE_NAME`, `RESTORE_DATABASE_TYPE`, `RESTORE_SOURCE_DATABASE`, `RESTORE_SNAPSHOT_FILENAME`, `RESTORE_VOLUME_NAME`.

| Variable | Default | Description |
|---|---|---|
| `DATABASEMENT_ADDR` | `:2226` | HTTP listen address for the server |
| `DATABASEMENT_DATA_DIR` | `data` | Directory for the SQLite database, generated app key and job temp files |
| `DATABASEMENT_DB_PATH` | `<data dir>/databasement.db` | SQLite database file path |
| `DATABASEMENT_APP_KEY` | generated at `<data dir>/app.key` | 32-byte secret used to encrypt stored credentials, tokens and volume secrets. Accepts 64-char hex, base64, a 32-char string, or any passphrase (hashed with SHA-256). |
| `DATABASEMENT_APP_PREVIOUS_KEYS` | unset | Comma-separated previous application keys still accepted by `databasement reencrypt-secrets` after a key rotation. Remove them once the command reports every value is encrypted with the current key. |
| `DATABASEMENT_BACKUP_ENCRYPTION_KEY` | application key | 7-Zip password for `encrypted` backups and restores. A `base64:` value is decoded and hex-encoded like v1's `BACKUP_ENCRYPTION_KEY`. Changing it makes existing encrypted archives unreadable without the old key. |
| `DATABASEMENT_7Z` | `7z`, `7zz`, `7za` from PATH | Path override for the 7-Zip binary used by `encrypted` compression |
| `DATABASEMENT_WORKERS` | `2` | Number of embedded job worker goroutines (1-32) |
| `DATABASEMENT_UPLOAD_ATTEMPTS` | `3` | Attempts for uploading a backup archive to a volume, retried with exponential backoff |
| `DATABASEMENT_UPLOAD_RETRY_BACKOFF` | `500ms` | Initial retry delay for volume uploads; doubles after each failed attempt |
| `DATABASEMENT_DEBUG` | unset | Set to `true` for debug behavior |
| `DATABASEMENT_URL` | unset | When set, the binary starts in agent mode and needs no database |
| `DATABASEMENT_AGENT_TOKEN` | unset | Agent token created from the Agents page |
| `DATABASEMENT_VERIFY_FILES` | `true` | Enable the scheduled snapshot file verification (overrides `backup.verify_files`) |
| `DATABASEMENT_VERIFY_FILES_CRON` | `0 5 * * *` | Cron expression for scheduled verification (overrides `backup.verify_files_cron`) |
| `DATABASEMENT_APP_URL` | request host | Public base URL used in emailed password reset and verification links (for example `https://backup.example.com`) |
| `DATABASEMENT_MAIL_URL` | unset | Optional SMTP DSN (`smtp://user:pass@host:587?auto_tls=false` or `smtps://...`); overrides host/port/username/password/scheme. Percent-encode special characters in credentials |
| `DATABASEMENT_MAIL_HOST` | `127.0.0.1` | SMTP host for email notification channels |
| `DATABASEMENT_MAIL_PORT` | `2525` | SMTP port (use `465` with `smtps`, `587` with `smtp` STARTTLS, `25` unencrypted) |
| `DATABASEMENT_MAIL_SCHEME` | `smtp` | `smtp` (negotiates STARTTLS when advertised) or `smtps` (implicit TLS) |
| `DATABASEMENT_MAIL_USERNAME` | unset | SMTP username (AUTH PLAIN when set) |
| `DATABASEMENT_MAIL_PASSWORD` | unset | SMTP password |
| `DATABASEMENT_MAIL_FROM_ADDRESS` | `databasement@localhost` | Sender address for notification and account emails |
| `DATABASEMENT_MAIL_FROM_NAME` | `Databasement` | Sender display name |
| `DATABASEMENT_MAIL_TIMEOUT` | `10` | SMTP connection timeout in seconds |

Generating the app key on first start is fine for a single host, but back up `data/app.key` together with the database: stored passwords and volume secrets cannot be decrypted without it. Set `DATABASEMENT_APP_KEY` to manage the key externally.

### Rotating the application key

1. Stop the server (or run the maintenance command against an offline copy of the database).
2. Configure the new key as `DATABASEMENT_APP_KEY` (or replace `data/app.key`) and keep the old key available.
3. Run `databasement reencrypt-secrets --old-key <old-key>` (or set `DATABASEMENT_APP_PREVIOUS_KEYS` to a comma-separated list of old keys). Values encrypted with an old key are re-encrypted with the current key; values already readable with the current key are left alone; values no supplied key can decrypt are left unchanged and make the command fail. Use `--check` to verify without modifying anything: it exits non-zero while stale values remain.
4. Once `databasement reencrypt-secrets --check` succeeds without old keys, start the server with only the new key and remove the old keys.

Re-encryption covers `database_servers.password`, `database_servers.ssh_password`, `database_servers.ssh_private_key`, sensitive fields in `volumes.config` (per volume type) and sensitive fields in `notification_channels.config` (per channel type).

### Agent mode

Create an agent on the **Agents** page to get its token, then run the same binary on the machine that can reach the databases:

```bash
DATABASEMENT_URL=https://databasement.example.com \
DATABASEMENT_AGENT_TOKEN=<token> \
./bin/databasement agent
```

Running `./bin/databasement` with `DATABASEMENT_URL` set (without the `agent` subcommand) selects agent mode automatically. Agents send `X-Databasement-Version` and `X-Databasement-Commit` on every request, register a heartbeat (stored normalized and compared to the server by major.minor, with outdated/legacy badges on the Agents page), advertise their runnable types in `POST /api/v1/agent/jobs/claim` (`job_types`: `backup`, `discover`, `restore`, `cleanup`), claim only pending jobs for servers assigned to them, send lease heartbeats while running and report success/failure. Agents that omit `job_types` are treated as legacy and only receive `backup` and `discover` jobs. Discovery results are reported through `POST /api/v1/agent/jobs/{id}/discovered-databases` (with the legacy `databases` field on ack still accepted), and deletion of a copy the server cannot reach on an agent-backed non-local volume is handed to the agent as a `cleanup` job reporting per-copy outcomes. Cancelling an agent job marks it `cancelled`; the agent stops at its next heartbeat (409) and reports the cancellation. Agents are compatible within the same minor version as the server, so update agents after a minor upgrade.

For containers, a dedicated agent image is published from `Dockerfile.agent` as `ghcr.io/<owner>/databasement-agent` with the same tags as the server image. It omits the frontend build, embedded SPA and curl, and defaults to the `agent` command:

```bash
docker run -d --restart unless-stopped \
  -e DATABASEMENT_URL=https://databasement.example.com \
  -e DATABASEMENT_AGENT_TOKEN=<token> \
  ghcr.io/<owner>/databasement-agent:latest
```

It still bundles the database client binaries (`mariadb-client`, PostgreSQL 16/17/18 clients, `redis-tools`, `firebird3.0-utils`, `p7zip-full`) because the agent runs the same backup/restore engine where the databases are reachable.

### Commands

| Command | Description |
|---|---|
| `databasement` / `databasement serve` | Start web server, embedded workers and scheduler |
| `databasement agent` | Start the remote agent loop |
| `databasement verify-files` | Verify every stored snapshot copy exists on its volume without starting the server |
| `databasement cleanup-snapshots [--dry-run]` | Delete unlocked snapshots past their retention policy without starting the server (alias `cleanup:snapshots`) |
| `databasement backup --backup <id> \| --server <id> \| --org <id>` | Run a backup configuration immediately and synchronously without starting the server (alias `backup:run`); jobs assigned to an agent stay pending for it |
| `databasement reencrypt-secrets [--check] [--previous-key <key>]` | Re-encrypt stored secrets with the current `DATABASEMENT_APP_KEY` after a key rotation, using previous keys from flags or `DATABASEMENT_APP_PREVIOUS_KEYS` (alias `key:reencrypt`); `--check` reports without writing and exits non-zero while values still need a previous key |
| `databasement version` | Print the version and build commit |

All maintenance commands (`verify-files`, `cleanup-snapshots`, `backup`, `reencrypt-secrets`) open the SQLite database directly and never start the HTTP server, worker pool or scheduler. They return a non-zero exit code on failure, and `--help` is available on every command.

Build with `-ldflags "-X main.commit=<sha>"` to stamp the commit hash reported by the API and agent heartbeat.

## Development

```bash
make test        # go test ./...
make lint        # go vet ./... + gofmt check
make build       # build frontend + binary
make clean
```

Tests use `httptest` against a temporary SQLite database and a temp data directory, covering auth/CSRF, the full SQLite backup/restore lifecycle, role/ability authorization, user/super-admin guards, the agent protocol, retention/scheduler helpers, snapshot file verification and the agent client.

## Project layout

```
cmd/databasement/     entrypoint: serve, agent, verify-files, cleanup-snapshots, version
internal/
  api/                HTTP API, session/bearer auth, agent protocol, SPA fallback
  agent/              remote agent client loop
  auth/               password hashing and token helpers
  config/             environment configuration
  cryptox/            AES-256-GCM encryption for stored secrets
  engine/             dump/restore providers, compression, storage volumes, SSH tunnels
  jobs/               embedded workers, scheduler, retention, agent job handling
  model/              domain types, roles/abilities, database types
  store/              SQLite access layer and migrations
web/                  Svelte 5 + Vite + Tailwind/daisyUI SPA (embedded from web/dist)
```
