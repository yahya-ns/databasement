<script lang="ts">
  import { ShieldAlert } from '@lucide/svelte';
  import { api } from '../lib/api';
  import { app } from '../lib/state.svelte';
  import { databaseTypeLabel, supportsRestore } from '../lib/format';
  import type { DatabaseServer, Job, Snapshot } from '../lib/types';
  import Modal from './Modal.svelte';

  interface Props {
    snapshot: Snapshot | null;
    servers: DatabaseServer[];
    onclose: () => void;
    ondone: (job: Job) => void;
  }

  let { snapshot, servers, onclose, ondone }: Props = $props();

  let targetServerId = $state('');
  let targetDatabase = $state('');
  let submitting = $state(false);
  let error = $state('');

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
    targetDatabase = snap.database_name;
    const options = servers.filter((s) => s.database_type === snap.database_type);
    targetServerId = options.length > 0 ? options[0].id : '';
  });

  const selectedServer = $derived(servers.find((s) => s.id === targetServerId) ?? null);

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
        <div class="flex justify-between gap-2">
          <span class="text-base-content/60">Database</span>
          <span class="font-mono text-xs">{snapshot.database_name}</span>
        </div>
        <div class="mt-1 flex justify-between gap-2">
          <span class="text-base-content/60">Type</span>
          <span>{databaseTypeLabel(snapshot.database_type)}</span>
        </div>
        <div class="mt-1 flex justify-between gap-2">
          <span class="text-base-content/60">Snapshot</span>
          <span class="font-mono text-xs">{snapshot.filename}</span>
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

      {#if error}
        <div class="alert alert-error alert-soft text-sm"><span>{error}</span></div>
      {/if}

      <div class="modal-action">
        <button type="button" class="btn btn-ghost" onclick={onclose} disabled={submitting}>Cancel</button>
        <button
          type="submit"
          class="btn btn-primary"
          disabled={submitting || eligibleServers.length === 0 || !targetServerId || !supportsRestore(snapshot.database_type)}
        >
          {#if submitting}<span class="loading loading-spinner loading-sm"></span>{/if}
          Start restore{selectedServer ? ` on ${selectedServer.name}` : ''}
        </button>
      </div>
    </form>
  {/if}
</Modal>
