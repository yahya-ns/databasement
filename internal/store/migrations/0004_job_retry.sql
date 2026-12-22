ALTER TABLE backup_jobs ADD COLUMN next_attempt_at TEXT;

CREATE INDEX IF NOT EXISTS idx_jobs_next_attempt ON backup_jobs(status, next_attempt_at);
