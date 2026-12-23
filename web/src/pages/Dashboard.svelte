<script lang="ts">
  import {
    Activity,
    AlertTriangle,
    ArrowRight,
    CalendarClock,
    Camera,
    Database,
    HardDrive,
    Plus,
    RefreshCw,
    ShieldCheck,
  } from '@lucide/svelte';
  import PageHeader from '../components/PageHeader.svelte';
  import { api } from '../lib/api';
  import {
    databaseTypeLabel,
    formatBytes,
    formatDate,
    formatDuration,
    jobStatusClass,
  } from '../lib/format';
  import { navigate } from '../lib/router.svelte';
  import { app } from '../lib/state.svelte';
  import type { DashboardData, DailyPoint, VerifySnapshotFilesResult } from '../lib/types';

  let data = $state<DashboardData | null>(null);
  let loading = $state(true);
  let error = $state('');
  let verifying = $state(false);

  async function load() {
    loading = true;
    error = '';
    try {
      data = await api.get<DashboardData>('/api/v1/dashboard');
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load the dashboard.';
    } finally {
      loading = false;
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

  $effect(() => {
    void load();
  });

  const chart = $derived<DailyPoint[]>(data?.chart ?? []);
  const maxCount = $derived(Math.max(1, ...chart.map((p) => p.count)));
  const totalJobs = $derived(chart.reduce((sum, p) => sum + p.count, 0));

  function barHeight(point: DailyPoint): string {
    if (point.count <= 0) {
      return '4px';
    }
    const percent = Math.max(6, Math.round((point.count / maxCount) * 100));
    return `${percent}%`;
  }
</script>

<div class="space-y-6">
  <PageHeader
    title="Dashboard"
    description="Overview of backups, storage and recent activity in this organization."
  >
    {#if app.can('manage-backup-settings')}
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
      <RefreshCw size={15} class={loading ? 'animate-spin' : ''} />
      Refresh
    </button>
    {#if app.can('manage-database-servers')}
      <a class="btn btn-primary btn-sm" href="/servers/new" onclick={(e) => { e.preventDefault(); navigate('/servers/new'); }}>
        <Plus size={15} /> Add database server
      </a>
    {/if}
  </PageHeader>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  {#if loading && !data}
    <div class="flex items-center gap-3 py-16 text-base-content/60">
      <span class="loading loading-spinner loading-md"></span> Loading dashboard…
    </div>
  {:else if data}
    <div class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-6">
      <div class="stat rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="stat-figure text-primary"><Database size={22} /></div>
        <div class="stat-title">Database servers</div>
        <div class="stat-value text-2xl">{data.stats.servers}</div>
        <div class="stat-desc">Registered connections</div>
      </div>
      <div class="stat rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="stat-figure text-secondary"><Camera size={22} /></div>
        <div class="stat-title">Snapshots</div>
        <div class="stat-value text-2xl">{data.stats.snapshots}</div>
        <div class="stat-desc">Stored backups</div>
      </div>
      <div class="stat rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="stat-figure text-accent"><HardDrive size={22} /></div>
        <div class="stat-title">Storage used</div>
        <div class="stat-value text-2xl">{formatBytes(data.stats.storage_bytes)}</div>
        <div class="stat-desc">Across all volumes</div>
      </div>
      <div class="stat rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="stat-figure text-info"><Activity size={22} /></div>
        <div class="stat-title">Jobs (24h)</div>
        <div class="stat-value text-2xl">{data.stats.jobs_last_24h}</div>
        <div class="stat-desc">Backups, restores, discovery</div>
      </div>
      <div class="stat rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="stat-figure {data.stats.failed_jobs_last_7d > 0 ? 'text-error' : 'text-base-content/40'}">
          <AlertTriangle size={22} />
        </div>
        <div class="stat-title">Failed jobs (7d)</div>
        <div class="stat-value text-2xl {data.stats.failed_jobs_last_7d > 0 ? 'text-error' : ''}">{data.stats.failed_jobs_last_7d}</div>
        <div class="stat-desc">Needs attention</div>
      </div>
      <div class="stat rounded-box border border-base-300 bg-base-100 shadow-sm">
        <div class="stat-figure text-warning"><CalendarClock size={22} /></div>
        <div class="stat-title">Schedules</div>
        <div class="stat-value text-2xl">{data.stats.schedules}</div>
        <div class="stat-desc">Cron backup schedules</div>
      </div>
    </div>

    <div class="card border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 class="card-title text-base">Backup activity</h2>
            <p class="text-xs text-base-content/60">Jobs per day over the last {chart.length || 14} days ({totalJobs} total)</p>
          </div>
        </div>
        {#if totalJobs === 0}
          <div class="mt-3 flex h-44 flex-col items-center justify-center gap-1.5 rounded-xl border border-dashed border-base-300 bg-base-200/40 text-center">
            <Activity size={22} class="text-base-content/35" />
            <p class="text-sm font-medium text-base-content/70">No backup activity yet</p>
            <p class="text-xs text-base-content/50">Run a backup or schedule one and job volume will show up here.</p>
          </div>
        {:else}
          <div class="mt-2 flex h-44 items-end gap-1.5 border-b border-base-300 sm:gap-2">
            {#each chart as point (point.date)}
              <div class="group flex h-full min-w-0 flex-1 flex-col items-center justify-end gap-1">
                <div class="text-xs font-medium text-base-content/60 opacity-0 transition-opacity duration-150 group-hover:opacity-100">
                  {point.count}
                </div>
                <div
                  class="w-full rounded-t-md bg-primary/75 transition-colors duration-150 group-hover:bg-primary"
                  style="height: {barHeight(point)}"
                  title="{point.date}: {point.count} job(s), {formatBytes(point.bytes)}"
                ></div>
                <div class="w-full truncate pb-1 text-center text-xs text-base-content/45 tabular-nums">{point.date.slice(5)}</div>
              </div>
            {/each}
          </div>
        {/if}
      </div>
    </div>

    <div class="grid grid-cols-1 gap-4 xl:grid-cols-2">
      <div class="card border border-base-300 bg-base-100 shadow-sm">
        <div class="card-body p-0">
          <div class="flex items-center justify-between p-5 pb-3">
            <h2 class="card-title text-base">Recent snapshots</h2>
            <a class="btn btn-ghost btn-xs" href="/snapshots" onclick={(e) => { e.preventDefault(); navigate('/snapshots'); }}>
              View all <ArrowRight size={13} />
            </a>
          </div>
          {#if data.recent_snapshots.length === 0}
            <div class="px-5 pb-6 text-sm text-base-content/60">No snapshots have been created yet.</div>
          {:else}
            <div class="overflow-x-auto">
              <table class="table table-sm">
                <thead>
                  <tr>
                    <th>Database</th>
                    <th>Server</th>
                    <th>Size</th>
                    <th>Created</th>
                  </tr>
                </thead>
                <tbody>
                  {#each data.recent_snapshots.slice(0, 6) as snap (snap.id)}
                    <tr>
                      <td>
                        <div class="font-mono text-xs">{snap.database_name}</div>
                        <div class="text-xs text-base-content/50">{databaseTypeLabel(snap.database_type)}</div>
                      </td>
                      <td class="text-xs">{snap.server_name || '—'}</td>
                      <td class="text-xs">
                        {formatBytes(snap.file_size)}
                        {#if snap.file_missing}
                          <span
                            class="badge badge-error badge-xs ml-1 gap-1"
                            title="The snapshot archive could not be found on its storage volume. Run 'Verify files' to refresh this status."
                          >
                            <AlertTriangle size={10} /> File missing
                          </span>
                        {/if}
                      </td>
                      <td class="text-xs whitespace-nowrap">{formatDate(snap.created_at)}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {/if}
        </div>
      </div>

      <div class="card border border-base-300 bg-base-100 shadow-sm">
        <div class="card-body p-0">
          <div class="flex items-center justify-between p-5 pb-3">
            <h2 class="card-title text-base">Recent jobs</h2>
            <a class="btn btn-ghost btn-xs" href="/jobs" onclick={(e) => { e.preventDefault(); navigate('/jobs'); }}>
              View all <ArrowRight size={13} />
            </a>
          </div>
          {#if data.recent_jobs.length === 0}
            <div class="px-5 pb-6 text-sm text-base-content/60">No jobs have run yet.</div>
          {:else}
            <div class="overflow-x-auto">
              <table class="table table-sm">
                <thead>
                  <tr>
                    <th>Kind</th>
                    <th>Database</th>
                    <th>Status</th>
                    <th>Duration</th>
                    <th>Created</th>
                  </tr>
                </thead>
                <tbody>
                  {#each data.recent_jobs.slice(0, 6) as job (job.id)}
                    <tr>
                      <td><span class="badge badge-outline badge-xs">{job.kind}</span></td>
                      <td class="max-w-[10rem] truncate font-mono text-xs" title={job.database_name}>{job.database_name || '(all)'}</td>
                      <td><span class="badge badge-xs {jobStatusClass(job.status)}">{job.status}</span></td>
                      <td class="text-xs">{formatDuration(job.duration_ms)}</td>
                      <td class="text-xs whitespace-nowrap">{formatDate(job.created_at)}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {/if}
        </div>
      </div>
    </div>
  {/if}
</div>
