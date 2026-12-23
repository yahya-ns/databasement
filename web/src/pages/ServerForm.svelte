<script lang="ts">
  import {
    ArrowLeft,
    Bell,
    CheckCircle2,
    Database,
    KeyRound,
    Plus,
    Save,
    Search,
    ShieldCheck,
    Terminal,
    XCircle,
  } from '@lucide/svelte';
  import PageHeader from '../components/PageHeader.svelte';
  import { api } from '../lib/api';
  import {
    DATABASE_TYPE_LABELS,
    DATABASE_TYPES,
    databaseTypeLabel,
    defaultPort,
    formatBytes,
    identifiesByPath,
    isWholeInstance,
    splitLines,
  } from '../lib/format';
  import { navigate } from '../lib/router.svelte';
  import { app } from '../lib/state.svelte';
  import type { Agent, DatabaseServer, NotificationChannel, Schedule, TestResult, Volume } from '../lib/types';

  interface Props {
    id?: string;
  }

  let { id }: Props = $props();

  let loading = $state(true);
  let loadError = $state('');
  let saving = $state(false);
  let error = $state('');
  let testing = $state(false);
  let testResult = $state<TestResult | null>(null);
  let discovering = $state(false);
  let discoverError = $state('');
  let availableDatabases = $state<string[]>([]);
  let manualDb = $state('');

  let volumes = $state<Volume[]>([]);
  let agents = $state<Agent[]>([]);
  let schedules = $state<Schedule[]>([]);
  let notificationChannels = $state<NotificationChannel[]>([]);

  let name = $state('');
  let description = $state('');
  let databaseType = $state('mysql');
  let agentId = $state('');
  let backupsEnabled = $state(true);
  let notificationTrigger = $state('failure');
  let notificationChannelSelection = $state('all');
  let notificationChannelIds = $state<string[]>([]);

  let host = $state('');
  let port = $state(3306);
  let username = $state('');
  let password = $state('');
  let hasPassword = $state(false);
  let dbPaths = $state('');
  let sslEnabled = $state(false);
  let connectionDatabase = $state('');
  let dumpFormat = $state('');
  let authSource = $state('');
  let dumpFlags = $state('');

  let sshEnabled = $state(false);
  let sshHost = $state('');
  let sshPort = $state(22);
  let sshUsername = $state('');
  let sshPassword = $state('');
  let sshPrivateKey = $state('');
  let hasSshPassword = $state(false);
  let hasSshPrivateKey = $state(false);

  let backupScheduleId = $state('');
  let backupPath = $state('');
  let retentionPolicy = $state('days');
  let retentionDays = $state(30);
  let gfsDaily = $state(0);
  let gfsWeekly = $state(0);
  let gfsMonthly = $state(0);
  let selectionMode = $state('all');
  let selectedDbs = $state<string[]>([]);
  let includePattern = $state('');
  let excludedTables = $state('');
  let compressionType = $state('gzip');
  let compressionLevel = $state(6);
  let selectedVolumeIds = $state<string[]>([]);

  const isEdit = $derived(!!id);
  const pathType = $derived(identifiesByPath(databaseType));
  const wholeInstance = $derived(isWholeInstance(databaseType));
  const maxLevel = $derived(compressionType === 'zstd' ? 19 : 9);
  const showExcludedTables = $derived(['mysql', 'postgres', 'mssql'].includes(databaseType));

  $effect(() => {
    void init(id);
  });

  async function init(serverId: string | undefined) {
    loading = true;
    loadError = '';
    testResult = null;
    try {
      const [volRes, agentRes, schedRes, channelRes] = await Promise.all([
        api.get<{ volumes: Volume[] }>('/api/v1/volumes'),
        api.get<{ agents: Agent[] }>('/api/v1/agents'),
        api.get<{ schedules: Schedule[] }>('/api/v1/schedules'),
        api.get<{ channels: NotificationChannel[] }>('/api/v1/notification-channels'),
      ]);
      volumes = volRes.volumes ?? [];
      agents = agentRes.agents ?? [];
      schedules = schedRes.schedules ?? [];
      notificationChannels = channelRes.channels ?? [];
      if (serverId) {
        const res = await api.get<{ server: DatabaseServer }>(`/api/v1/servers/${encodeURIComponent(serverId)}`);
        applyServer(res.server);
      } else {
        resetForm();
      }
    } catch (err) {
      loadError = err instanceof Error ? err.message : 'Unable to load the server form.';
    } finally {
      loading = false;
    }
  }

  function resetForm() {
    name = '';
    description = '';
    databaseType = 'mysql';
    agentId = '';
    backupsEnabled = true;
    notificationTrigger = 'failure';
    notificationChannelSelection = 'all';
    notificationChannelIds = [];
    host = '';
    port = 3306;
    username = '';
    password = '';
    hasPassword = false;
    dbPaths = '';
    sslEnabled = false;
    connectionDatabase = '';
    dumpFormat = '';
    authSource = '';
    dumpFlags = '';
    sshEnabled = false;
    sshHost = '';
    sshPort = 22;
    sshUsername = '';
    sshPassword = '';
    sshPrivateKey = '';
    hasSshPassword = false;
    hasSshPrivateKey = false;
    backupScheduleId = '';
    backupPath = '';
    retentionPolicy = 'days';
    retentionDays = 30;
    gfsDaily = 0;
    gfsWeekly = 0;
    gfsMonthly = 0;
    selectionMode = 'all';
    selectedDbs = [];
    includePattern = '';
    excludedTables = '';
    compressionType = 'gzip';
    compressionLevel = 6;
    selectedVolumeIds = volumes.length > 0 ? [volumes[0].id] : [];
    availableDatabases = [];
    discoverError = '';
    error = '';
  }

  function applyServer(server: DatabaseServer) {
    name = server.name;
    description = server.description ?? '';
    databaseType = server.database_type;
    agentId = server.agent_id ?? '';
    backupsEnabled = server.backups_enabled;
    notificationTrigger = server.notification_trigger || 'failure';
    notificationChannelSelection = server.notification_channel_selection || 'all';
    notificationChannelIds = [...(server.notification_channel_ids ?? [])];
    host = server.host ?? '';
    port = server.port || defaultPort(server.database_type);
    username = server.username ?? '';
    password = '';
    hasPassword = !!server.has_password;
    const extra = server.extra_config ?? {};
    const paths = Array.isArray(extra.database_names) ? (extra.database_names as unknown[]).map(String) : [];
    dbPaths = paths.join('\n');
    sslEnabled = !!extra.ssl_enabled;
    connectionDatabase = typeof extra.connection_database === 'string' ? extra.connection_database : '';
    dumpFormat = typeof extra.dump_format === 'string' ? extra.dump_format : '';
    authSource = typeof extra.auth_source === 'string' ? extra.auth_source : '';
    dumpFlags = typeof extra.dump_flags === 'string' ? extra.dump_flags : '';

    sshEnabled = !!server.ssh_host;
    sshHost = server.ssh_host ?? '';
    sshPort = server.ssh_port || 22;
    sshUsername = server.ssh_username ?? '';
    sshPassword = '';
    sshPrivateKey = '';
    hasSshPassword = !!server.has_ssh_password;
    hasSshPrivateKey = !!server.has_ssh_private_key;

    const backup = server.backup;
    backupScheduleId = backup?.backup_schedule_id ?? '';
    backupPath = backup?.path ?? '';
    retentionPolicy = backup?.retention_policy || 'days';
    retentionDays = backup?.retention_days || 30;
    gfsDaily = backup?.gfs_keep_daily ?? 0;
    gfsWeekly = backup?.gfs_keep_weekly ?? 0;
    gfsMonthly = backup?.gfs_keep_monthly ?? 0;
    const usesWholeSelection = identifiesByPath(server.database_type) || isWholeInstance(server.database_type);
    selectionMode = usesWholeSelection ? 'all' : backup?.database_selection_mode || 'all';
    selectedDbs = backup?.database_names ? [...backup.database_names] : [];
    includePattern = backup?.database_include_pattern ?? '';
    excludedTables = (backup?.excluded_tables ?? []).join('\n');
    compressionType = backup?.compression_type || 'gzip';
    compressionLevel = backup?.compression_level || (compressionType === 'zstd' ? 3 : 6);
    selectedVolumeIds = (backup?.volumes ?? []).map((v) => v.id);
    if (identifiesByPath(server.database_type) && !dbPaths && selectedDbs.length > 0) {
      dbPaths = selectedDbs.join('\n');
    }
    availableDatabases = [...selectedDbs];
    discoverError = '';
  }

  function onTypeChange(event: Event) {
    databaseType = (event.currentTarget as HTMLSelectElement).value;
    const nextPort = defaultPort(databaseType);
    if (nextPort > 0) {
      port = nextPort;
    }
    testResult = null;
    discoverError = '';
    availableDatabases = [];
    selectedDbs = [];
    if (identifiesByPath(databaseType) || isWholeInstance(databaseType)) {
      selectionMode = 'all';
    }
    if (compressionType === 'zstd' && compressionLevel > 19) {
      compressionLevel = 19;
    }
  }

  function onCompressionTypeChange(event: Event) {
    compressionType = (event.currentTarget as HTMLSelectElement).value;
    if ((compressionType === 'gzip' || compressionType === 'encrypted') && compressionLevel > 9) {
      compressionLevel = 9;
    }
    if (compressionType === 'zstd' && compressionLevel > 19) {
      compressionLevel = 19;
    }
  }

  function onRetentionPolicyChange(event: Event) {
    retentionPolicy = (event.currentTarget as HTMLSelectElement).value;
    if (retentionPolicy === 'gfs' && gfsDaily + gfsWeekly + gfsMonthly === 0) {
      gfsDaily = 7;
      gfsWeekly = 4;
      gfsMonthly = 6;
    }
  }

  function buildExtraConfig(): Record<string, unknown> {
    const extra: Record<string, unknown> = {};
    if (pathType) {
      extra.database_names = splitLines(dbPaths);
    }
    if (['mysql', 'postgres', 'redis'].includes(databaseType)) {
      extra.ssl_enabled = sslEnabled;
    }
    if (databaseType === 'postgres') {
      if (connectionDatabase.trim()) {
        extra.connection_database = connectionDatabase.trim();
      }
      if (dumpFormat) {
        extra.dump_format = dumpFormat;
      }
    }
    if (databaseType === 'mongodb' && authSource.trim()) {
      extra.auth_source = authSource.trim();
    }
    if (['mysql', 'postgres', 'redis', 'mongodb', 'mssql'].includes(databaseType) && dumpFlags.trim()) {
      extra.dump_flags = dumpFlags.trim();
    }
    return extra;
  }

  function buildPayload(): Record<string, unknown> {
    const sqlite = databaseType === 'sqlite';
    const dbNames = pathType ? splitLines(dbPaths) : selectionMode === 'selected' ? selectedDbs : [];
    const ssh = sshEnabled
      ? {
          host: sshHost.trim(),
          port: Number(sshPort) || 22,
          username: sshUsername.trim(),
          password: sshPassword,
          private_key: sshPrivateKey,
        }
      : { host: '', port: 22, username: '', password: '', private_key: '' };
    const backup = {
      backup_schedule_id: backupScheduleId || null,
      path: backupPath.trim(),
      retention_policy: retentionPolicy,
      retention_days: Number(retentionDays) || 0,
      gfs_keep_daily: Number(gfsDaily) || 0,
      gfs_keep_weekly: Number(gfsWeekly) || 0,
      gfs_keep_monthly: Number(gfsMonthly) || 0,
      database_selection_mode: pathType || wholeInstance ? 'all' : selectionMode,
      database_names: dbNames,
      database_include_pattern: selectionMode === 'pattern' ? includePattern.trim() : '',
      excluded_tables: splitLines(excludedTables),
      compression_type: compressionType,
      compression_level: Number(compressionLevel) || (compressionType === 'zstd' ? 3 : 6),
      volume_ids: selectedVolumeIds,
    };
    return {
      ...(id ? { id } : {}),
      name: name.trim(),
      description: description.trim(),
      database_type: databaseType,
      host: sqlite ? '' : host.trim(),
      port: sqlite ? 0 : Number(port) || 0,
      username: sqlite ? '' : username.trim(),
      password: sqlite ? '' : password,
      backups_enabled: backupsEnabled,
      agent_id: agentId || null,
      notification_trigger: notificationTrigger,
      notification_channel_selection: notificationChannelSelection,
      notification_channel_ids: notificationChannelSelection === 'selected' ? notificationChannelIds : [],
      extra_config: buildExtraConfig(),
      ssh,
      backup,
    };
  }

  async function testConnection() {
    testing = true;
    testResult = null;
    try {
      testResult = await api.post<TestResult>('/api/v1/servers/test', buildPayload());
    } catch (err) {
      app.notifyError(err);
    } finally {
      testing = false;
    }
  }

  async function discoverDatabases() {
    if (agentId) {
      discoverError = 'Databases on agent-backed servers are discovered during a backup run.';
      return;
    }
    discovering = true;
    discoverError = '';
    try {
      const res = await api.post<{ databases: string[] }>('/api/v1/servers/discover', buildPayload());
      availableDatabases = res.databases ?? [];
      if (availableDatabases.length === 0) {
        discoverError = 'No databases were found on the server.';
      }
    } catch (err) {
      discoverError = err instanceof Error ? err.message : 'Unable to discover databases.';
    } finally {
      discovering = false;
    }
  }

  function toggleVolume(volumeId: string) {
    selectedVolumeIds = selectedVolumeIds.includes(volumeId)
      ? selectedVolumeIds.filter((v) => v !== volumeId)
      : [...selectedVolumeIds, volumeId];
  }

  function toggleNotificationChannel(channelId: string) {
    notificationChannelIds = notificationChannelIds.includes(channelId)
      ? notificationChannelIds.filter((id) => id !== channelId)
      : [...notificationChannelIds, channelId];
  }

  function toggleDatabase(db: string) {
    selectedDbs = selectedDbs.includes(db) ? selectedDbs.filter((d) => d !== db) : [...selectedDbs, db];
  }

  function addManualDb() {
    const value = manualDb.trim();
    if (!value) {
      return;
    }
    if (!availableDatabases.includes(value)) {
      availableDatabases = [...availableDatabases, value];
    }
    if (!selectedDbs.includes(value)) {
      selectedDbs = [...selectedDbs, value];
    }
    manualDb = '';
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    saving = true;
    try {
      const payload = buildPayload();
      if (id) {
        await api.put(`/api/v1/servers/${encodeURIComponent(id)}`, payload);
        app.toast('Database server updated.');
      } else {
        await api.post('/api/v1/servers', payload);
        app.toast('Database server created.');
      }
      navigate('/servers');
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to save the database server.';
      app.notifyError(err);
    } finally {
      saving = false;
    }
  }
