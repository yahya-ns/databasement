<script lang="ts">
  import { api } from '../lib/api';
  import { formatDate, formatDuration, jobStatusClass } from '../lib/format';
  import type { Job } from '../lib/types';
  import Modal from './Modal.svelte';

  interface Props {
    jobId: string | null;
    onclose: () => void;
  }

  let { jobId, onclose }: Props = $props();

  let job = $state<Job | null>(null);
  let loading = $state(false);
  let error = $state('');

  $effect(() => {
    const id = jobId;
    if (!id) {
      job = null;
      error = '';
      loading = false;
      return;
    }
    let cancelled = false;
    loading = true;
    error = '';
    job = null;
    api
      .get<{ job: Job }>(`/api/v1/jobs/${encodeURIComponent(id)}`)
      .then((res) => {
        if (!cancelled) {
          job = res.job;
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          error = err instanceof Error ? err.message : 'Unable to load the job.';
        }
      })
      .finally(() => {
        if (!cancelled) {
          loading = false;
        }
      });
    return () => {
      cancelled = true;
    };
  });

  function levelClass(level: string): string {
    switch (level) {
      case 'error':
        return 'text-error';
      case 'warn':
      case 'warning':
        return 'text-warning';
      case 'debug':
        return 'text-base-content/50';
      default:
        return 'text-info';
    }
  }
</script>

<Modal open={jobId !== null} title={job ? `Job ${job.kind} · ${job.database_name || '(all)'}` : 'Job details'} size="lg" {onclose}>
  {#if loading}
    <div class="flex items-center gap-3 py-8 text-base-content/70">
      <span class="loading loading-spinner loading-md"></span>
      Loading job…
    </div>
  {:else if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {:else if job}
    <div class="space-y-4">
      <div class="grid grid-cols-2 gap-3 text-sm sm:grid-cols-3">
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Status</div>
          <span class="badge badge-sm {jobStatusClass(job.status)}">{job.status}</span>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Kind</div>
          <span class="badge badge-sm badge-outline">{job.kind}</span>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Trigger</div>
          <div>{job.trigger_source}</div>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Server</div>
          <div>{job.server_name || '—'}</div>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Database</div>
          <div class="break-all font-mono text-xs">{job.database_name || '(all)'}</div>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Duration</div>
          <div>{formatDuration(job.duration_ms)}</div>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Created</div>
          <div>{formatDate(job.created_at)}</div>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Started</div>
          <div>{job.started_at ? formatDate(job.started_at) : '—'}</div>
        </div>
        <div>
          <div class="text-xs uppercase tracking-wide text-base-content/50">Completed</div>
          <div>{job.completed_at ? formatDate(job.completed_at) : '—'}</div>
        </div>
      </div>

      {#if job.error_message}
        <div class="alert alert-error alert-soft text-sm">
          <span class="break-words">{job.error_message}</span>
        </div>
      {/if}

      <div>
        <div class="mb-2 text-sm font-semibold">Logs</div>
        {#if job.log_entries && job.log_entries.length > 0}
          <div class="job-log-scroll rounded-box bg-base-200/70 p-3 font-mono text-xs leading-relaxed">
            {#each job.log_entries as entry}
              <div class="flex gap-2 border-b border-base-content/5 py-1 last:border-b-0">
                <span class="shrink-0 text-base-content/50">{entry.ts.slice(11, 19)}</span>
                <span class="w-12 shrink-0 uppercase {levelClass(entry.level)}">{entry.level}</span>
                <span class="break-all whitespace-pre-wrap">{entry.message}{#if entry.context && Object.keys(entry.context).length > 0} {JSON.stringify(entry.context)}{/if}</span>
              </div>
            {/each}
          </div>
        {:else}
          <div class="rounded-box border border-dashed border-base-content/20 p-4 text-center text-sm text-base-content/60">
            No log output recorded for this job.
          </div>
        {/if}
      </div>
    </div>
  {/if}
</Modal>
