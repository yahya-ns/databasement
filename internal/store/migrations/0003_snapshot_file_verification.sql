ALTER TABLE snapshot_files ADD COLUMN file_verified_at TEXT;

CREATE INDEX IF NOT EXISTS idx_snapshot_files_exists ON snapshot_files(file_exists);
