CREATE TABLE IF NOT EXISTS organizations (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    is_default INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    email TEXT NOT NULL UNIQUE COLLATE NOCASE,
    password_hash TEXT NOT NULL,
    is_super_admin INTEGER NOT NULL DEFAULT 0,
    locale TEXT NOT NULL DEFAULT 'en',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS organization_user (
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'viewer',
    PRIMARY KEY (organization_id, user_id)
);

CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    organization_id TEXT REFERENCES organizations(id) ON DELETE SET NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);

CREATE TABLE IF NOT EXISTS api_tokens (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    organization_id TEXT REFERENCES organizations(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    last_used_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agents (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    version TEXT NOT NULL DEFAULT '',
    commit_hash TEXT NOT NULL DEFAULT '',
    last_heartbeat_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS database_servers (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    database_type TEXT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    port INTEGER NOT NULL DEFAULT 0,
    username TEXT NOT NULL DEFAULT '',
    password TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    backups_enabled INTEGER NOT NULL DEFAULT 1,
    agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
    extra_config TEXT NOT NULL DEFAULT '{}',
    ssh_host TEXT NOT NULL DEFAULT '',
    ssh_port INTEGER NOT NULL DEFAULT 22,
    ssh_username TEXT NOT NULL DEFAULT '',
    ssh_password TEXT NOT NULL DEFAULT '',
    ssh_private_key TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_servers_org ON database_servers(organization_id);

CREATE TABLE IF NOT EXISTS volumes (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    type TEXT NOT NULL DEFAULT 'local',
    config TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_volumes_org ON volumes(organization_id);

CREATE TABLE IF NOT EXISTS backup_schedules (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    expression TEXT NOT NULL,
    last_checked_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS backups (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    database_server_id TEXT NOT NULL REFERENCES database_servers(id) ON DELETE CASCADE,
    backup_schedule_id TEXT REFERENCES backup_schedules(id) ON DELETE SET NULL,
    path TEXT NOT NULL DEFAULT '',
    retention_policy TEXT NOT NULL DEFAULT 'days',
    retention_days INTEGER NOT NULL DEFAULT 30,
    gfs_keep_daily INTEGER NOT NULL DEFAULT 0,
    gfs_keep_weekly INTEGER NOT NULL DEFAULT 0,
    gfs_keep_monthly INTEGER NOT NULL DEFAULT 0,
    database_selection_mode TEXT NOT NULL DEFAULT 'all',
    database_names TEXT NOT NULL DEFAULT '[]',
    database_include_pattern TEXT NOT NULL DEFAULT '',
    excluded_tables TEXT NOT NULL DEFAULT '[]',
    compression_type TEXT NOT NULL DEFAULT 'gzip',
    compression_level INTEGER NOT NULL DEFAULT 6,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_backups_server ON backups(database_server_id);
CREATE INDEX IF NOT EXISTS idx_backups_schedule ON backups(backup_schedule_id);

CREATE TABLE IF NOT EXISTS backup_volumes (
    backup_id TEXT NOT NULL REFERENCES backups(id) ON DELETE CASCADE,
    volume_id TEXT NOT NULL REFERENCES volumes(id) ON DELETE CASCADE,
    PRIMARY KEY (backup_id, volume_id)
);

CREATE TABLE IF NOT EXISTS backup_jobs (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    database_server_id TEXT REFERENCES database_servers(id) ON DELETE SET NULL,
    backup_id TEXT REFERENCES backups(id) ON DELETE SET NULL,
    snapshot_id TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'backup',
    status TEXT NOT NULL DEFAULT 'pending',
    trigger_source TEXT NOT NULL DEFAULT 'manual',
    database_name TEXT NOT NULL DEFAULT '',
    filename TEXT NOT NULL DEFAULT '',
    file_size INTEGER NOT NULL DEFAULT 0,
    checksum TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    logs TEXT NOT NULL DEFAULT '[]',
    agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
    payload TEXT NOT NULL DEFAULT '{}',
    triggered_by_user_id INTEGER,
    lease_expires_at TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    started_at TEXT,
    completed_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON backup_jobs(status, created_at);
CREATE INDEX IF NOT EXISTS idx_jobs_org ON backup_jobs(organization_id, created_at);
CREATE INDEX IF NOT EXISTS idx_jobs_agent ON backup_jobs(agent_id, status);

CREATE TABLE IF NOT EXISTS snapshots (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    backup_job_id TEXT REFERENCES backup_jobs(id) ON DELETE SET NULL,
    database_server_id TEXT REFERENCES database_servers(id) ON DELETE SET NULL,
    backup_id TEXT REFERENCES backups(id) ON DELETE SET NULL,
    database_name TEXT NOT NULL DEFAULT '',
    database_type TEXT NOT NULL,
    filename TEXT NOT NULL,
    file_size INTEGER NOT NULL DEFAULT 0,
    checksum TEXT NOT NULL DEFAULT '',
    compression_type TEXT NOT NULL DEFAULT 'gzip',
    method TEXT NOT NULL DEFAULT 'manual',
    comment TEXT NOT NULL DEFAULT '',
    locked INTEGER NOT NULL DEFAULT 0,
    metadata TEXT NOT NULL DEFAULT '{}',
    triggered_by_user_id INTEGER,
    started_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_snapshots_org ON snapshots(organization_id, created_at);
CREATE INDEX IF NOT EXISTS idx_snapshots_server ON snapshots(database_server_id);

CREATE TABLE IF NOT EXISTS snapshot_files (
    id TEXT PRIMARY KEY,
    snapshot_id TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    volume_id TEXT REFERENCES volumes(id) ON DELETE SET NULL,
    volume_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'completed',
    file_exists INTEGER NOT NULL DEFAULT 1,
    error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_snapshot_files_snapshot ON snapshot_files(snapshot_id);
CREATE INDEX IF NOT EXISTS idx_snapshot_files_volume ON snapshot_files(volume_id);
