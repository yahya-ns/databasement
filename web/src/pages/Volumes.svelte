<script lang="ts">
  import { FolderOpen, HardDrive, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import PageHeader from '../components/PageHeader.svelte';
  import { api } from '../lib/api';
  import { formatBytes, formatDate } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { Volume } from '../lib/types';

  let volumes = $state<Volume[]>([]);
  let loading = $state(true);
  let error = $state('');
  let modalOpen = $state(false);
  let editing = $state<Volume | null>(null);
  let name = $state('');
  let volumeType = $state<'local' | 's3' | 'sftp' | 'ftp' | 'azure' | 'gdrive'>('local');
  let path = $state('');
  let bucket = $state('');
  let prefix = $state('');
  let region = $state('us-east-1');
  let accessKeyId = $state('');
  let secretAccessKey = $state('');
  let customEndpoint = $state('');
  let publicEndpoint = $state('');
  let usePathStyleEndpoint = $state(false);
  let customRoleArn = $state('');
  let roleSessionName = $state('');
  let stsEndpoint = $state('');
  let showS3Advanced = $state(false);
  let maxStorageGb = $state('');
  let storageLimitNotifyOnly = $state(false);
  let formError = $state('');
  let saving = $state(false);
  let testingId = $state('');
  let deletingId = $state('');

  // SFTP fields
  let sftpHost = $state('');
  let sftpPort = $state('22');
  let sftpUsername = $state('');
  let sftpPassword = $state('');
  let sftpPrivateKey = $state('');
  let sftpKeyPassphrase = $state('');
  let sftpRoot = $state('/');
  let sftpTimeout = $state('10');

  // FTP fields
  let ftpHost = $state('');
  let ftpPort = $state('21');
  let ftpUsername = $state('');
  let ftpPassword = $state('');
  let ftpRoot = $state('/');
  let ftpSsl = $state(false);
  let ftpPassive = $state(true);
  let ftpTimeout = $state('90');

  // Azure Blob Storage fields
  let azureAccountName = $state('');
  let azureAccountKey = $state('');
  let azureConnectionString = $state('');
  let azureContainer = $state('');
  let azurePrefix = $state('');
  let azureEndpointSuffix = $state('core.windows.net');
  let azureEndpoint = $state('');

  // Google Drive fields
  let gdriveClientId = $state('');
  let gdriveClientSecret = $state('');
  let gdriveRefreshToken = $state('');
  let gdriveFolderId = $state('');

  const canManage = $derived(app.can('manage-volumes'));

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<{ volumes: Volume[] }>('/api/v1/volumes');
      volumes = res.volumes ?? [];
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load volumes.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  function resetConfigFields() {
    path = '';
    bucket = '';
    prefix = '';
    region = 'us-east-1';
    accessKeyId = '';
    secretAccessKey = '';
    customEndpoint = '';
    publicEndpoint = '';
    usePathStyleEndpoint = false;
    customRoleArn = '';
    roleSessionName = '';
    stsEndpoint = '';
    showS3Advanced = false;
    maxStorageGb = '';
    storageLimitNotifyOnly = false;
    // SFTP fields
    sftpHost = '';
    sftpPort = '22';
    sftpUsername = '';
    sftpPassword = '';
    sftpPrivateKey = '';
    sftpKeyPassphrase = '';
    sftpRoot = '/';
    sftpTimeout = '10';
    // FTP fields
    ftpHost = '';
    ftpPort = '21';
    ftpUsername = '';
    ftpPassword = '';
    ftpRoot = '/';
    ftpSsl = false;
    ftpPassive = true;
    ftpTimeout = '90';
    // Azure Blob Storage fields
    azureAccountName = '';
    azureAccountKey = '';
    azureConnectionString = '';
    azureContainer = '';
    azurePrefix = '';
    azureEndpointSuffix = 'core.windows.net';
    azureEndpoint = '';
    // Google Drive fields
    gdriveClientId = '';
    gdriveClientSecret = '';
    gdriveRefreshToken = '';
    gdriveFolderId = '';
  }

  function openCreate() {
    editing = null;
    name = '';
    volumeType = 'local';
    resetConfigFields();
    formError = '';
    modalOpen = true;
  }

  function openEdit(volume: Volume) {
    editing = volume;
    name = volume.name;
    volumeType =
      volume.type === 's3'
        ? 's3'
        : volume.type === 'sftp'
          ? 'sftp'
          : volume.type === 'ftp'
            ? 'ftp'
            : volume.type === 'azure'
              ? 'azure'
              : volume.type === 'gdrive'
                ? 'gdrive'
                : 'local';
    resetConfigFields();
    path = configString(volume, 'path');
    bucket = configString(volume, 'bucket');
    prefix = configString(volume, 'prefix');
    region = configString(volume, 'region') || 'us-east-1';
    accessKeyId = configString(volume, 'access_key_id');
    secretAccessKey = '';
    customEndpoint = configString(volume, 'custom_endpoint');
    publicEndpoint = configString(volume, 'public_endpoint');
    usePathStyleEndpoint = volume.config?.use_path_style_endpoint === true;
    customRoleArn = configString(volume, 'custom_role_arn');
    roleSessionName = configString(volume, 'role_session_name');
    stsEndpoint = configString(volume, 'sts_endpoint');
    showS3Advanced =
      volumeType === 's3' &&
      Boolean(
        customEndpoint || publicEndpoint || usePathStyleEndpoint || customRoleArn || roleSessionName || stsEndpoint
      );
    const limit = maxStorageBytes(volume);
    maxStorageGb = limit ? String(Number((limit / 1024 ** 3).toFixed(3))) : '';
    storageLimitNotifyOnly = volume.config?.max_storage_notify_only === true;
    // SFTP fields
    sftpHost = configString(volume, 'host') || '';
    sftpPort = configString(volume, 'port') || '22';
    sftpUsername = configString(volume, 'username') || '';
    sftpPassword = '';
    sftpPrivateKey = '';
    sftpKeyPassphrase = '';
    sftpRoot = configString(volume, 'root') || '/';
    sftpTimeout = configString(volume, 'timeout') || '10';
    // FTP fields
    ftpHost = configString(volume, 'host') || '';
    ftpPort = configString(volume, 'port') || '21';
    ftpUsername = configString(volume, 'username') || '';
    ftpPassword = '';
    ftpRoot = configString(volume, 'root') || '/';
    ftpSsl = volume.config?.ssl === true;
    ftpPassive = volume.config?.passive !== false;
    ftpTimeout = configString(volume, 'timeout') || '90';
    // Azure Blob Storage fields
    azureAccountName = configString(volume, 'account_name');
    azureAccountKey = '';
    azureConnectionString = '';
    azureContainer = configString(volume, 'container');
    azurePrefix = configString(volume, 'prefix');
    azureEndpointSuffix = configString(volume, 'endpoint_suffix') || 'core.windows.net';
    azureEndpoint = configString(volume, 'endpoint');
    // Google Drive fields
    gdriveClientId = configString(volume, 'client_id');
    gdriveClientSecret = '';
    gdriveRefreshToken = '';
    gdriveFolderId = configString(volume, 'folder_id');
    formError = '';
    modalOpen = true;
  }

  function configString(volume: Volume, key: string): string {
    const value = volume.config?.[key];
    if (typeof value === 'string') {
      return value;
    }
    if (typeof value === 'number') {
      return String(value);
    }
    return '';
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    formError = '';
    const limitRaw = maxStorageGb.trim();
    let maxBytes: number | null = null;
    if (limitRaw !== '') {
      const gb = Number(limitRaw);
      if (!Number.isFinite(gb) || gb <= 0) {
        formError = 'Maximum storage must be greater than zero.';
        return;
      }
      maxBytes = Math.round(gb * 1024 ** 3);
      if (maxBytes <= 0) {
        formError = 'Maximum storage is too small.';
        return;
      }
    }
    saving = true;
    try {
      const config: Record<string, unknown> = {
        max_storage_bytes: maxBytes,
        max_storage_notify_only: maxBytes !== null && storageLimitNotifyOnly,
      };
      if (volumeType === 's3') {
        config.bucket = bucket.trim();
        config.prefix = prefix.trim();
        config.region = region.trim();
        config.access_key_id = accessKeyId.trim();
        config.secret_access_key = secretAccessKey;
        config.custom_endpoint = customEndpoint.trim();
        config.public_endpoint = publicEndpoint.trim();
        config.use_path_style_endpoint = usePathStyleEndpoint;
        config.custom_role_arn = customRoleArn.trim();
        config.role_session_name = roleSessionName.trim();
        config.sts_endpoint = stsEndpoint.trim();
      } else if (volumeType === 'sftp') {
        config.host = sftpHost.trim();
        config.port = sftpPort.trim();
        config.username = sftpUsername.trim();
        config.password = sftpPassword;
        config.private_key = sftpPrivateKey;
        config.key_passphrase = sftpKeyPassphrase;
        config.root = sftpRoot.trim();
        config.timeout = sftpTimeout.trim();
      } else if (volumeType === 'ftp') {
        config.host = ftpHost.trim();
        config.port = ftpPort.trim();
        config.username = ftpUsername.trim();
        config.password = ftpPassword;
        config.root = ftpRoot.trim();
        config.ssl = ftpSsl;
        config.passive = ftpPassive;
        config.timeout = ftpTimeout.trim();
      } else if (volumeType === 'azure') {
        config.account_name = azureAccountName.trim();
        config.account_key = azureAccountKey;
        config.connection_string = azureConnectionString;
        config.container = azureContainer.trim();
        config.prefix = azurePrefix.trim();
        config.endpoint_suffix = azureEndpointSuffix.trim();
        config.endpoint = azureEndpoint.trim();
      } else if (volumeType === 'gdrive') {
        config.client_id = gdriveClientId.trim();
        config.client_secret = gdriveClientSecret;
        config.refresh_token = gdriveRefreshToken;
        config.folder_id = gdriveFolderId.trim();
      } else {
        config.path = path.trim();
      }
      const payload = {
        name: name.trim(),
        type: volumeType,
        config,
      };
      if (editing) {
        await api.put(`/api/v1/volumes/${encodeURIComponent(editing.id)}`, payload);
        app.toast('Volume updated.');
      } else {
        await api.post('/api/v1/volumes', payload);
        app.toast('Volume created.');
      }
      modalOpen = false;
      await load();
    } catch (err) {
      formError = err instanceof Error ? err.message : 'Unable to save the volume.';
    } finally {
      saving = false;
    }
  }

  function maxStorageBytes(volume: Volume): number | null {
    const raw = volume.config?.max_storage_bytes;
    const value = typeof raw === 'number' ? raw : typeof raw === 'string' ? Number(raw) : NaN;
    return Number.isFinite(value) && value > 0 ? value : null;
  }

  function quotaPercent(volume: Volume): number {
    const limit = maxStorageBytes(volume);
    if (!limit) {
      return 0;
    }
    return Math.min(100, (Number(volume.used_bytes ?? 0) / limit) * 100);
  }

  function quotaExceeded(volume: Volume): boolean {
    const limit = maxStorageBytes(volume);
    return limit !== null && Number(volume.used_bytes ?? 0) >= limit;
  }

  async function test(volume: Volume) {
    testingId = volume.id;
    try {
      const res = await api.post<{ success: boolean; message: string }>(
        `/api/v1/volumes/${encodeURIComponent(volume.id)}/test`
      );
      app.toast(res.message || (res.success ? 'Volume is writable.' : 'Volume test failed.'), res.success ? 'success' : 'error');
    } catch (err) {
      app.notifyError(err);
    } finally {
      testingId = '';
    }
  }

  async function remove(volume: Volume) {
    const ok = await app.ask({
      title: 'Delete volume',
      message: `Delete the volume "${volume.name}"? Volumes that still hold snapshots or are attached to a backup configuration cannot be deleted.`,
      confirmLabel: 'Delete volume',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = volume.id;
    try {
      await api.del(`/api/v1/volumes/${encodeURIComponent(volume.id)}`);
      app.toast('Volume deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = '';
    }
  }

  function configPath(volume: Volume): string {
    if (volume.type === 's3') {
      const bucketName = configString(volume, 'bucket');
      const prefixPath = configString(volume, 'prefix');
      return prefixPath ? `${bucketName}/${prefixPath}` : bucketName;
    }
    if (volume.type === 'sftp' || volume.type === 'ftp') {
      const host = configString(volume, 'host');
      const port = configString(volume, 'port');
      const root = configString(volume, 'root');
      const defaultPort = volume.type === 'ftp' ? '21' : '22';
      const hostPort = port && port !== defaultPort ? `${host}:${port}` : host;
      return root ? `${hostPort}:${root}` : hostPort;
    }
    if (volume.type === 'azure') {
      const container = configString(volume, 'container');
      const azurePrefixPath = configString(volume, 'prefix');
      const account = configString(volume, 'account_name');
      return azurePrefixPath ? `${container}/${azurePrefixPath}` : container || account;
    }
    if (volume.type === 'gdrive') {
      return configString(volume, 'folder_id') || 'My Drive';
    }
    return configString(volume, 'path');
  }

  function typeLabel(type: string): string {
    return type === 's3'
      ? 'Amazon S3'
      : type === 'sftp'
        ? 'SFTP / SSH'
        : type === 'ftp'
          ? 'FTP'
          : type === 'azure'
            ? 'Azure Blob Storage'
            : type === 'gdrive'
              ? 'Google Drive'
              : type === 'local'
                ? 'Local Storage'
                : type;
  }
</script>

<div class="space-y-6">
  <PageHeader
    title="Volumes"
    description="Storage destinations where snapshot archives are written."
  >
    <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
      <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
    </button>
    {#if canManage}
      <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
        <Plus size={15} /> Add volume
      </button>
    {/if}
  </PageHeader>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      {#if loading && volumes.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading volumes…
        </div>
      {:else if volumes.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <HardDrive size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No storage volumes yet</h2>
            <p class="mt-1 text-sm text-base-content/60">Create a storage volume so backups have somewhere to be stored.</p>
          </div>
          {#if canManage}
            <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}><Plus size={15} /> Add volume</button>
          {/if}
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Volume</th>
                <th>Type</th>
                <th>Location</th>
                <th>Used</th>
                <th>Snapshots</th>
                <th>Created</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each volumes as volume (volume.id)}
                <tr class="hover">
                  <td class="font-semibold whitespace-nowrap">{volume.name}</td>
                  <td><span class="badge badge-outline badge-sm">{typeLabel(volume.type)}</span></td>
                  <td>
                    <span class="inline-flex max-w-[20rem] items-center gap-1.5 font-mono text-xs break-all text-base-content/80">
                      <FolderOpen size={13} class="shrink-0 text-base-content/40" />
                      {configPath(volume) || '—'}
                    </span>
                  </td>
                  <td class="text-xs">
                    <div class="flex min-w-[7rem] flex-col gap-1">
                      <span class={quotaExceeded(volume) ? 'font-medium text-error' : ''}>
                        {formatBytes(volume.used_bytes)}
                        {#if maxStorageBytes(volume)}
                          <span class="text-base-content/60"> / {formatBytes(maxStorageBytes(volume))}</span>
                        {/if}
                      </span>
                      {#if maxStorageBytes(volume)}
                        <progress
                          class="progress w-28 {quotaExceeded(volume)
                            ? 'progress-error'
                            : quotaPercent(volume) >= 80
                              ? 'progress-warning'
                              : 'progress-info'}"
                          value={quotaPercent(volume)}
                          max="100"
                        ></progress>
                        {#if volume.config?.max_storage_notify_only === true}
                          <span class="text-xs text-base-content/60">notify only</span>
                        {/if}
                      {/if}
                    </div>
                  </td>
                  <td class="text-xs">{volume.snapshot_count}</td>
                  <td class="text-xs whitespace-nowrap">{formatDate(volume.created_at)}</td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canManage}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => test(volume)}
                          disabled={testingId === volume.id}
                          title="Test volume writability"
                        >
                          {#if testingId === volume.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <ShieldCheck size={14} />
                          {/if}
                          Test
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => openEdit(volume)}
                          title="Edit volume"
                          aria-label="Edit volume"
                        >
                          <Pencil size={14} />
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-error"
                          onclick={() => remove(volume)}
                          disabled={deletingId === volume.id}
                          title="Delete volume"
                          aria-label="Delete volume"
                        >
                          {#if deletingId === volume.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <Trash2 size={14} />
                          {/if}
                        </button>
                      {/if}
                    </div>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>
  </div>

  <div class="alert alert-info alert-soft text-sm">
    <HardDrive size={18} />
    <span>Local storage, Amazon S3/S3-compatible, SFTP, FTP, Azure Blob Storage and Google Drive volumes are available. Other cloud and remote connectors can be added later without changing backup configurations.</span>
  </div>
</div>

<Modal open={modalOpen} title={editing ? 'Edit volume' : 'Add volume'} size="md" onclose={() => (modalOpen = false)}>
  <form onsubmit={save} class="space-y-4">
    {#if formError}
      <div class="alert alert-error alert-soft text-sm"><span>{formError}</span></div>
    {/if}

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Name</span>
      <input class="input input-bordered w-full" type="text" bind:value={name} placeholder="Local backups" required maxlength="255" />
    </label>

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Type</span>
      <select class="select select-bordered w-full" bind:value={volumeType} disabled={editing !== null}>
        <option value="local">Local Storage</option>
        <option value="s3">Amazon S3 / S3-compatible</option>
        <option value="sftp">SFTP / SSH</option>
        <option value="ftp">FTP</option>
        <option value="azure">Azure Blob Storage</option>
        <option value="gdrive">Google Drive</option>
      </select>
    </label>

    {#if volumeType === 'local'}
      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Directory path</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={path} placeholder="/var/lib/databasement/backups" required />
        <span class="mt-1 text-xs text-base-content/60">
          Absolute directory on the server (or agent host). It must exist and be writable by the Databasement process.
        </span>
      </label>
    {:else if volumeType === 's3'}
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Bucket</span>
          <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={bucket} placeholder="my-backups" required maxlength="255" />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Region</span>
          <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={region} placeholder="us-east-1" required maxlength="255" />
        </label>
      </div>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Prefix</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={prefix} placeholder="backups/production" maxlength="255" />
        <span class="mt-1 text-xs text-base-content/60">Optional relative path prefix inside the bucket.</span>
      </label>

      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Access Key ID</span>
          <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={accessKeyId} autocomplete="off" maxlength="255" />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Secret Access Key</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="password"
            bind:value={secretAccessKey}
            autocomplete="new-password"
            maxlength="1000"
            placeholder={editing ? 'Leave blank to keep the current key' : ''}
          />
        </label>
      </div>
      <p class="-mt-2 text-xs text-base-content/60">
        Leave both keys blank to use the AWS default credential chain (environment variables or ~/.aws/credentials) on the host or agent.
      </p>

      <details class="collapse-arrow collapse border border-base-300 bg-base-200/50" open={showS3Advanced} ontoggle={(event) => (showS3Advanced = (event.currentTarget as HTMLDetailsElement).open)}>
        <summary class="collapse-title text-sm font-medium">Advanced S3 settings</summary>
        <div class="collapse-content space-y-4">
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Custom endpoint</span>
            <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={customEndpoint} placeholder="https://minio.example.com" maxlength="255" />
            <span class="mt-1 text-xs text-base-content/60">For S3-compatible storage such as MinIO, R2 or Spaces. Leave blank for AWS S3.</span>
          </label>
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Public endpoint</span>
            <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={publicEndpoint} placeholder="https://storage.example.com" maxlength="255" />
            <span class="mt-1 text-xs text-base-content/60">Optional public URL when presigned download links should use a different address.</span>
          </label>
          <label class="flex cursor-pointer items-start gap-3">
            <input type="checkbox" class="checkbox checkbox-primary checkbox-sm mt-0.5" bind:checked={usePathStyleEndpoint} />
            <span class="text-sm">
              Use path-style endpoint
              <span class="mt-0.5 block text-xs text-base-content/60">Required by most S3-compatible providers (MinIO, etc.).</span>
            </span>
          </label>
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="form-control w-full">
              <span class="label-text mb-1 block text-sm font-medium">IAM Role ARN</span>
              <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={customRoleArn} placeholder="arn:aws:iam::123456789012:role/backups" maxlength="255" />
            </label>
            <label class="form-control w-full">
              <span class="label-text mb-1 block text-sm font-medium">Role session name</span>
              <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={roleSessionName} placeholder="databasement" maxlength="255" />
            </label>
          </div>
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">STS endpoint</span>
            <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={stsEndpoint} placeholder="https://sts.us-east-1.amazonaws.com" maxlength="255" />
          </label>
        </div>
      </details>
    {:else if volumeType === 'sftp'}
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Host</span>
          <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={sftpHost} placeholder="sftp.example.com" required maxlength="255" />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Port</span>
          <input class="input input-bordered w-full font-mono text-sm" type="number" min="1" max="65535" bind:value={sftpPort} placeholder="22" />
        </label>
      </div>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Username</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={sftpUsername} placeholder="backup-user" required maxlength="255" />
      </label>

      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Password</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="password"
            bind:value={sftpPassword}
            autocomplete="new-password"
            maxlength="1000"
            placeholder={editing ? 'Leave blank to keep the current password' : ''}
          />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Private Key</span>
          <textarea
            class="input input-bordered w-full font-mono text-sm"
            rows="6"
            bind:value={sftpPrivateKey}
            autocomplete="new-password"
            maxlength="10000"
            placeholder={editing ? 'Leave blank to keep the current private key' : ''}
          ></textarea>
        </label>
      </div>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Key Passphrase (optional)</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type="password"
          bind:value={sftpKeyPassphrase}
          autocomplete="new-password"
          maxlength="1000"
        />
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Root path</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={sftpRoot} placeholder="/" maxlength="500" />
        <span class="mt-1 text-xs text-base-content/60">Absolute path on the remote server where backups will be stored (default: /).</span>
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Timeout (seconds)</span>
        <input class="input input-bordered w-full font-mono text-sm" type="number" min="1" max="300" bind:value={sftpTimeout} placeholder="10" />
        <span class="mt-1 text-xs text-base-content/60">Connection timeout in seconds (default: 10).</span>
      </label>
    {:else if volumeType === 'ftp'}
      <div class="alert alert-warning alert-soft text-sm">
        <span>Plain FTP sends credentials and data in clear text: enable SSL (explicit FTPS), or prefer SFTP.</span>
      </div>
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Host</span>
          <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={ftpHost} placeholder="ftp.example.com" required maxlength="255" />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Port</span>
          <input class="input input-bordered w-full font-mono text-sm" type="number" min="1" max="65535" bind:value={ftpPort} placeholder="21" />
        </label>
      </div>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Username</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={ftpUsername} placeholder="backup-user" required maxlength="255" />
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Password</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type="password"
          bind:value={ftpPassword}
          autocomplete="new-password"
          maxlength="1000"
          placeholder={editing ? 'Leave blank to keep the current password' : ''}
        />
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Root path</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={ftpRoot} placeholder="/" maxlength="500" />
        <span class="mt-1 text-xs text-base-content/60">Absolute path on the FTP server where backups will be stored (default: /).</span>
      </label>

      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Timeout (seconds)</span>
          <input class="input input-bordered w-full font-mono text-sm" type="number" min="1" max="300" bind:value={ftpTimeout} placeholder="90" />
        </label>
      </div>

      <div class="space-y-2">
        <label class="flex cursor-pointer items-start gap-3">
          <input type="checkbox" class="checkbox checkbox-primary checkbox-sm mt-0.5" bind:checked={ftpSsl} />
          <span class="text-sm">
            Use SSL (explicit FTPS)
            <span class="mt-0.5 block text-xs text-base-content/60">Upgrades the connection with AUTH TLS and protects data transfers (PROT P).</span>
          </span>
        </label>
        <label class="flex cursor-pointer items-start gap-3">
          <input type="checkbox" class="checkbox checkbox-primary checkbox-sm mt-0.5" bind:checked={ftpPassive} />
          <span class="text-sm">
            Passive mode
            <span class="mt-0.5 block text-xs text-base-content/60">Recommended; disable only if the server requires active mode.</span>
          </span>
        </label>
      </div>
    {:else if volumeType === 'azure'}
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Storage account name</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="text"
            bind:value={azureAccountName}
            placeholder="mybackups"
            maxlength="255"
          />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Container</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="text"
            bind:value={azureContainer}
            placeholder="backups"
            required
            maxlength="255"
          />
        </label>
      </div>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Account key</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type="password"
          bind:value={azureAccountKey}
          autocomplete="new-password"
          maxlength="1000"
          placeholder={editing ? 'Leave blank to keep the current key' : ''}
        />
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Connection string (optional)</span>
        <textarea
          class="input input-bordered w-full font-mono text-sm"
          rows="3"
          bind:value={azureConnectionString}
          autocomplete="new-password"
          maxlength="4000"
          placeholder={editing ? 'Leave blank to keep the current connection string' : 'DefaultEndpointsProtocol=https;AccountName=...;AccountKey=...;EndpointSuffix=core.windows.net'}
        ></textarea>
        <span class="mt-1 text-xs text-base-content/60">
          Alternative to account name and key. If provided, it supplies the missing account name, key and endpoints.
        </span>
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Prefix</span>
        <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={azurePrefix} placeholder="backups/production" maxlength="255" />
        <span class="mt-1 text-xs text-base-content/60">Optional relative path prefix inside the container.</span>
      </label>

      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Endpoint suffix</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="text"
            bind:value={azureEndpointSuffix}
            placeholder="core.windows.net"
            maxlength="255"
          />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Custom endpoint (optional)</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="text"
            bind:value={azureEndpoint}
            placeholder="http://127.0.0.1:10000/devstoreaccount1"
            maxlength="255"
          />
        </label>
      </div>
      <p class="-mt-2 text-xs text-base-content/60">
        Leave the custom endpoint blank for Azure public cloud. Use it for Azurite, sovereign clouds or self-hosted gateways.
      </p>
    {:else if volumeType === 'gdrive'}
      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Client ID</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type="text"
          bind:value={gdriveClientId}
          autocomplete="off"
          required
          maxlength="255"
        />
      </label>

      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Client Secret</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="password"
            bind:value={gdriveClientSecret}
            autocomplete="new-password"
            maxlength="1000"
            placeholder={editing ? 'Leave blank to keep the current secret' : ''}
          />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Refresh Token</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="password"
            bind:value={gdriveRefreshToken}
            autocomplete="new-password"
            maxlength="2000"
            placeholder={editing ? 'Leave blank to keep the current token' : ''}
          />
        </label>
      </div>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Folder ID (optional)</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type="text"
          bind:value={gdriveFolderId}
          placeholder="1A2b3C4d5E6f7G8h9I0j"
          maxlength="255"
        />
        <span class="mt-1 text-xs text-base-content/60">
          Optional Google Drive folder ID where backups are stored (can be a shared folder). Leave blank to use your Drive root.
        </span>
      </label>
    {/if}

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Maximum storage (GB)</span>
      <input
        class="input input-bordered w-full"
        type="number"
        min="0"
        step="0.001"
        placeholder="No limit"
        value={maxStorageGb}
        oninput={(event) => (maxStorageGb = event.currentTarget.value)}
      />
      <span class="mt-1 text-xs text-base-content/60">
        Optional. A backup that would push this volume over the limit is rejected before uploading. No snapshots are deleted automatically. Leave empty for no limit.
      </span>
    </label>

    {#if maxStorageGb.trim() !== ''}
      <label class="flex cursor-pointer items-start gap-3">
        <input type="checkbox" class="checkbox checkbox-primary checkbox-sm mt-0.5" bind:checked={storageLimitNotifyOnly} />
        <span class="text-sm">
          When the limit is reached, only warn and keep backing up
          <span class="mt-0.5 block text-xs text-base-content/60">Upload the backup anyway and log a warning instead of failing the job.</span>
        </span>
      </label>
    {/if}

    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (modalOpen = false)} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={saving}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Create volume'}
      </button>
    </div>
  </form>
</Modal>
