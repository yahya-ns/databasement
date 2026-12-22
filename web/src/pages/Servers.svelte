<script lang="ts">
  import { Database, Pencil, Play, Plus, RefreshCw, Search, Trash2 } from '@lucide/svelte';
  import { api } from '../lib/api';
  import { databaseTypeLabel, formatBytes, timeAgo } from '../lib/format';
  import { navigate } from '../lib/router.svelte';
  import { app } from '../lib/state.svelte';
  import type { DatabaseServer } from '../lib/types';

  let servers = $state<DatabaseServer[]>([]);
  let loading = $state(true);
  let error = $state('');
  let search = $state('');
  let busyId = $state('');

  const canManage = $derived(app.can('manage-database-servers'));
  const canBackup = $derived(app.can('run-backups'));

  const filtered = $derived.by(() => {
    const term = search.trim().toLowerCase();
    if (!term) {
      return servers;
    }
    return servers.filter((s) =>
      [s.name, s.host, s.description, s.agent_name ?? '', databaseTypeLabel(s.database_type)].some((value) =>
        value.toLowerCase().includes(term)
      )
    );
  });

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<{ servers: DatabaseServer[] }>('/api/v1/servers');
      servers = res.servers ?? [];
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load database servers.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  async function runBackup(server: DatabaseServer) {
    busyId = server.id;
    try {
      const res = await api.post<{ jobs: unknown[] }>(`/api/v1/servers/${encodeURIComponent(server.id)}/backup`, {
        backup_id: server.backup?.id ?? '',
      });
      const count = res.jobs?.length ?? 0;
      app.toast(`Backup started (${count} job${count === 1 ? '' : 's'} queued).`);
    } catch (err) {
      app.notifyError(err);
    } finally {
      busyId = '';
    }
  }

  async function remove(server: DatabaseServer) {
    const ok = await app.ask({
      title: 'Delete database server',
      message: `Delete "${server.name}" and its backup configuration? Existing snapshots are kept.`,
      confirmLabel: 'Delete',
      danger: true,
    });
    if (!ok) {
      return;
    }
    try {
      await api.del(`/api/v1/servers/${encodeURIComponent(server.id)}`);
      app.toast('Database server deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    }
  }

  function connectionLine(server: DatabaseServer): string {
    if (server.database_type === 'sqlite') {
      const names = Array.isArray(server.extra_config?.database_names)
        ? (server.extra_config.database_names as string[])
        : [];
      return names[0] ?? 'local file';
    }
    return `${server.host}${server.port ? `:${server.port}` : ''}`;
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Database Servers</h1>
      <p class="mt-1 text-sm text-base-content/60">Manage database connections and their backup configuration.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
      {#if canManage}
        <button type="button" class="btn btn-primary btn-sm" onclick={() => navigate('/servers/new')}>
          <Plus size={15} /> Add database server
        </button>
      {/if}
    </div>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300 p-4">
        <label class="input input-bordered input-sm flex w-full max-w-xs items-center gap-2">
          <Search size={15} class="text-base-content/50" />
          <input type="search" class="grow" placeholder="Search servers…" bind:value={search} />
        </label>
        <span class="text-xs text-base-content/50">{filtered.length} of {servers.length} server{servers.length === 1 ? '' : 's'}</span>
      </div>

      {#if loading && servers.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading database servers…
        </div>
      {:else if servers.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <Database size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No database servers yet</h2>
            <p class="mt-1 text-sm text-base-content/60">Add a server to configure its backup and start creating snapshots.</p>
          </div>
          {#if canManage}
            <button type="button" class="btn btn-primary btn-sm" onclick={() => navigate('/servers/new')}>
              <Plus size={15} /> Add database server
            </button>
          {/if}
        </div>
      {:else if filtered.length === 0}
        <div class="p-10 text-center text-sm text-base-content/60">No servers match "{search}".</div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Server</th>
                <th>Type</th>
                <th>Connection</th>
                <th>Runner</th>
                <th>Backup</th>
                <th>Snapshots</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each filtered as server (server.id)}
                <tr class="hover">
                  <td>
                    <div class="font-semibold">
                      {#if canManage}
                        <button
                          type="button"
                          class="text-left hover:text-primary hover:underline"
                          onclick={() => navigate(`/servers/${encodeURIComponent(server.id)}/edit`)}
                        >
                          {server.name}
                        </button>
                      {:else}
                        {server.name}
                      {/if}
                    </div>
                    {#if server.description}
                      <div class="max-w-[16rem] truncate text-xs text-base-content/50" title={server.description}>{server.description}</div>
                    {/if}
                  </td>
                  <td><span class="badge badge-outline badge-sm">{databaseTypeLabel(server.database_type)}</span></td>
                  <td>
                    <div class="font-mono text-xs break-all">{connectionLine(server)}</div>
                    {#if server.username}<div class="text-[11px] text-base-content/50">{server.username}</div>{/if}
                  </td>
                  <td>
                    {#if server.agent_id}
                      <span class="badge badge-info badge-sm badge-soft">{server.agent_name || 'Agent'}</span>
                    {:else}
                      <span class="badge badge-ghost badge-sm">Local</span>
                    {/if}
                    {#if !server.backups_enabled}
                      <span class="badge badge-warning badge-sm badge-soft mt-1 block w-fit">Backups disabled</span>
                    {/if}
                  </td>
                  <td>
                    {#if server.backup}
                      <div class="flex max-w-[14rem] flex-wrap gap-1">
                        {#each server.backup.volumes ?? [] as volume (volume.id)}
                          <span class="badge badge-neutral badge-xs">{volume.name}</span>
                        {/each}
                        {#if (server.backup.volumes ?? []).length === 0}
                          <span class="text-xs text-base-content/40">No volumes</span>
                        {/if}
                      </div>
                      {#if server.backup.schedule}
                        <div class="mt-1 text-[11px] text-base-content/50">Schedule: {server.backup.schedule.name}</div>
                      {/if}
                    {:else}
                      <span class="text-xs text-base-content/40">—</span>
                    {/if}
                  </td>
                  <td>
                    <div class="text-sm font-medium">{server.snapshot_count}</div>
                    {#if server.latest_snapshot}
                      <div class="text-[11px] whitespace-nowrap text-base-content/50">
                        {timeAgo(server.latest_snapshot.created_at)} · {formatBytes(server.latest_snapshot.file_size)}
                      </div>
                    {:else}
                      <div class="text-[11px] text-base-content/40">No snapshots</div>
                    {/if}
                  </td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canBackup && server.backup}
                        <button
                          type="button"
                          class="btn btn-primary btn-xs"
                          onclick={() => runBackup(server)}
                          disabled={busyId === server.id || !server.backups_enabled}
                          title={server.backups_enabled ? 'Run backup now' : 'Backups are disabled for this server'}
                        >
                          {#if busyId === server.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <Play size={13} />
                          {/if}
                          Backup
                        </button>
                      {/if}
                      {#if canManage}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => navigate(`/servers/${encodeURIComponent(server.id)}/edit`)}
                          title="Edit server"
                          aria-label="Edit server"
                        >
                          <Pencil size={14} />
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-error"
                          onclick={() => remove(server)}
                          title="Delete server"
                          aria-label="Delete server"
                        >
                          <Trash2 size={14} />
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
</div>
