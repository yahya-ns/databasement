export interface Membership {
  organization_id: string;
  organization_name: string;
  role: string;
}

export interface UserView {
  id: number;
  name: string;
  email: string;
  email_verified_at: string | null;
  is_super_admin: boolean;
  locale: string;
  role: string;
  abilities: string[];
  direct_abilities: string[];
}

export interface InvitationView {
  id: string;
  name: string;
  email: string;
  role: string;
  is_super_admin: boolean;
  expires_at: string;
  accepted_at: string | null;
  invited_by_user_id: number | null;
  created_at: string;
  status: 'pending' | 'expired' | 'accepted';
}

export interface AuthState {
  setup_required: boolean;
  user: UserView | null;
  memberships: Membership[];
  current_organization_id: string;
  current_organization_name: string;
  abilities: string[];
  version: string;
}

export interface APIToken {
  id: string;
  name: string;
  last_used_at: string | null;
  created_at: string;
}

export interface Volume {
  id: string;
  organization_id: string;
  name: string;
  type: string;
  config: Record<string, unknown>;
  created_at: string;
  updated_at: string;
  used_bytes: number;
  snapshot_count: number;
}

export interface Schedule {
  id: string;
  organization_id: string;
  name: string;
  expression: string;
  last_checked_at: string | null;
  created_at: string;
  updated_at: string;
  backup_count: number;
}

export interface Backup {
  id: string;
  organization_id: string;
  database_server_id: string;
  backup_schedule_id: string | null;
  path: string;
  retention_policy: string;
  retention_days: number;
  gfs_keep_daily: number;
  gfs_keep_weekly: number;
  gfs_keep_monthly: number;
  database_selection_mode: string;
  database_names: string[];
  database_include_pattern: string;
  excluded_tables: string[];
  compression_type: string;
  compression_level: number;
  created_at: string;
  updated_at: string;
  schedule?: Schedule;
  volumes: Volume[];
}

export interface SnapshotFile {
  id: string;
  snapshot_id: string;
  volume_id: string | null;
  volume_name: string;
  status: string;
  file_exists: boolean;
  file_verified_at: string | null;
  error: string;
  created_at: string;
}

export interface Snapshot {
  id: string;
  organization_id: string;
  backup_job_id: string | null;
  database_server_id: string | null;
  backup_id: string | null;
  database_name: string;
  database_type: string;
  filename: string;
  file_size: number;
  checksum: string;
  compression_type: string;
  method: string;
  comment: string;
  locked: boolean;
  deleting: boolean;
  metadata: Record<string, unknown>;
  triggered_by_user_id: number | null;
  started_at: string;
  created_at: string;
  server_name: string;
  file_missing: boolean;
  files: SnapshotFile[];
}

export interface VerifySnapshotFilesResult {
  snapshots: number;
  files: number;
  missing_files: number;
  newly_missing: number;
}

export interface DatabaseServer {
  id: string;
  organization_id: string;
  name: string;
  database_type: string;
  host: string;
  port: number;
  username: string;
  has_password: boolean;
  description: string;
  backups_enabled: boolean;
  agent_id: string | null;
  agent_name?: string;
  extra_config: Record<string, unknown>;
  ssh_host?: string;
  ssh_port?: number;
  ssh_username?: string;
  has_ssh_password?: boolean;
  has_ssh_private_key?: boolean;
  notification_trigger: string;
  notification_channel_selection: string;
  notification_channel_ids: string[];
  created_at: string;
  updated_at: string;
  backup?: Backup;
  latest_snapshot?: Snapshot;
  snapshot_count: number;
  backup_count: number;
}

export interface LogEntry {
  ts: string;
  level: string;
  message: string;
  context?: Record<string, unknown>;
}

