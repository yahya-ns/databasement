<script lang="ts">
  import { onMount } from 'svelte';
  import { Ban, ListChecks, RefreshCw, ScrollText } from '@lucide/svelte';
  import JobLogsModal from '../components/JobLogsModal.svelte';
  import { api } from '../lib/api';
  import { formatDate, formatDuration, jobStatusClass, timeAgo } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { Job } from '../lib/types';

  let jobs = $state<Job[]>([]);
  let loading = $state(true);
  let refreshing = $state(false);
  let error = $state('');
  let statusFilter = $state('');
  let kindFilter = $state('');
  let logJobId = $state<string | null>(null);
  let cancellingId = $state('');

  const activeCount = $derived(jobs.filter((j) => j.status === 'pending' || j.status === 'running').length);

  async function load(showSpinner = false) {
    if (showSpinner) {
      refreshing = true;
    } else if (jobs.length === 0) {
      loading = true;
    }
    try {
      const params = new URLSearchParams({ limit: '100' });
      if (statusFilter) {
        params.set('status', statusFilter);
      }
      if (kindFilter) {
        params.set('kind', kindFilter);
      }
      const res = await api.get<{ jobs: Job[] }>(`/api/v1/jobs?${params.toString()}`);
      jobs = res.jobs ?? [];
      error = '';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load jobs.';
    } finally {
      loading = false;
      refreshing = false;
    }
  }

  $effect(() => {
    statusFilter;
    kindFilter;
    void load();
  });

  onMount(() => {
    const timer = setInterval(() => {
      if (!document.hidden && !logJobId) {
        void load();
      }
    }, 4000);
    return () => clearInterval(timer);
  });

  function canCancel(job: Job): boolean {
    if (job.status !== 'pending' && job.status !== 'running') {
      return false;
    }
    return app.can(job.kind === 'restore' ? 'operate-restores' : 'run-backups');
  }

  async function cancel(job: Job) {
    const ok = await app.ask({
      title: 'Cancel job',
      message: `Cancel this ${job.kind} job for "${job.database_name || '(all)'}"?`,
      confirmLabel: 'Cancel job',
      danger: true,
    });
    if (!ok) {
      return;
    }
    cancellingId = job.id;
    try {
      const res = await api.post<{ job: Job }>(`/api/v1/jobs/${encodeURIComponent(job.id)}/cancel`);
      jobs = jobs.map((item) => (item.id === res.job.id ? res.job : item));
      app.toast('Job cancelled.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      cancellingId = '';
    }
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Jobs</h1>
      <p class="mt-1 text-sm text-base-content/60">
        Backup, restore and discovery jobs for this organization.
        {#if activeCount > 0}
          <span class="ml-1 inline-flex items-center gap-1 text-info"><span class="loading loading-spinner loading-xs"></span> {activeCount} active</span>
        {/if}
      </p>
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
        <select class="select select-bordered select-sm w-full sm:w-44" bind:value={statusFilter} aria-label="Filter by status">
          <option value="">All statuses</option>
          <option value="pending">Pending</option>
          <option value="running">Running</option>
          <option value="completed">Completed</option>
          <option value="failed">Failed</option>
          <option value="cancelled">Cancelled</option>
        </select>
        <select class="select select-bordered select-sm w-full sm:w-40" bind:value={kindFilter} aria-label="Filter by kind">
          <option value="">All kinds</option>
          <option value="backup">Backup</option>
          <option value="restore">Restore</option>
          <option value="discover">Discover</option>
        </select>
        <span class="ml-auto text-xs text-base-content/50">{jobs.length} job{jobs.length === 1 ? '' : 's'}</span>
      </div>

      {#if loading}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading jobs…
        </div>
      {:else if jobs.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <ListChecks size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No jobs found</h2>
            <p class="mt-1 text-sm text-base-content/60">
              {statusFilter || kindFilter ? 'Try clearing the filters.' : 'Trigger a backup or restore and its progress will show up here.'}
            </p>
          </div>
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Kind</th>
                <th>Database</th>
                <th>Server</th>
                <th>Status</th>
                <th>Trigger</th>
                <th>Duration</th>
                <th>Created</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each jobs as job (job.id)}
                <tr class="hover">
                  <td><span class="badge badge-outline badge-sm">{job.kind}</span></td>
                  <td>
                    <div class="max-w-[14rem] truncate font-mono text-xs" title={job.database_name}>{job.database_name || '(all)'}</div>
                    {#if job.error_message}
                      <div class="max-w-[16rem] truncate text-[11px] text-error" title={job.error_message}>{job.error_message}</div>
                    {/if}
                  </td>
                  <td class="text-xs">{job.server_name || '—'}</td>
                  <td>
                    <span class="badge badge-sm {jobStatusClass(job.status)}">
                      {#if job.status === 'running' || job.status === 'pending'}
                        <span class="loading loading-spinner loading-xs"></span>
                      {/if}
                      {job.status}
                    </span>
                    {#if job.attempts > 1}<div class="mt-0.5 text-[10px] text-base-content/50">attempt {job.attempts}</div>{/if}
                  </td>
                  <td class="text-xs">{job.trigger_source || 'manual'}</td>
                  <td class="text-xs">{formatDuration(job.duration_ms)}</td>
                  <td class="text-xs whitespace-nowrap">
                    <div>{timeAgo(job.created_at)}</div>
                    <div class="text-[11px] text-base-content/50">{formatDate(job.created_at)}</div>
                  </td>
                  <td>
                    <div class="flex justify-end gap-1">
                      <button
                        type="button"
                        class="btn btn-ghost btn-xs"
                        onclick={() => (logJobId = job.id)}
                        title="View logs"
                        aria-label="View logs"
                      >
                        <ScrollText size={14} /> Logs
                      </button>
                      {#if canCancel(job)}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-error"
                          onclick={() => cancel(job)}
                          disabled={cancellingId === job.id}
                          title="Cancel job"
                        >
                          {#if cancellingId === job.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <Ban size={14} />
                          {/if}
                          Cancel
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

<JobLogsModal jobId={logJobId} onclose={() => (logJobId = null)} />
