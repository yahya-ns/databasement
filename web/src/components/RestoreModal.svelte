<script lang="ts">
  import { ShieldAlert } from '@lucide/svelte';
  import { api } from '../lib/api';
  import { app } from '../lib/state.svelte';
  import { databaseTypeLabel, supportsRestore } from '../lib/format';
  import type { DatabaseServer, Job, RestoreOptions, RestorePreview, Snapshot } from '../lib/types';
  import Modal from './Modal.svelte';

  interface Props {
    snapshot: Snapshot | null;
    servers: DatabaseServer[];
    initialTargetServerId?: string;
    initialTargetDatabase?: string;
    initialOptions?: RestoreOptions;
    onclose: () => void;
    ondone: (job: Job) => void;
  }

  let {
    snapshot,
    servers,
    initialTargetServerId = '',
    initialTargetDatabase = '',
    initialOptions = {},
    onclose,
    ondone,
  }: Props = $props();

  let targetServerId = $state('');
  let targetDatabase = $state('');
  let forceDatabase = $state(false);
  let ownerUser = $state('');
  let parallelRestore = $state(false);
  let preview = $state<RestorePreview | null>(null);
  let submitting = $state(false);
  let error = $state('');
  let previewSeq = 0;

  const eligibleServers = $derived(
    snapshot ? servers.filter((s) => s.database_type === snapshot.database_type) : []
  );

  $effect(() => {
    const snap = snapshot;
    if (!snap) {
      return;
    }
    error = '';
    submitting = false;
    preview = null;
    targetDatabase = initialTargetDatabase || snap.database_name;
    const options = servers.filter((s) => s.database_type === snap.database_type);
    targetServerId =
      initialTargetServerId && options.some((s) => s.id === initialTargetServerId)
        ? initialTargetServerId
        : options.length > 0
          ? options[0].id
          : '';
    forceDatabase = Boolean(initialOptions.force_database);
    ownerUser = initialOptions.owner_user ?? '';
    parallelRestore = Boolean(initialOptions.parallel_restore);
  });

  $effect(() => {
    const snap = snapshot;
    const target = targetServerId;
    const database = targetDatabase;
    const force = forceDatabase;
    const owner = ownerUser;
    const parallel = parallelRestore;
    if (!snap || !target) {
      preview = null;
      return;
    }
    const seq = ++previewSeq;
    const params = new URLSearchParams({
      snapshot_id: snap.id,
      target_server_id: target,
      target_database_name: database,
      force_database: String(force),
      parallel_restore: String(parallel),
    });
    if (owner.trim()) {
      params.set('owner_user', owner.trim());
    }
    api
      .get<{ preview: RestorePreview }>(`/api/v1/restores/preview?${params.toString()}`)
      .then((res) => {
        if (seq === previewSeq) {
          preview = res.preview;
        }
      })
      .catch(() => {
        if (seq === previewSeq) {
          preview = null;
        }
      });
  });

  const selectedServer = $derived(servers.find((s) => s.id === targetServerId) ?? null);
  const compatible = $derived(preview ? preview.compatible : true);

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!snapshot) {
      return;
    }
    error = '';
    submitting = true;
    try {
      const res = await api.post<{ job: Job }>(`/api/v1/snapshots/${encodeURIComponent(snapshot.id)}/restore`, {
        target_server_id: targetServerId,
        target_database_name: targetDatabase,
        options: {
          force_database: forceDatabase,
          owner_user: ownerUser.trim(),
          parallel_restore: parallelRestore,
        },
      });
      app.toast('Restore job queued.');
      ondone(res.job);
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to start the restore.';
      app.notifyError(err);
    } finally {
      submitting = false;
    }
  }
</script>

