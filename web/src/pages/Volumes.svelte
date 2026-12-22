<script lang="ts">
  import { FolderOpen, HardDrive, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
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
  let path = $state('');
  let formError = $state('');
  let saving = $state(false);
  let testingId = $state('');
  let deletingId = $state('');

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

  function openCreate() {
    editing = null;
    name = '';
    path = '';
    formError = '';
    modalOpen = true;
  }

  function openEdit(volume: Volume) {
    editing = volume;
    name = volume.name;
    path = typeof volume.config?.path === 'string' ? volume.config.path : '';
    formError = '';
    modalOpen = true;
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    formError = '';
    saving = true;
    try {
      const payload = { name: name.trim(), type: 'local', config: { path: path.trim() } };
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
    return typeof volume.config?.path === 'string' ? volume.config.path : '';
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Volumes</h1>
      <p class="mt-1 text-sm text-base-content/60">Storage destinations where snapshot archives are written.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
      {#if canManage}
        <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
          <Plus size={15} /> Add volume
        </button>
      {/if}
    </div>
  </div>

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
            <p class="mt-1 text-sm text-base-content/60">Create a local volume so backups have somewhere to be stored.</p>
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
                <th>Path</th>
                <th>Used</th>
                <th>Snapshots</th>
                <th>Created</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each volumes as volume (volume.id)}
                <tr class="hover">
                  <td class="font-semibold">{volume.name}</td>
                  <td><span class="badge badge-outline badge-sm">{volume.type}</span></td>
                  <td>
                    <span class="inline-flex max-w-[20rem] items-center gap-1.5 font-mono text-xs break-all text-base-content/80">
                      <FolderOpen size={13} class="shrink-0 text-base-content/40" />
                      {configPath(volume) || '—'}
                    </span>
                  </td>
                  <td class="text-xs">{formatBytes(volume.used_bytes)}</td>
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
    <span>Only local storage volumes are available in this version. Cloud and remote connectors can be added later without changing backup configurations.</span>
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
      <select class="select select-bordered w-full" value="local" disabled>
        <option value="local">Local Storage</option>
      </select>
    </label>

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Directory path</span>
      <input class="input input-bordered w-full font-mono text-sm" type="text" bind:value={path} placeholder="/var/lib/databasement/backups" required />
      <span class="mt-1 text-xs text-base-content/60">
        Absolute directory on the server (or agent host). It must exist and be writable by the Databasement process.
      </span>
    </label>

    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (modalOpen = false)} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={saving}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Create volume'}
      </button>
    </div>
  </form>
</Modal>
