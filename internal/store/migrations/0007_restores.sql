CREATE TABLE IF NOT EXISTS restores (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    backup_job_id TEXT REFERENCES backup_jobs(id) ON DELETE SET NULL,
    snapshot_id TEXT REFERENCES snapshots(id) ON DELETE SET NULL,
    target_server_id TEXT REFERENCES database_servers(id) ON DELETE SET NULL,
    target_database TEXT NOT NULL DEFAULT '',
    options TEXT NOT NULL DEFAULT '{}',
    triggered_by_user_id INTEGER,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_restores_org ON restores(organization_id, created_at);
CREATE INDEX IF NOT EXISTS idx_restores_job ON restores(backup_job_id);
