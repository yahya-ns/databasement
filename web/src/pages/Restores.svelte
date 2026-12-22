<script lang="ts">
  import { onMount } from 'svelte';
  import { History, RefreshCw, RotateCcw, Ban } from '@lucide/svelte';
  import RestoreModal from '../components/RestoreModal.svelte';
  import { api } from '../lib/api';
  import { formatDate, formatDuration, jobStatusClass, timeAgo } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { DatabaseServer, Job, Restore, Snapshot } from '../lib/types';

  let restores = $state<Restore[]>([]);
  let servers = $state<DatabaseServer[]>([]);
  let loading = $state(true);
  let refreshing = $state(false);
  let error = $state('');
  let statusFilter = $state('');
  let search = $state('');
  let cancellingId = $state('');
  let loadingRerunId = $state('');
  let rerunSnapshot = $state<Snapshot | null>(null);
  let rerunRestore = $state<Restore | null>(null);

  const canRestore = $derived(app.can('operate-restores'));

  async function load(showSpinner = false) {
    if (showSpinner) {
      refreshing = true;
    } else if (restores.length === 0) {
      loading = true;
    }
    try {
      const params = new URLSearchParams({ limit: '100' });
      if (statusFilter) {
        params.set('status', statusFilter);
      }
      if (search.trim()) {
        params.set('search', search.trim());
      }
      const [restoreRes, serverRes] = await Promise.all([
        api.get<{ restores: Restore[] }>(`/api/v1/restores?${params.toString()}`),
        servers.length === 0 ? api.get<{ servers: DatabaseServer[] }>('/api/v1/servers') : Promise.resolve(null),
      ]);
      restores = restoreRes.restores ?? [];
      if (serverRes) {
        servers = serverRes.servers ?? [];
      }
      error = '';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load restore history.';
    } finally {
      loading = false;
      refreshing = false;
    }
  }

  $effect(() => {
    statusFilter;
    search;
    const timer = setTimeout(() => void load(), search.trim() ? 250 : 0);
    return () => clearTimeout(timer);
  });

  onMount(() => {
    const timer = setInterval(() => {
      if (!document.hidden && !rerunSnapshot) {
        void load();
      }
    }, 4000);
    return () => clearInterval(timer);
  });

  async function cancel(restore: Restore) {
    const ok = await app.ask({
      title: 'Cancel restore',
      message: `Cancel restore of "${restore.snapshot_database_name || restore.target_database}" to "${restore.target_database}"?`,
      confirmLabel: 'Cancel restore',
      danger: true,
    });
    if (!ok) {
      return;
    }
    cancellingId = restore.id;
    try {
      const res = await api.post<{ restore: Restore }>(`/api/v1/restores/${encodeURIComponent(restore.id)}/cancel`);
      restores = restores.map((item) => (item.id === res.restore.id ? res.restore : item));
      app.toast('Restore cancelled.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      cancellingId = '';
    }
  }

  async function rerun(restore: Restore) {
    if (!restore.snapshot_id || !restore.target_server_id) {
      app.toast('The source snapshot or target server no longer exists.', 'error');
      return;
    }
    loadingRerunId = restore.id;
    try {
      const res = await api.get<{ snapshot: Snapshot }>(`/api/v1/snapshots/${encodeURIComponent(restore.snapshot_id)}`);
      rerunRestore = restore;
      rerunSnapshot = res.snapshot;
    } catch (err) {
      app.notifyError(err);
    } finally {
      loadingRerunId = '';
    }
  }

  function closeRerun() {
    rerunSnapshot = null;
    rerunRestore = null;
  }

  function rerunDone(_job: Job) {
    closeRerun();
    void load();
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Restores</h1>
      <p class="mt-1 text-sm text-base-content/60">Restore history and options for this organization.</p>
    </div>
    <button type="button" class="btn btn-ghost btn-sm" onclick={() => load(true)} disabled={refreshing}>
      <RefreshCw size={15} class={refreshing ? 'animate-spin' : ''} /> Refresh
    </button>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      <div class="flex flex-wrap items-center gap-2 border-b border-base-300 p-4">
        <input
          type="search"
          class="input input-bordered input-sm w-full max-w-xs"
          placeholder="Search snapshot, server, target, ID…"
          bind:value={search}
        />
        <select class="select select-bordered select-sm w-full sm:w-44" bind:value={statusFilter} aria-label="Filter by status">
          <option value="">All statuses</option>
          <option value="pending">Pending</option>
          <option value="running">Running</option>
          <option value="completed">Completed</option>
          <option value="failed">Failed</option>
          <option value="cancelled">Cancelled</option>
        </select>
        <span class="ml-auto text-xs text-base-content/50">{restores.length} restore{restores.length === 1 ? '' : 's'}</span>
      </div>

      {#if loading}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading restores…
        </div>
      {:else if restores.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <History size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No restores yet</h2>
            <p class="mt-1 text-sm text-base-content/60">Restore a snapshot from the Snapshots page and it will appear here.</p>
          </div>
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Source snapshot</th>
                <th>Target</th>
                <th>Options</th>
                <th>Status</th>
                <th>Started</th>
                <th>Duration</th>
                <th>Triggered by</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each restores as restore (restore.id)}
                <tr class="hover">
                  <td>
                    <div class="font-mono text-xs">{restore.snapshot_database_name || '—'}</div>
                    <div class="text-[11px] text-base-content/50">{restore.snapshot_database_type} · {restore.snapshot_filename || restore.snapshot_id || 'deleted'}</div>
                  </td>
                  <td>
                    <div class="text-xs">{restore.target_server_name || '—'}</div>
                    <div class="font-mono text-[11px] text-base-content/60 break-all">{restore.target_database}</div>
                  </td>
                  <td>
                    <div class="flex flex-wrap gap-1">
                      {#if restore.options.force_database}
                        <span class="badge badge-warning badge-xs">drop & recreate</span>
                      {/if}
                      {#if restore.options.owner_user}
                        <span class="badge badge-ghost badge-xs">owner: {restore.options.owner_user}</span>
                      {/if}
                      {#if restore.options.parallel_restore}
                        <span class="badge badge-ghost badge-xs">parallel</span>
                      {/if}
                      {#if !restore.options.force_database && !restore.options.owner_user && !restore.options.parallel_restore}
                        <span class="text-xs text-base-content/30">—</span>
                      {/if}
                    </div>
                  </td>
                  <td>
                    <span class="badge badge-sm {jobStatusClass(restore.status)}">{restore.status}</span>
                    {#if restore.error_message}
                      <div class="mt-1 max-w-[16rem] truncate text-[11px] text-error" title={restore.error_message}>{restore.error_message}</div>
                    {/if}
                  </td>
                  <td class="text-xs whitespace-nowrap">
                    <div>{formatDate(restore.started_at || restore.created_at)}</div>
                    <div class="text-[11px] text-base-content/50">{timeAgo(restore.created_at)}</div>
                  </td>
                  <td class="text-xs">{formatDuration(restore.duration_ms)}</td>
                  <td class="text-xs">{restore.triggered_by_name || 'system'}</td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canRestore && (restore.status === 'pending' || restore.status === 'running')}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-error"
                          onclick={() => cancel(restore)}
                          disabled={cancellingId === restore.id}
                          title="Cancel restore"
                          aria-label="Cancel restore"
                        >
                          {#if cancellingId === restore.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <Ban size={14} />
                          {/if}
                        </button>
                      {/if}
                      {#if canRestore && restore.snapshot_id && restore.target_server_id && restore.status !== 'pending' && restore.status !== 'running'}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-info"
                          onclick={() => rerun(restore)}
                          disabled={loadingRerunId === restore.id}
                          title="Run restore again"
                          aria-label="Run restore again"
                        >
                          {#if loadingRerunId === restore.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <RotateCcw size={14} />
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
</div>

{#if rerunSnapshot && rerunRestore}
  {#key rerunRestore.id}
    <RestoreModal
      snapshot={rerunSnapshot}
      {servers}
      initialTargetServerId={rerunRestore.target_server_id ?? ''}
      initialTargetDatabase={rerunRestore.target_database}
      initialOptions={rerunRestore.options ?? {}}
      onclose={closeRerun}
      ondone={rerunDone}
    />
  {/key}
{/if}
