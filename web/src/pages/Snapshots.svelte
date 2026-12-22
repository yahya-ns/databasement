<script lang="ts">
  import {
    AlertTriangle,
    Camera,
    Download,
    Lock,
    LockOpen,
    MessageSquareText,
    RefreshCw,
    RotateCcw,
    Search,
    ShieldCheck,
    Trash2,
  } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import RestoreModal from '../components/RestoreModal.svelte';
  import { api } from '../lib/api';
  import {
    databaseTypeLabel,
    formatBytes,
    formatDate,
    supportsRestore,
    timeAgo,
  } from '../lib/format';
  import { navigate } from '../lib/router.svelte';
  import { app } from '../lib/state.svelte';
  import type { DatabaseServer, Snapshot, VerifySnapshotFilesResult } from '../lib/types';

  let snapshots = $state<Snapshot[]>([]);
  let servers = $state<DatabaseServer[]>([]);
  let loading = $state(true);
  let error = $state('');
  let search = $state('');
  let serverFilter = $state('');
  let fileFilter = $state<'' | 'missing' | 'present'>('');

  let restoreTarget = $state<Snapshot | null>(null);
  let commentTarget = $state<Snapshot | null>(null);
  let commentDraft = $state('');
  let savingComment = $state(false);
  let verifying = $state(false);
  let busyId = $state('');
  let selected = $state<string[]>([]);
  let allMatching = $state(false);
  let bulkBusy = $state(false);

  const canDownload = $derived(app.can('download-snapshots'));
  const canDelete = $derived(app.can('delete-snapshots'));
  const canRestore = $derived(app.can('operate-restores'));
  const canComment = $derived(app.can('run-backups'));
  const canVerify = $derived(app.can('manage-backup-settings'));
  const hasFilters = $derived(search.trim() !== '' || serverFilter !== '' || fileFilter !== '');
  const totalBytes = $derived(snapshots.reduce((sum, snap) => sum + (snap.file_size || 0), 0));
  const selectable = $derived(snapshots.filter((snap) => !snap.locked && !snap.deleting));
  const selectedSet = $derived(new Set(selected));
  const pageFullySelected = $derived(selectable.length > 0 && selectable.every((snap) => selectedSet.has(snap.id)));
  const hasSelection = $derived(selected.length > 0 || allMatching);

  let loadSeq = 0;

  async function load() {
    const seq = ++loadSeq;
    loading = true;
    error = '';
    try {
      const params = new URLSearchParams({ limit: '200' });
      const term = search.trim();
      if (term) {
        params.set('search', term);
      }
      if (serverFilter) {
        params.set('server_id', serverFilter);
      }
      if (fileFilter === 'missing') {
        params.set('file_missing', 'true');
      } else if (fileFilter === 'present') {
        params.set('file_missing', 'false');
      }
      const [snapRes, serverRes] = await Promise.all([
        api.get<{ snapshots: Snapshot[] }>(`/api/v1/snapshots?${params.toString()}`),
        servers.length === 0
          ? api.get<{ servers: DatabaseServer[] }>('/api/v1/servers')
          : Promise.resolve(null),
      ]);
      if (seq !== loadSeq) {
        return;
      }
      snapshots = snapRes.snapshots ?? [];
      if (serverRes) {
        servers = serverRes.servers ?? [];
      }
    } catch (err) {
      if (seq !== loadSeq) {
        return;
      }
      error = err instanceof Error ? err.message : 'Unable to load snapshots.';
    } finally {
      if (seq === loadSeq) {
        loading = false;
      }
    }
  }

  $effect(() => {
    // Track the filter inputs and reload from the API (debounced while typing a search).
    search;
    serverFilter;
    fileFilter;
    selected = [];
    allMatching = false;
    const delay = search.trim() ? 250 : 0;
    const timer = setTimeout(() => {
      void load();
    }, delay);
    return () => clearTimeout(timer);
  });

  function updateSnapshot(updated: Snapshot) {
    snapshots = snapshots.map((snap) => (snap.id === updated.id ? updated : snap));
  }

  function clearSelection() {
    selected = [];
    allMatching = false;
  }

  function toggleSelected(snap: Snapshot) {
    allMatching = false;
    selected = selectedSet.has(snap.id) ? selected.filter((id) => id !== snap.id) : [...selected, snap.id];
  }

  function toggleSelectAll() {
    allMatching = false;
    selected = pageFullySelected ? [] : selectable.map((snap) => snap.id);
  }

  $effect(() => {
    if (!snapshots.some((snap) => snap.deleting)) {
      return;
    }
    const timer = setTimeout(() => void load(), 2000);
    return () => clearTimeout(timer);
  });

  async function toggleLock(snap: Snapshot) {
    busyId = snap.id;
    try {
      const res = await api.post<{ snapshot: Snapshot }>(`/api/v1/snapshots/${encodeURIComponent(snap.id)}/lock`, {
        locked: !snap.locked,
      });
      updateSnapshot(res.snapshot);
      app.toast(res.snapshot.locked ? 'Snapshot locked.' : 'Snapshot unlocked.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      busyId = '';
    }
  }

  async function remove(snap: Snapshot) {
    const ok = await app.ask({
      title: 'Delete snapshot',
      message: `Delete snapshot "${snap.filename}" and its stored archive files? This cannot be undone.`,
      confirmLabel: 'Delete snapshot',
      danger: true,
    });
    if (!ok) {
      return;
    }
    busyId = snap.id;
    try {
      await api.del(`/api/v1/snapshots/${encodeURIComponent(snap.id)}`);
      updateSnapshot({ ...snap, deleting: true });
      app.toast('Snapshot deletion started.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      busyId = '';
    }
  }

  async function removeSelected() {
    if (!hasSelection) {
      return;
    }
    const label = allMatching ? 'all matching snapshots' : `${selected.length} selected snapshot${selected.length === 1 ? '' : 's'}`;
    const ok = await app.ask({
      title: 'Delete snapshots',
      message: `Delete ${label} and their stored archive files? Locked or in-progress snapshots are skipped. This cannot be undone.`,
      confirmLabel: 'Delete snapshots',
      danger: true,
    });
    if (!ok) {
      return;
    }
    bulkBusy = true;
    try {
      let body: Record<string, unknown>;
      if (allMatching) {
        body = {
          all_matching: true,
          server_id: serverFilter,
          search: search.trim(),
          file_missing: fileFilter === 'missing' ? true : fileFilter === 'present' ? false : undefined,
        };
      } else {
        body = { ids: selected };
      }
      const res = await api.post<{ queued: number }>('/api/v1/snapshots/bulk-delete', body);
      clearSelection();
      await load();
      app.toast(`${res.queued} snapshot${res.queued === 1 ? '' : 's'} queued for deletion.`);
    } catch (err) {
      app.notifyError(err);
    } finally {
      bulkBusy = false;
    }
  }

  function openComment(snap: Snapshot) {
    commentTarget = snap;
    commentDraft = snap.comment ?? '';
  }

  async function saveComment(event: SubmitEvent) {
    event.preventDefault();
    if (!commentTarget) {
      return;
    }
    savingComment = true;
    try {
      const res = await api.post<{ snapshot: Snapshot }>(
        `/api/v1/snapshots/${encodeURIComponent(commentTarget.id)}/comment`,
        { comment: commentDraft }
      );
      updateSnapshot(res.snapshot);
      commentTarget = null;
      app.toast('Comment saved.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      savingComment = false;
    }
  }

  async function verifyFiles() {
    verifying = true;
    try {
      const res = await api.post<{ result: VerifySnapshotFilesResult }>('/api/v1/snapshots/verify');
      const result = res.result;
      await load();
      const newly = result.newly_missing > 0 ? ` (${result.newly_missing} newly missing)` : '';
      if (result.missing_files > 0) {
        app.toast(
          `Checked ${result.files} file(s) across ${result.snapshots} snapshot(s): ${result.missing_files} missing${newly}.`,
          'error'
        );
      } else {
        app.toast(`Checked ${result.files} file(s) across ${result.snapshots} snapshot(s): all files present.`);
      }
    } catch (err) {
      app.notifyError(err);
    } finally {
      verifying = false;
    }
  }

  function finishRestore() {
    restoreTarget = null;
    navigate('/restores');
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Snapshots</h1>
      <p class="mt-1 text-sm text-base-content/60">Every backup archive stored by this organization.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      {#if canVerify}
        <button type="button" class="btn btn-ghost btn-sm" onclick={verifyFiles} disabled={verifying}>
          {#if verifying}
            <span class="loading loading-spinner loading-xs"></span>
          {:else}
            <ShieldCheck size={15} />
          {/if}
          Verify files
        </button>
      {/if}
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
    </div>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-base-300 p-4">
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <label class="input input-bordered input-sm flex w-full max-w-xs items-center gap-2">
            <Search size={15} class="text-base-content/50" />
            <input
              type="search"
              class="grow"
              placeholder="Search database, server, file, comment, ID…"
              bind:value={search}
            />
          </label>
          <select class="select select-bordered select-sm w-full max-w-[14rem]" bind:value={serverFilter} aria-label="Filter by server">
            <option value="">All servers</option>
            {#each servers as server (server.id)}
              <option value={server.id}>{server.name}</option>
            {/each}
          </select>
          <select class="select select-bordered select-sm w-full max-w-[12rem]" bind:value={fileFilter} aria-label="Filter by file status">
            <option value="">All files</option>
            <option value="missing">File missing</option>
            <option value="present">Files present</option>
          </select>
        </div>
        <div class="text-xs text-base-content/50">
          {snapshots.length} snapshot{snapshots.length === 1 ? '' : 's'} · {formatBytes(totalBytes)}
        </div>
      </div>

      {#if canDelete && hasSelection}
        <div class="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-base-300 bg-base-200 px-4 py-2 text-sm">
          {#if allMatching}
            <span>All snapshots matching the current filters are selected.</span>
          {:else}
            <span>{selected.length} snapshot{selected.length === 1 ? '' : 's'} selected</span>
            {#if pageFullySelected}
              <button type="button" class="btn btn-link btn-xs px-0" onclick={() => (allMatching = true)}>
                Select all matching snapshots
              </button>
            {/if}
          {/if}
          <button type="button" class="btn btn-ghost btn-xs" onclick={clearSelection}>Clear selection</button>
          <button type="button" class="btn btn-error btn-xs ml-auto" onclick={removeSelected} disabled={bulkBusy}>
            {#if bulkBusy}
              <span class="loading loading-spinner loading-xs"></span>
            {:else}
              <Trash2 size={14} />
            {/if}
            Delete
          </button>
        </div>
      {/if}

      {#if loading && snapshots.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading snapshots…
        </div>
      {:else if snapshots.length === 0 && !hasFilters}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <Camera size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No snapshots yet</h2>
            <p class="mt-1 text-sm text-base-content/60">Run a backup from a database server and its snapshot will appear here.</p>
          </div>
          <button type="button" class="btn btn-primary btn-sm" onclick={() => navigate('/servers')}>Go to database servers</button>
        </div>
      {:else if snapshots.length === 0}
        <div class="p-10 text-center text-sm text-base-content/60">No snapshots match the current filters.</div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                {#if canDelete}
                  <th class="w-8">
                    <input
                      type="checkbox"
                      class="checkbox checkbox-xs"
                      checked={pageFullySelected}
                      disabled={selectable.length === 0 || allMatching}
                      onchange={toggleSelectAll}
                      aria-label="Select all snapshots on this page"
                    />
                  </th>
                {/if}
                <th>Database</th>
                <th>Server</th>
                <th>Archive</th>
                <th>Method</th>
                <th>Created</th>
                <th>Comment</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each snapshots as snap (snap.id)}
                <tr class="hover">
                  {#if canDelete}
                    <td>
                      <input
                        type="checkbox"
                        class="checkbox checkbox-xs"
                        checked={allMatching || selectedSet.has(snap.id)}
                        disabled={snap.locked || snap.deleting || allMatching}
                        onchange={() => toggleSelected(snap)}
                        aria-label={`Select snapshot ${snap.filename}`}
                      />
                    </td>
                  {/if}
                  <td>
                    <div class="font-mono text-xs break-all">{snap.database_name}</div>
                    <div class="mt-0.5 flex items-center gap-1.5">
                      <span class="badge badge-outline badge-xs">{databaseTypeLabel(snap.database_type)}</span>
                      {#if snap.locked}
                        <span class="badge badge-warning badge-xs gap-1"><Lock size={10} /> locked</span>
                      {/if}
                      {#if snap.deleting}
                        <span class="badge badge-info badge-xs gap-1">
                          <span class="loading loading-spinner loading-xs"></span> Deleting
                        </span>
                      {/if}
                      {#if snap.file_missing}
                        <span
                          class="badge badge-error badge-xs gap-1"
                          title="At least one snapshot copy is missing on its storage volume. Run 'Verify files' to refresh this status."
                        >
                          <AlertTriangle size={10} /> File missing
                        </span>
                      {/if}
                    </div>
                  </td>
                  <td class="text-xs">{snap.server_name || '—'}</td>
                  <td>
                    <div class="max-w-[16rem] truncate font-mono text-[11px]" title={snap.filename}>{snap.filename}</div>
                    <div class="text-[11px] text-base-content/50">
                      {formatBytes(snap.file_size)} · {snap.compression_type || 'gzip'}
                    </div>
                    {#if snap.files?.some((file) => file.error)}
                      <div class="mt-1 flex flex-wrap gap-1">
                        {#each snap.files as file (file.id)}
                          {#if file.error}
                            <span class="badge badge-error badge-xs" title={file.error}>
                              {file.volume_name || 'volume'}: {file.error}
                            </span>
                          {/if}
                        {/each}
                      </div>
                    {/if}
                  </td>
                  <td><span class="badge badge-ghost badge-xs">{snap.method || 'manual'}</span></td>
                  <td class="text-xs whitespace-nowrap">
                    <div>{formatDate(snap.created_at)}</div>
                    <div class="text-[11px] text-base-content/50">{timeAgo(snap.created_at)}</div>
                  </td>
                  <td class="max-w-[12rem]">
                    {#if snap.comment}
                      <span class="line-clamp-2 text-xs text-base-content/70" title={snap.comment}>{snap.comment}</span>
                    {:else}
                      <span class="text-xs text-base-content/30">—</span>
                    {/if}
                  </td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canDownload}
                        <a
                          class="btn btn-ghost btn-xs"
                          href={`/api/v1/snapshots/${encodeURIComponent(snap.id)}/download`}
                          title="Download archive"
                          aria-label="Download archive"
                        >
                          <Download size={14} />
                        </a>
                      {/if}
                      {#if canRestore && supportsRestore(snap.database_type)}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-info"
                          onclick={() => (restoreTarget = snap)}
                          title="Restore snapshot"
                          aria-label="Restore snapshot"
                        >
                          <RotateCcw size={14} />
                        </button>
                      {/if}
                      {#if canComment}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => openComment(snap)}
                          title="Edit comment"
                          aria-label="Edit comment"
                        >
                          <MessageSquareText size={14} />
                        </button>
                      {/if}
                      {#if canDelete}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs {snap.locked ? 'text-warning' : ''}"
                          onclick={() => toggleLock(snap)}
                          disabled={busyId === snap.id}
                          title={snap.locked ? 'Unlock snapshot' : 'Lock snapshot'}
                          aria-label={snap.locked ? 'Unlock snapshot' : 'Lock snapshot'}
                        >
                          {#if snap.locked}
                            <LockOpen size={14} />
                          {:else}
                            <Lock size={14} />
                          {/if}
                        </button>
                        {#if !snap.locked && !snap.deleting}
                          <button
                            type="button"
                            class="btn btn-ghost btn-xs text-error"
                            onclick={() => remove(snap)}
                            disabled={busyId === snap.id}
                            title="Delete snapshot"
                            aria-label="Delete snapshot"
                          >
                            {#if busyId === snap.id}
                              <span class="loading loading-spinner loading-xs"></span>
                            {:else}
                              <Trash2 size={14} />
                            {/if}
                          </button>
                        {/if}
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

<Modal
  open={commentTarget !== null}
  title="Snapshot comment"
  size="sm"
  onclose={() => (commentTarget = null)}
>
  <form onsubmit={saveComment} class="space-y-4">
    <p class="font-mono text-xs break-all text-base-content/60">{commentTarget?.filename}</p>
    <textarea
      class="textarea textarea-bordered min-h-24 w-full"
      bind:value={commentDraft}
      placeholder="Add a note about this snapshot…"
      maxlength="1000"
    ></textarea>
    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (commentTarget = null)} disabled={savingComment}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={savingComment}>
        {#if savingComment}<span class="loading loading-spinner loading-xs"></span>{/if}
        Save comment
      </button>
    </div>
  </form>
</Modal>

<RestoreModal snapshot={restoreTarget} {servers} onclose={() => (restoreTarget = null)} ondone={finishRestore} />