export interface Job {
  id: string;
  organization_id: string;
  database_server_id: string | null;
  backup_id: string | null;
  snapshot_id: string;
  kind: string;
  status: string;
  trigger_source: string;
  database_name: string;
  filename: string;
  file_size: number;
  checksum: string;
  duration_ms: number;
  error_message: string;
  log_entries?: LogEntry[];
  agent_id: string | null;
  triggered_by_user_id: number | null;
  lease_expires_at: string | null;
  next_attempt_at: string | null;
  attempts: number;
  started_at: string | null;
  completed_at: string | null;
  created_at: string;
  updated_at: string;
  server_name: string;
  server_type: string;
}

export interface Agent {
  id: string;
  organization_id: string;
  name: string;
  version: string;
  commit_hash: string;
  last_heartbeat_at: string | null;
  created_at: string;
  updated_at: string;
  server_count: number;
  status: string;
  online: boolean;
  version_status: string;
  version_label: string;
  needs_update: boolean;
}

export interface DashboardStats {
  servers: number;
  snapshots: number;
  storage_bytes: number;
  jobs_last_24h: number;
  failed_jobs_last_7d: number;
  schedules: number;
}

export interface DailyPoint {
  date: string;
  count: number;
  bytes: number;
}

export interface DashboardData {
  stats: DashboardStats;
  chart: DailyPoint[];
  recent_snapshots: Snapshot[];
  recent_jobs: Job[];
}

export interface RoleInfo {
  id: number;
  name: string;
  label: string;
  built_in: boolean;
  abilities: string[];
  member_count: number;
}

export interface AbilityInfo {
  name: string;
  label: string;
  description: string;
  group: string;
}

export interface RolesResponse {
  roles: RoleInfo[];
  abilities: AbilityInfo[];
  can: { manage: boolean };
}

export interface TestResult {
  success: boolean;
  message: string;
  details?: Record<string, string>;
  duration_ms: number;
}

export interface EnvironmentVariable {
  env: string;
  value: string;
  description: string;
}

export interface ApplicationSettings {
  adminer_enabled: boolean;
}

export interface ApplicationSettingsResponse {
  environment: EnvironmentVariable[];
  settings: ApplicationSettings;
  can: { manage: boolean };
}

export interface BackupSettings {
  job_tries: number;
  job_timeout: number;
  job_backoff: number;
  verify_files: boolean;
  verify_files_cron: string;
  post_backup_script: string | null;
  post_restore_script: string | null;
}

export interface NotificationTypeOption {
  value: string;
  label: string;
}

export interface NotificationChannel {
  id: string;
  organization_id: string;
  name: string;
  type: string;
  type_label: string;
  config: Record<string, unknown>;
  enabled: boolean;
  stored_secrets: string[];
  created_at: string;
  updated_at: string;
}

export interface NotificationChannelsResponse {
  channels: NotificationChannel[];
  types: NotificationTypeOption[];
  can: { manage: boolean };
}

export interface BackupSettingsResponse {
  settings: BackupSettings;
  can: { manage: boolean; manage_post_scripts: boolean };
}

export interface RestoreOptions {
  force_database?: boolean;
  owner_user?: string;
  parallel_restore?: boolean;
}

export interface Restore {
  id: string;
  organization_id: string;
  job_id: string | null;
  snapshot_id: string | null;
  target_server_id: string | null;
  target_database: string;
  options: RestoreOptions;
  triggered_by_user_id: number | null;
  triggered_by_name: string;
  status: string;
  duration_ms: number;
  error_message: string;
  started_at: string | null;
  completed_at: string | null;
  snapshot_database_name: string;
  snapshot_database_type: string;
  snapshot_filename: string;
  target_server_name: string;
  created_at: string;
  updated_at: string;
}

export interface RestorePreview {
  compatible: boolean;
  errors: string[];
  warnings: string[];
  target_database: string;
  can_force_database: boolean;
  can_owner_user: boolean;
  can_parallel_restore: boolean;
  preserves_privileges: boolean;
  custom_format: boolean;
  ownership_statements?: string[];
}
