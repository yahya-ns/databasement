CREATE TABLE IF NOT EXISTS roles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    label TEXT NOT NULL,
    built_in INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS role_abilities (
    role_id INTEGER NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    ability TEXT NOT NULL,
    PRIMARY KEY (role_id, ability)
);

CREATE TABLE IF NOT EXISTS user_abilities (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    ability TEXT NOT NULL,
    PRIMARY KEY (user_id, organization_id, ability)
);

INSERT INTO roles (name, label, built_in, created_at, updated_at) VALUES
    ('admin', 'Admin', 1, strftime('%Y-%m-%dT%H:%M:%SZ','now'), strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    ('member', 'Member', 1, strftime('%Y-%m-%dT%H:%M:%SZ','now'), strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    ('operator', 'Operator', 1, strftime('%Y-%m-%dT%H:%M:%SZ','now'), strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    ('viewer', 'Viewer', 1, strftime('%Y-%m-%dT%H:%M:%SZ','now'), strftime('%Y-%m-%dT%H:%M:%SZ','now'));

INSERT INTO role_abilities (role_id, ability)
SELECT id, 'run-backups' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'download-snapshots' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'delete-snapshots' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'operate-restores' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'use-adminer' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-database-servers' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-volumes' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-agents' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-backup-settings' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-notifications' FROM roles WHERE name = 'admin';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-users' FROM roles WHERE name = 'admin';

INSERT INTO role_abilities (role_id, ability)
SELECT id, 'run-backups' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'download-snapshots' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'delete-snapshots' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'operate-restores' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'use-adminer' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-database-servers' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-volumes' FROM roles WHERE name = 'member';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'manage-agents' FROM roles WHERE name = 'member';

INSERT INTO role_abilities (role_id, ability)
SELECT id, 'run-backups' FROM roles WHERE name = 'operator';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'download-snapshots' FROM roles WHERE name = 'operator';
INSERT INTO role_abilities (role_id, ability)
SELECT id, 'operate-restores' FROM roles WHERE name = 'operator';

ALTER TABLE invitations ADD COLUMN abilities TEXT NOT NULL DEFAULT '[]';
