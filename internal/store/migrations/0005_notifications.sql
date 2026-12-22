CREATE TABLE IF NOT EXISTS notification_channels (
    id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    config TEXT NOT NULL DEFAULT '{}',
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notification_channels_org ON notification_channels(organization_id);

ALTER TABLE database_servers ADD COLUMN notification_trigger TEXT NOT NULL DEFAULT 'failure';
ALTER TABLE database_servers ADD COLUMN notification_channel_selection TEXT NOT NULL DEFAULT 'all';

CREATE TABLE IF NOT EXISTS database_server_notification_channels (
    database_server_id TEXT NOT NULL REFERENCES database_servers(id) ON DELETE CASCADE,
    notification_channel_id TEXT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    PRIMARY KEY (database_server_id, notification_channel_id)
);
CREATE INDEX IF NOT EXISTS idx_ds_notification_channels_channel ON database_server_notification_channels(notification_channel_id);