</script>

<div class="space-y-6">
  <div>
    <button type="button" class="btn btn-ghost btn-xs mb-2 -ml-2 gap-1 text-base-content/60" onclick={() => navigate('/servers')}>
      <ArrowLeft size={14} /> Back to servers
    </button>
    <PageHeader
      title={isEdit ? 'Edit database server' : 'Add database server'}
      description={isEdit ? 'Update the connection details, backup configuration and retention for this server.' : 'Connect a database and configure how its backups are stored and retained.'}
    />
  </div>

  {#if loadError}
    <div class="alert alert-error"><span>{loadError}</span></div>
  {:else if loading}
    <div class="flex items-center gap-3 py-16 text-base-content/60">
      <span class="loading loading-spinner loading-md"></span> Loading…
    </div>
  {:else}
    <form onsubmit={save} class="space-y-6">
      {#if error}
        <div class="alert alert-error"><span>{error}</span></div>
      {/if}

      <div class="grid grid-cols-1 gap-6 xl:grid-cols-2">
        <div class="space-y-6">
          <!-- General -->
          <section class="card border border-base-300 bg-base-100 shadow-sm">
            <div class="card-body gap-4">
              <div class="flex items-center gap-2">
                <Database size={18} class="text-primary" />
                <h2 class="font-semibold">General</h2>
              </div>

              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Name</span>
                <input class="input input-bordered w-full" type="text" bind:value={name} placeholder="Production MySQL" required maxlength="255" />
              </label>

              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Description</span>
                <input class="input input-bordered w-full" type="text" bind:value={description} placeholder="Optional note about this server" />
              </label>

              <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">Database type</span>
                  <select class="select select-bordered w-full" bind:value={databaseType} onchange={onTypeChange}>
                    {#each DATABASE_TYPES as type (type)}
                      <option value={type}>{DATABASE_TYPE_LABELS[type]}</option>
                    {/each}
                  </select>
                </label>

                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">Backup runner</span>
                  <select class="select select-bordered w-full" bind:value={agentId}>
                    <option value="">Local (this server)</option>
                    {#each agents as agent (agent.id)}
                      <option value={agent.id}>{agent.name}{agent.online ? '' : ' (offline)'}</option>
                    {/each}
                  </select>
                </label>
              </div>

              <label class="flex cursor-pointer items-center justify-between gap-3 rounded-box bg-base-200/60 px-4 py-3">
                <span>
                  <span class="block text-sm font-medium">Backups enabled</span>
                  <span class="block text-xs text-base-content/60">Disable to pause manual and scheduled backups for this server.</span>
                </span>
                <input type="checkbox" class="toggle toggle-primary" bind:checked={backupsEnabled} />
              </label>
            </div>
          </section>

          <!-- Connection -->
          <section class="card border border-base-300 bg-base-100 shadow-sm">
            <div class="card-body gap-4">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex items-center gap-2">
                  <KeyRound size={18} class="text-primary" />
                  <h2 class="font-semibold">Connection</h2>
                </div>
                <button type="button" class="btn btn-outline btn-sm" onclick={testConnection} disabled={testing}>
                  {#if testing}
                    <span class="loading loading-spinner loading-xs"></span>
                  {:else}
                    <ShieldCheck size={15} />
                  {/if}
                  Test connection
                </button>
              </div>

              {#if databaseType === 'sqlite'}
                <p class="text-xs text-base-content/60">
                  SQLite databases are local files on the server or agent. Add one absolute file path per line.
                </p>
              {:else}
                <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
                  <label class="form-control sm:col-span-2">
                    <span class="label-text mb-1 block text-sm font-medium">Host</span>
                    <input
                      class="input input-bordered w-full font-mono text-sm"
                      type="text"
                      bind:value={host}
                      placeholder={databaseType === 'mysql' || databaseType === 'postgres' ? 'db.example.com or /var/run/…sock' : 'db.example.com'}
                      required
                    />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Port</span>
                    <input class="input input-bordered w-full font-mono text-sm" type="number" min="1" max="65535" bind:value={port} />
                  </label>
                </div>

                <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Username</span>
                    <input class="input input-bordered w-full" type="text" bind:value={username} autocomplete="off" />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Password</span>
                    <input
                      class="input input-bordered w-full"
                      type="password"
                      bind:value={password}
                      autocomplete="new-password"
                      placeholder={isEdit && hasPassword ? 'Leave blank to keep current password' : ''}
                    />
                  </label>
                </div>
              {/if}

              {#if pathType}
                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">
                    {databaseType === 'sqlite' ? 'Database file paths' : 'Database file paths (database names)'}
                  </span>
                  <textarea
                    class="textarea textarea-bordered min-h-24 w-full font-mono text-sm"
                    bind:value={dbPaths}
                    placeholder={'/var/lib/databases/app.db\n/var/lib/databases/reporting.db'}
                    spellcheck="false"
                  ></textarea>
                  <span class="mt-1 text-xs text-base-content/60">One database file path per line. Each path is backed up as its own snapshot.</span>
                </label>
              {/if}

              {#if databaseType === 'mysql' || databaseType === 'postgres' || databaseType === 'redis'}
                <label class="flex cursor-pointer items-center gap-3">
                  <input type="checkbox" class="checkbox checkbox-primary checkbox-sm" bind:checked={sslEnabled} />
                  <span class="text-sm">Require SSL/TLS for connections</span>
                </label>
              {/if}

              {#if databaseType === 'postgres'}
                <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Maintenance database</span>
                    <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={connectionDatabase} placeholder="postgres" />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Dump format</span>
                    <select class="select select-bordered w-full" bind:value={dumpFormat}>
                      <option value="">Plain SQL</option>
                      <option value="custom">Custom (pg_dump archive)</option>
                    </select>
                  </label>
                </div>
              {/if}

              {#if databaseType === 'mongodb'}
                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">Authentication database</span>
                  <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={authSource} placeholder="admin" />
                </label>
              {/if}

              {#if ['mysql', 'postgres', 'redis', 'mongodb', 'mssql'].includes(databaseType)}
                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">Extra dump flags</span>
                  <input
                    class="input input-bordered w-full font-mono text-sm"
                    type="text"
                    bind:value={dumpFlags}
                    placeholder="Optional flags passed to the dump tool"
                  />
                </label>
              {/if}

              {#if testResult}
                <div class="alert {testResult.success ? 'alert-success' : 'alert-error'} alert-soft text-sm">
                  {#if testResult.success}
                    <CheckCircle2 size={18} />
                  {:else}
                    <XCircle size={18} />
                  {/if}
                  <div>
                    <div class="font-medium">{testResult.success ? 'Connection successful' : 'Connection failed'}</div>
                    {#if testResult.message}<div class="text-xs opacity-80">{testResult.message}</div>{/if}
                    {#if testResult.duration_ms}<div class="text-xs opacity-60">Took {testResult.duration_ms}ms</div>{/if}
                  </div>
                </div>
              {/if}
            </div>
          </section>

          <!-- SSH tunnel -->
          <section class="card border border-base-300 bg-base-100 shadow-sm">
            <div class="card-body gap-4">
              <label class="flex cursor-pointer items-center justify-between gap-3">
                <span class="flex items-center gap-2">
                  <Terminal size={18} class="text-primary" />
                  <span>
                    <span class="block font-semibold">SSH tunnel</span>
                    <span class="block text-xs font-normal text-base-content/60">Connect through a jump host using a password or private key.</span>
                  </span>
                </span>
                <input type="checkbox" class="toggle toggle-primary toggle-sm" bind:checked={sshEnabled} />
              </label>

              {#if sshEnabled}
                <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
                  <label class="form-control sm:col-span-2">
                    <span class="label-text mb-1 block text-sm font-medium">SSH host</span>
                    <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={sshHost} placeholder="bastion.example.com" required />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">SSH port</span>
                    <input class="input input-bordered w-full font-mono text-sm" type="number" min="1" max="65535" bind:value={sshPort} />
                  </label>
                </div>
                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">SSH username</span>
                  <input class="input input-bordered w-full" type="text" bind:value={sshUsername} autocomplete="off" required />
                </label>
                <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">SSH password</span>
                    <input
                      class="input input-bordered w-full"
                      type="password"
                      bind:value={sshPassword}
                      autocomplete="new-password"
                      placeholder={isEdit && hasSshPassword ? 'Leave blank to keep current password' : ''}
                    />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Or private key</span>
                    <textarea
                      class="textarea textarea-bordered min-h-20 w-full font-mono text-xs"
                      bind:value={sshPrivateKey}
                      placeholder={isEdit && hasSshPrivateKey ? 'Leave blank to keep current private key' : '-----BEGIN OPENSSH PRIVATE KEY-----'}
                      spellcheck="false"
                    ></textarea>
                  </label>
                </div>
              {/if}
            </div>
          </section>

          <section class="card border border-base-300 bg-base-100 shadow-sm">
            <div class="card-body gap-4">
              <div class="flex items-center gap-2">
                <Bell size={18} class="text-primary" />
                <div>
                  <h2 class="font-semibold">Notifications</h2>
                  <p class="text-xs text-base-content/60">Send alerts for this server's backup and restore jobs.</p>
                </div>
              </div>

              <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Notify on</span>
                  <select class="select select-bordered w-full" bind:value={notificationTrigger}>
                    <option value="failure">Failure only</option>
                    <option value="success">Success only</option>
                    <option value="all">All events</option>
                    <option value="none">None</option>
                  </select>
                </label>
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Channels</span>
                  <select class="select select-bordered w-full" bind:value={notificationChannelSelection}>
                    <option value="all">All channels</option>
                    <option value="selected">Selected channels</option>
                  </select>
                </label>
              </div>

              {#if notificationChannelSelection === 'selected'}
                {#if notificationChannels.length === 0}
                  <div class="alert alert-info alert-soft text-sm">
                    <span>No notification channels configured yet. Add one on the Configuration → Notifications tab.</span>
                  </div>
                {:else}
                  <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {#each notificationChannels as channel (channel.id)}
                      <label class="flex cursor-pointer items-center gap-2 rounded-box border border-base-300 p-2 text-sm">
                        <input
                          type="checkbox"
                          class="checkbox checkbox-primary checkbox-sm"
                          checked={notificationChannelIds.includes(channel.id)}
                          onchange={() => toggleNotificationChannel(channel.id)}
                        />
                        <span class="truncate">{channel.name}</span>
                        {#if !channel.enabled}
                          <span class="badge badge-ghost badge-xs">disabled</span>
                        {/if}
                      </label>
                    {/each}
                  </div>
                {/if}
              {/if}
            </div>
          </section>
        </div>

        <!-- Backup configuration column -->
        <div class="space-y-6">
          <section class="card border border-base-300 bg-base-100 shadow-sm">
            <div class="card-body gap-4">
              <div class="flex items-center gap-2">
                <Save size={18} class="text-primary" />
                <h2 class="font-semibold">Backup configuration</h2>
              </div>

              <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Schedule</span>
                  <select class="select select-bordered w-full" bind:value={backupScheduleId}>
                    <option value="">Manual only</option>
                    {#each schedules as schedule (schedule.id)}
                      <option value={schedule.id}>{schedule.name} ({schedule.expression})</option>
                    {/each}
                  </select>
                </label>
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Backup path prefix</span>
                  <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={backupPath} placeholder="optional folder prefix" />
                </label>
              </div>

              <div>
                <span class="label-text mb-2 block text-sm font-medium">Storage volumes</span>
                {#if volumes.length === 0}
                  <div class="alert alert-warning alert-soft text-sm">
                    <span>No volumes exist yet. Create a local storage volume first, then attach it here.</span>
                  </div>
                  <button type="button" class="btn btn-outline btn-sm mt-2" onclick={() => navigate('/volumes')}>Manage volumes</button>
                {:else}
                  <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {#each volumes as volume (volume.id)}
                      <label class="flex cursor-pointer items-center gap-3 rounded-box border border-base-300 px-3 py-2 hover:bg-base-200/50">
                        <input
                          type="checkbox"
                          class="checkbox checkbox-primary checkbox-sm"
                          checked={selectedVolumeIds.includes(volume.id)}
                          onchange={() => toggleVolume(volume.id)}
                        />
                        <span class="min-w-0">
                          <span class="block truncate text-sm font-medium">{volume.name}</span>
                          <span class="block truncate text-xs text-base-content/50">
                            {volume.type} · {formatBytes(volume.used_bytes)} used
                          </span>
                        </span>
                      </label>
                    {/each}
                  </div>
                  <span class="mt-1 block text-xs text-base-content/60">The archive is written to every selected volume.</span>
                {/if}
              </div>

              <div class="divider my-1"></div>

              <div class="space-y-3">
                <div class="text-sm font-medium">Databases to back up</div>
                {#if pathType}
                  <p class="text-xs text-base-content/60">Every database file path listed in the connection settings is backed up.</p>
                {:else if wholeInstance}
                  <p class="text-xs text-base-content/60">The whole {databaseTypeLabel(databaseType)} instance is backed up as a single snapshot.</p>
                {:else}
                  <div class="join">
                    <button type="button" class="btn join-item btn-sm {selectionMode === 'all' ? 'btn-primary' : ''}" onclick={() => (selectionMode = 'all')}>All databases</button>
                    <button type="button" class="btn join-item btn-sm {selectionMode === 'selected' ? 'btn-primary' : ''}" onclick={() => (selectionMode = 'selected')}>Selected databases</button>
                    <button type="button" class="btn join-item btn-sm {selectionMode === 'pattern' ? 'btn-primary' : ''}" onclick={() => (selectionMode = 'pattern')}>Pattern</button>
                  </div>

                  {#if agentId && selectionMode !== 'selected'}
                    <p class="text-xs text-base-content/60">
                      This server is backed by an agent. Databases are discovered during the backup run and each match becomes its own snapshot.
                    </p>
                  {/if}

                  {#if selectionMode === 'all'}
                    <p class="text-xs text-base-content/60">
                      All databases on the server are backed up, one job per database.
                    </p>
                  {:else if selectionMode === 'pattern'}
                    <label class="form-control w-full">
                      <span class="label-text mb-1 block text-sm font-medium">Database include pattern</span>
                      <input
                        class="input input-bordered w-full font-mono text-sm"
                        type="text"
                        bind:value={includePattern}
                        placeholder="^app_"
                        spellcheck="false"
                      />
                      <span class="mt-1 text-xs text-base-content/60">Case-insensitive regular expression matched against database names.</span>
                    </label>
                  {:else}
                    <div class="flex flex-wrap items-center gap-2">
                      <button type="button" class="btn btn-outline btn-sm" onclick={discoverDatabases} disabled={discovering || !!agentId}>
                        {#if discovering}
                          <span class="loading loading-spinner loading-xs"></span>
                        {:else}
                          <Search size={14} />
                        {/if}
                        Discover databases
                      </button>
                      <span class="text-xs text-base-content/60">{selectedDbs.length} selected</span>
                    </div>
                    {#if agentId}
                      <p class="text-xs text-base-content/60">Type database names manually for agent-backed servers.</p>
                    {/if}
                    {#if discoverError}
                      <div class="alert alert-warning alert-soft text-xs"><span>{discoverError}</span></div>
                    {/if}
                    {#if availableDatabases.length > 0}
                      <div class="max-h-44 overflow-y-auto rounded-box border border-base-300 p-2">
                        {#each availableDatabases as db (db)}
                          <label class="flex cursor-pointer items-center gap-2 rounded px-2 py-1 text-sm hover:bg-base-200/60">
                            <input type="checkbox" class="checkbox checkbox-primary checkbox-xs" checked={selectedDbs.includes(db)} onchange={() => toggleDatabase(db)} />
                            <span class="font-mono text-xs">{db}</span>
                          </label>
                        {/each}
                      </div>
                    {/if}
                    <div class="flex gap-2">
                      <input
                        class="input input-bordered input-sm w-full font-mono text-xs"
                        type="text"
                        bind:value={manualDb}
                        placeholder="Add database name…"
                        onkeydown={(e) => {
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            addManualDb();
                          }
                        }}
                      />
                      <button type="button" class="btn btn-outline btn-sm" onclick={addManualDb}>
                        <Plus size={14} /> Add
                      </button>
                    </div>
                  {/if}
                {/if}
              </div>
            </div>
          </section>

          <section class="card border border-base-300 bg-base-100 shadow-sm">
            <div class="card-body gap-4">
              <h2 class="font-semibold">Retention &amp; compression</h2>

              <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Retention policy</span>
                  <select class="select select-bordered w-full" bind:value={retentionPolicy} onchange={onRetentionPolicyChange}>
                    <option value="days">Keep last N days</option>
                    <option value="gfs">Grandfather-Father-Son (GFS)</option>
                    <option value="forever">Keep forever</option>
                  </select>
                </label>

                {#if retentionPolicy === 'days'}
                  <label class="form-control">
                    <span class="label-text mb-1 block text-sm font-medium">Retention days</span>
                    <input class="input input-bordered w-full" type="number" min="1" bind:value={retentionDays} />
                  </label>
                {/if}
              </div>

              {#if retentionPolicy === 'days'}
                <p class="text-xs text-base-content/60">Unlocked snapshots older than {retentionDays || 30} days are deleted automatically after each backup.</p>
              {:else if retentionPolicy === 'gfs'}
                <div class="grid grid-cols-3 gap-3">
                  <label class="form-control">
                    <span class="label-text mb-1 block text-xs font-medium">Keep daily</span>
                    <input class="input input-bordered input-sm w-full" type="number" min="0" bind:value={gfsDaily} />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-xs font-medium">Keep weekly</span>
                    <input class="input input-bordered input-sm w-full" type="number" min="0" bind:value={gfsWeekly} />
                  </label>
                  <label class="form-control">
                    <span class="label-text mb-1 block text-xs font-medium">Keep monthly</span>
                    <input class="input input-bordered input-sm w-full" type="number" min="0" bind:value={gfsMonthly} />
                  </label>
                </div>
                <p class="text-xs text-base-content/60">
                  Keeps the newest snapshots for the last N days, weeks (Monday-based) and calendar months, per database. At least one tier must be greater than zero.
                </p>
              {:else}
                <p class="text-xs text-base-content/60">Snapshots are kept until deleted manually. Use snapshot locking to protect important backups.</p>
              {/if}

              <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Compression</span>
                  <select class="select select-bordered w-full" bind:value={compressionType} onchange={onCompressionTypeChange}>
                    <option value="gzip">gzip</option>
                    <option value="zstd">zstd</option>
                    <option value="encrypted">encrypted (7-Zip AES-256)</option>
                  </select>
                </label>
                <label class="form-control">
                  <span class="label-text mb-1 block text-sm font-medium">Compression level (1–{maxLevel})</span>
                  <input class="input input-bordered w-full" type="number" min="1" max={maxLevel} bind:value={compressionLevel} />
                </label>
              </div>

              {#if compressionType === 'encrypted'}
                <p class="text-xs text-base-content/60">
                  Uses 7-Zip (<code>7z</code>/<code>7zz</code>) on the backup runner. The encryption key comes from <code>DATABASEMENT_BACKUP_ENCRYPTION_KEY</code> or the application key.
                </p>
              {/if}

              {#if showExcludedTables}
                <label class="form-control w-full">
                  <span class="label-text mb-1 block text-sm font-medium">Excluded tables</span>
                  <textarea
                    class="textarea textarea-bordered min-h-20 w-full font-mono text-xs"
                    bind:value={excludedTables}
                    placeholder={'public.audit_logs\nevents'}
                    spellcheck="false"
                  ></textarea>
                  <span class="mt-1 text-xs text-base-content/60">One table per line. Syntax follows the dump tool for this database type.</span>
                </label>
              {/if}
            </div>
          </section>
        </div>
      </div>

      <div class="flex flex-wrap items-center justify-end gap-2 border-t border-base-300 pt-4">
        <button type="button" class="btn btn-ghost" onclick={() => navigate('/servers')} disabled={saving}>Cancel</button>
        <button type="submit" class="btn btn-primary" disabled={saving}>
          {#if saving}
            <span class="loading loading-spinner loading-sm"></span>
          {:else}
            <Save size={16} />
          {/if}
          {isEdit ? 'Save changes' : 'Create database server'}
        </button>
      </div>
    </form>
  {/if}
</div>
