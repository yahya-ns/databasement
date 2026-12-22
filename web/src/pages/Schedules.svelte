<script lang="ts">
  import { CalendarClock, Clock, Pencil, Plus, RefreshCw, Trash2 } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import { api } from '../lib/api';
  import { databaseTypeLabel, formatDate, timeAgo } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { Schedule } from '../lib/types';

  interface ScheduleBackup {
    id: string;
    server_id: string;
    server_name: string;
    database_type: string;
    backup_schedule_id: string | null;
    database_selection_mode: string;
    database_names: string[];
    database_include_pattern: string;
  }

  let schedules = $state<Schedule[]>([]);
  let backups = $state<ScheduleBackup[]>([]);
  let loading = $state(true);
  let error = $state('');
  let modalOpen = $state(false);
  let editing = $state<Schedule | null>(null);
  let name = $state('');
  let expression = $state('');
  let selectedBackupIds = $state<string[]>([]);
  let formError = $state('');
  let saving = $state(false);
  let deletingId = $state('');

  const canManage = $derived(app.can('manage-backup-settings'));

  const canSave = $derived(name.trim() !== '' && expression.trim() !== '' && !saving);

  const attachedBySchedule = $derived(
    new Map(schedules.map((schedule) => [schedule.id, targetBackups(schedule.id)]))
  );

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<{ schedules: Schedule[]; backups: ScheduleBackup[] }>('/api/v1/schedules');
      schedules = res.schedules ?? [];
      backups = res.backups ?? [];
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load schedules.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  function targetBackups(scheduleId: string): ScheduleBackup[] {
    return backups.filter((b) => b.backup_schedule_id === scheduleId);
  }

  function openCreate() {
    editing = null;
    name = '';
    expression = '0 2 * * *';
    selectedBackupIds = [];
    formError = '';
    modalOpen = true;
  }

  function openEdit(schedule: Schedule) {
    editing = schedule;
    name = schedule.name;
    expression = schedule.expression;
    selectedBackupIds = backups.filter((b) => b.backup_schedule_id === schedule.id).map((b) => b.id);
    formError = '';
    modalOpen = true;
  }

  function toggleBackup(id: string) {
    selectedBackupIds = selectedBackupIds.includes(id)
      ? selectedBackupIds.filter((item) => item !== id)
      : [...selectedBackupIds, id];
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    formError = '';
    saving = true;
    try {
      const payload = {
        name: name.trim(),
        expression: expression.trim(),
        backup_ids: selectedBackupIds,
      };
      if (editing) {
        await api.put(`/api/v1/schedules/${encodeURIComponent(editing.id)}`, payload);
        app.toast('Schedule updated.');
      } else {
        await api.post('/api/v1/schedules', payload);
        app.toast('Schedule created.');
      }
      modalOpen = false;
      await load();
    } catch (err) {
      formError = err instanceof Error ? err.message : 'Unable to save the schedule.';
    } finally {
      saving = false;
    }
  }

  async function remove(schedule: Schedule) {
    const ok = await app.ask({
      title: 'Delete schedule',
      message: `Delete the schedule "${schedule.name}"? Backups attached to it will return to manual only.`,
      confirmLabel: 'Delete schedule',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = schedule.id;
    try {
      await api.del(`/api/v1/schedules/${encodeURIComponent(schedule.id)}`);
      app.toast('Schedule deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = '';
    }
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Schedules</h1>
      <p class="mt-1 text-sm text-base-content/60">Cron schedules that automatically trigger backups. Times are evaluated in UTC.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
      {#if canManage}
        <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
          <Plus size={15} /> Add schedule
        </button>
      {/if}
    </div>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      {#if loading && schedules.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading schedules…
        </div>
      {:else if schedules.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <CalendarClock size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No schedules yet</h2>
            <p class="mt-1 text-sm text-base-content/60">Create a cron schedule and attach backup configurations to run them automatically.</p>
          </div>
          {#if canManage}
            <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}><Plus size={15} /> Add schedule</button>
          {/if}
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Schedule</th>
                <th>Expression</th>
                <th>Backups</th>
                <th>Last checked</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each schedules as schedule (schedule.id)}
                <tr class="hover">
                  <td>
                    <div class="font-semibold">{schedule.name}</div>
                    <div class="text-[11px] text-base-content/50">Created {formatDate(schedule.created_at)}</div>
                  </td>
                  <td><code class="rounded bg-base-200 px-2 py-0.5 text-xs">{schedule.expression}</code></td>
                  <td>
                    {#if (attachedBySchedule.get(schedule.id)?.length ?? 0) > 0}
                      <div class="flex max-w-[22rem] flex-wrap gap-1">
                        {#each attachedBySchedule.get(schedule.id) ?? [] as backup (backup.id)}
                          <span class="badge badge-ghost badge-sm">
                            {backup.server_name}
                            <span class="ml-1 text-[10px] text-base-content/50">{databaseTypeLabel(backup.database_type)}</span>
                          </span>
                        {/each}
                      </div>
                    {:else if schedule.backup_count > 0}
                      <span class="text-[11px] text-base-content/50">{schedule.backup_count} backup(s)</span>
                    {:else}
                      <span class="text-xs text-base-content/40">None attached</span>
                    {/if}
                  </td>
                  <td class="text-xs whitespace-nowrap">
                    {#if schedule.last_checked_at}
                      <div>{timeAgo(schedule.last_checked_at)}</div>
                      <div class="text-[11px] text-base-content/50">{formatDate(schedule.last_checked_at)}</div>
                    {:else}
                      <span class="text-base-content/40">Not run yet</span>
                    {/if}
                  </td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canManage}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => openEdit(schedule)}
                          title="Edit schedule"
                          aria-label="Edit schedule"
                        >
                          <Pencil size={14} />
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-error"
                          onclick={() => remove(schedule)}
                          disabled={deletingId === schedule.id}
                          title="Delete schedule"
                          aria-label="Delete schedule"
                        >
                          {#if deletingId === schedule.id}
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
    <Clock size={18} />
    <span>Use a standard 5-field cron expression (minute, hour, day of month, month, day of week), for example <code class="font-mono">0 2 * * *</code> for daily at 02:00 UTC or <code class="font-mono">0 */6 * * *</code> every six hours.</span>
  </div>
</div>

<Modal open={modalOpen} title={editing ? 'Edit schedule' : 'Add schedule'} size="md" onclose={() => (modalOpen = false)}>
  <form onsubmit={save} class="space-y-4">
    {#if formError}
      <div class="alert alert-error alert-soft text-sm"><span>{formError}</span></div>
    {/if}

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Name</span>
      <input class="input input-bordered w-full" type="text" bind:value={name} placeholder="Nightly backups" required maxlength="255" />
    </label>

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Cron expression (UTC)</span>
      <input
        class="input input-bordered w-full font-mono text-sm"
        type="text"
        bind:value={expression}
        placeholder="0 2 * * *"
        spellcheck="false"
        required
      />
      <span class="mt-1 text-xs text-base-content/60">Minute hour day-of-month month day-of-week. Evaluated in UTC.</span>
    </label>

    <div>
      <span class="label-text mb-2 block text-sm font-medium">Backup configurations</span>
      {#if backups.length === 0}
        <div class="rounded-box border border-dashed border-base-content/20 p-4 text-center text-xs text-base-content/60">
          No backup configurations exist yet. Add a database server with a backup configuration first.
        </div>
      {:else}
        <div class="max-h-56 space-y-1 overflow-y-auto rounded-box border border-base-300 p-2">
          {#each backups as backup (backup.id)}
            <label class="flex cursor-pointer items-start gap-3 rounded px-2 py-1.5 hover:bg-base-200/60">
              <input
                type="checkbox"
                class="checkbox checkbox-primary checkbox-sm mt-0.5"
                checked={selectedBackupIds.includes(backup.id)}
                onchange={() => toggleBackup(backup.id)}
              />
              <span class="min-w-0">
                <span class="block truncate text-sm font-medium">{backup.server_name}</span>
                <span class="block text-[11px] text-base-content/50">
                  {databaseTypeLabel(backup.database_type)} · {backup.database_selection_mode || 'all'} mode
                </span>
              </span>
            </label>
          {/each}
        </div>
        <span class="mt-1 block text-xs text-base-content/60">Selected backups run when this schedule fires. A backup can only belong to one schedule.</span>
      {/if}
    </div>

    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (modalOpen = false)} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={!canSave}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Create schedule'}
      </button>
    </div>
  </form>
</Modal>