<Modal open={snapshot !== null} title="Restore snapshot" size="md" {onclose}>
  {#if snapshot}
    <form onsubmit={submit} class="space-y-4">
      <div class="rounded-box bg-base-200/70 p-3 text-sm">
        <div class="mt-1 flex justify-between gap-4">
          <span class="text-base-content/60">Database</span>
          <span class="min-w-0 truncate font-mono text-xs" title={snapshot.database_name}>{snapshot.database_name}</span>
        </div>
        <div class="mt-1 flex justify-between gap-2">
          <span class="text-base-content/60">Type</span>
          <span>{databaseTypeLabel(snapshot.database_type)}</span>
        </div>
        <div class="mt-1 flex justify-between gap-4">
          <span class="text-base-content/60">Snapshot</span>
          <span class="min-w-0 truncate font-mono text-xs" title={snapshot.filename}>{snapshot.filename}</span>
        </div>
      </div>

      {#if !supportsRestore(snapshot.database_type)}
        <div class="alert alert-warning alert-soft text-sm">
          <ShieldAlert size={18} />
          <span>Automated restore is not supported for {databaseTypeLabel(snapshot.database_type)}.</span>
        </div>
      {:else if eligibleServers.length === 0}
        <div class="alert alert-warning alert-soft text-sm">
          <ShieldAlert size={18} />
          <span>Add a {databaseTypeLabel(snapshot.database_type)} server before restoring this snapshot.</span>
        </div>
      {:else}
        <div class="alert alert-warning alert-soft text-xs">
          <ShieldAlert size={18} />
          <span>Restoring replaces the target database contents. This action cannot be undone.</span>
        </div>
      {/if}

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Target server</span>
        <select class="select select-bordered w-full" bind:value={targetServerId} disabled={eligibleServers.length === 0}>
          {#if eligibleServers.length === 0}
            <option value="">No compatible servers</option>
          {:else}
            {#each eligibleServers as server (server.id)}
              <option value={server.id}>{server.name}{server.agent_name ? ` (agent: ${server.agent_name})` : ''}</option>
            {/each}
          {/if}
        </select>
      </label>

      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Target database name</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type="text"
          bind:value={targetDatabase}
          placeholder={snapshot.database_name}
          autocomplete="off"
        />
        <span class="mt-1 text-xs text-base-content/60">
          {#if snapshot.database_type === 'sqlite' || snapshot.database_type === 'firebird'}
            File path to restore to (leave as the original path to overwrite it).
          {:else}
            Letters, digits and underscores only.
          {/if}
        </span>
      </label>

      {#if preview?.can_owner_user}
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">
            {preview.preserves_privileges
              ? 'Set database owner before restore'
              : 'Transfer database ownership to user before restore'}
          </span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="text"
            bind:value={ownerUser}
            placeholder="PostgreSQL username (leave empty to skip)"
            autocomplete="off"
          />
          {#if preview.ownership_statements?.length}
            <pre class="mt-2 overflow-x-auto rounded-box bg-base-200 p-3 text-xs"><code class="select-all">{preview.ownership_statements.join('\n')}</code></pre>
          {/if}
        </label>
      {/if}

      {#if preview?.can_force_database}
        <label class="flex cursor-pointer items-start gap-3">
          <input type="checkbox" class="checkbox checkbox-sm mt-0.5" bind:checked={forceDatabase} />
          <span class="min-w-0">
            <span class="block text-sm">Drop and recreate database before restore</span>
            <span class="block text-xs text-base-content/60">
              Only needed for a completely clean database. Existing tables not in the snapshot will be removed.
            </span>
          </span>
        </label>
      {/if}

      {#if preview?.can_parallel_restore}
        <label class="flex cursor-pointer items-start gap-3">
          <input type="checkbox" class="checkbox checkbox-sm mt-0.5" bind:checked={parallelRestore} />
          <span class="min-w-0">
            <span class="block text-sm">Parallel restore (4 jobs)</span>
            <span class="block text-xs text-base-content/60">
              Faster for large custom-format snapshots. Leave off if extension tables reference each other.
            </span>
          </span>
        </label>
      {/if}

      {#if preview?.errors?.length}
        <div class="alert alert-error alert-soft text-xs">
          <ul class="list-disc pl-4">
            {#each preview.errors as item (item)}
              <li>{item}</li>
            {/each}
          </ul>
        </div>
      {/if}
      {#if preview?.warnings?.length}
        <div class="alert alert-warning alert-soft text-xs">
          <ul class="list-disc pl-4">
            {#each preview.warnings as item (item)}
              <li>{item}</li>
            {/each}
          </ul>
        </div>
      {/if}

      {#if error}
        <div class="alert alert-error alert-soft text-sm"><span>{error}</span></div>
      {/if}

      <div class="modal-action">
        <button type="button" class="btn btn-ghost" onclick={onclose} disabled={submitting}>Cancel</button>
        <button
          type="submit"
          class="btn btn-primary"
          disabled={submitting || eligibleServers.length === 0 || !targetServerId || !supportsRestore(snapshot.database_type) || !compatible}
        >
          {#if submitting}<span class="loading loading-spinner loading-sm"></span>{/if}
          Start restore{selectedServer ? ` on ${selectedServer.name}` : ''}
        </button>
      </div>
    </form>
  {/if}
</Modal>
