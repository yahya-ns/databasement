<script lang="ts">
  import { Bell, Cog, RefreshCw, Save, ShieldCheck, Timer } from '@lucide/svelte';
  import PageHeader from '../components/PageHeader.svelte';
  import { api } from '../lib/api';
  import { app } from '../lib/state.svelte';
  import Notifications from './Notifications.svelte';
  import Roles from './Roles.svelte';
  import type {
    ApplicationSettings,
    ApplicationSettingsResponse,
    BackupSettings,
    BackupSettingsResponse,
    EnvironmentVariable,
  } from '../lib/types';

  let environment = $state<EnvironmentVariable[]>([]);
  let settings = $state<ApplicationSettings>({ adminer_enabled: true });
  let canManage = $state(false);
  let backupSettings = $state<BackupSettings>({
    job_tries: 3,
    job_timeout: 7200,
    job_backoff: 60,
    verify_files: true,
    verify_files_cron: '0 5 * * *',
    post_backup_script: '',
    post_restore_script: '',
  });
  let canManageBackup = $state(false);
  let canManagePostScripts = $state(false);
  let loading = $state(true);
  let error = $state('');
  let saving = $state(false);
  let savingBackup = $state(false);
  let activeTab = $state<'application' | 'backup' | 'notifications' | 'roles'>('application');

  function normalizeBackupSettings(next: BackupSettings): BackupSettings {
    return {
      ...next,
      post_backup_script: next.post_backup_script ?? '',
      post_restore_script: next.post_restore_script ?? '',
    };
  }

  async function load() {
    loading = true;
    error = '';
    try {
      const [appRes, backupRes] = await Promise.all([
        api.get<ApplicationSettingsResponse>('/api/v1/settings/application'),
        api.get<BackupSettingsResponse>('/api/v1/settings/backup'),
      ]);
      environment = appRes.environment ?? [];
      settings = appRes.settings ?? { adminer_enabled: true };
      canManage = appRes.can?.manage === true;
      backupSettings = backupRes.settings ? normalizeBackupSettings(backupRes.settings) : backupSettings;
      canManageBackup = backupRes.can?.manage === true;
      canManagePostScripts = backupRes.can?.manage_post_scripts === true;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load configuration.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  async function saveApplication(event: SubmitEvent) {
    event.preventDefault();
    if (!canManage || saving) {
      return;
    }
    saving = true;
    error = '';
    try {
      const res = await api.put<ApplicationSettingsResponse>('/api/v1/settings/application', {
        adminer_enabled: settings.adminer_enabled,
      });
      environment = res.environment ?? environment;
      settings = res.settings ?? settings;
      canManage = res.can?.manage === true;
      app.toast('Application configuration saved.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      saving = false;
    }
  }

  async function saveBackup(event: SubmitEvent) {
    event.preventDefault();
    if (!canManageBackup || savingBackup) {
      return;
    }
    savingBackup = true;
    error = '';
    try {
      const payload: Record<string, unknown> = {
        job_tries: Number(backupSettings.job_tries),
        job_timeout: Number(backupSettings.job_timeout),
        job_backoff: Number(backupSettings.job_backoff),
        verify_files: backupSettings.verify_files,
        verify_files_cron: backupSettings.verify_files_cron.trim(),
      };
      if (canManagePostScripts) {
        payload.post_backup_script = backupSettings.post_backup_script ?? '';
        payload.post_restore_script = backupSettings.post_restore_script ?? '';
      }
      const res = await api.put<BackupSettingsResponse>('/api/v1/settings/backup', payload);
      backupSettings = res.settings ? normalizeBackupSettings(res.settings) : backupSettings;
      canManageBackup = res.can?.manage === true;
      canManagePostScripts = res.can?.manage_post_scripts === true;
      app.toast('Backup configuration saved.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      savingBackup = false;
    }
  }
</script>

<div class="space-y-6">
  <PageHeader
    title="Configuration"
    description="Application-wide configuration and runtime settings."
  >
    <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
      <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
    </button>
  </PageHeader>

  <div role="tablist" class="tabs tabs-box w-full justify-start overflow-x-auto bg-base-100 p-1 shadow-sm sm:w-fit">
    <button
      type="button"
      role="tab"
      class="tab gap-2 rounded-lg px-3.5 py-2 text-sm font-medium {activeTab === 'application' ? 'tab-active' : ''}"
      aria-selected={activeTab === 'application'}
      onclick={() => (activeTab = 'application')}
    >
      <Cog size={15} /> Application
    </button>
    <button
      type="button"
      role="tab"
      class="tab gap-2 rounded-lg px-3.5 py-2 text-sm font-medium {activeTab === 'backup' ? 'tab-active' : ''}"
      aria-selected={activeTab === 'backup'}
      onclick={() => (activeTab = 'backup')}
    >
      <Timer size={15} /> Backup
    </button>
    <button
      type="button"
      role="tab"
      class="tab gap-2 rounded-lg px-3.5 py-2 text-sm font-medium {activeTab === 'notifications' ? 'tab-active' : ''}"
      aria-selected={activeTab === 'notifications'}
      onclick={() => (activeTab = 'notifications')}
    >
      <Bell size={15} /> Notifications
    </button>
    <button
      type="button"
      role="tab"
      class="tab gap-2 rounded-lg px-3.5 py-2 text-sm font-medium {activeTab === 'roles' ? 'tab-active' : ''}"
      aria-selected={activeTab === 'roles'}
      onclick={() => (activeTab = 'roles')}
    >
      <ShieldCheck size={15} /> Roles
    </button>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  {#if loading && environment.length === 0}
    <div class="flex items-center gap-3 p-10 text-base-content/60">
      <span class="loading loading-spinner loading-md"></span> Loading configuration…
    </div>
  {:else if activeTab === 'application'}
    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body gap-4">
        <div>
          <h2 class="font-semibold">Environment</h2>
          <p class="mt-1 text-xs text-base-content/60">
            Environment variables controlling application behavior. Change them in the environment and restart the
            server.
          </p>
        </div>
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Variable</th>
                <th>Current value</th>
                <th>Description</th>
              </tr>
            </thead>
            <tbody>
              {#each environment as row (row.env)}
                <tr class="hover">
                  <td><code class="font-mono text-xs font-semibold whitespace-nowrap">{row.env}</code></td>
                  <td><code class="font-mono text-xs break-all">{row.value}</code></td>
                  <td class="text-xs text-base-content/70">{row.description}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <form class="card-body gap-4" onsubmit={saveApplication}>
        <div>
          <h2 class="font-semibold">Application settings</h2>
          <p class="mt-1 text-xs text-base-content/60">
            {canManage
              ? 'Manage application settings. Changes take effect immediately.'
              : 'View application settings. Only super administrators can modify these settings.'}
          </p>
        </div>

        <div class="flex items-start justify-between gap-4 rounded-box border border-base-300 bg-base-200/40 p-4">
          <div class="min-w-0">
            <label for="adminer-enabled" class="text-sm font-medium">Database browser</label>
            <p class="mt-1 text-xs text-base-content/60">
              Enable the built-in Adminer database browser for viewing and managing database contents. Access is also
              controlled by the "Use Adminer" ability on each role.
            </p>
          </div>
          <input
            id="adminer-enabled"
            type="checkbox"
            class="toggle toggle-primary shrink-0"
            bind:checked={settings.adminer_enabled}
            disabled={!canManage || saving}
            aria-label="Enable database browser"
          />
        </div>

        {#if settings.adminer_enabled}
          <div class="alert alert-warning alert-soft text-sm">
            <span>
              Users will have the same permissions as the database connection user configured on each server. Ensure
              connection users have appropriate privilege levels.
            </span>
          </div>
        {/if}

        {#if canManage}
          <div class="card-actions justify-end border-t border-base-300 pt-4">
            <button type="submit" class="btn btn-primary btn-sm" disabled={saving}>
              {#if saving}
                <span class="loading loading-spinner loading-xs"></span>
              {:else}
                <Save size={15} />
              {/if}
              Save application settings
            </button>
          </div>
        {/if}
      </form>
    </section>
  {:else if activeTab === 'backup'}
    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <form class="card-body gap-4" onsubmit={saveBackup}>
        <div>
          <h2 class="font-semibold">Backup job settings</h2>
          <p class="mt-1 text-xs text-base-content/60">
            {canManageBackup
              ? 'Manage global backup job retries, timeouts and snapshot file verification. Changes apply to the next job attempt.'
              : 'View global backup settings. Requires the "Manage backup settings" ability to modify them.'}
          </p>
        </div>

        <div class="grid gap-4 md:grid-cols-3">
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Job tries</span>
            <input
              class="input input-bordered w-full"
              type="number"
              min="1"
              max="10"
              step="1"
              bind:value={backupSettings.job_tries}
              disabled={!canManageBackup || savingBackup}
            />
            <span class="mt-1 text-xs text-base-content/60">
              Attempts per backup or restore job before it is marked failed (1-10).
            </span>
          </label>

          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Job timeout (seconds)</span>
            <input
              class="input input-bordered w-full"
              type="number"
              min="60"
              max="86400"
              step="1"
              bind:value={backupSettings.job_timeout}
              disabled={!canManageBackup || savingBackup}
            />
            <span class="mt-1 text-xs text-base-content/60">
              Maximum duration of a single attempt before it is cancelled and retried (60-86400).
            </span>
          </label>

          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Job backoff (seconds)</span>
            <input
              class="input input-bordered w-full"
              type="number"
              min="0"
              max="3600"
              step="1"
              bind:value={backupSettings.job_backoff}
              disabled={!canManageBackup || savingBackup}
            />
            <span class="mt-1 text-xs text-base-content/60">
              Delay before a failed job is retried (0-3600).
            </span>
          </label>
        </div>

        <div class="divider my-0"></div>

        <div>
          <h2 class="font-semibold">Snapshot file verification</h2>
          <p class="mt-1 text-xs text-base-content/60">
            Periodically check that every stored snapshot copy still exists on its volume.
          </p>
        </div>

        <div class="flex items-start justify-between gap-4 rounded-box border border-base-300 bg-base-200/40 p-4">
          <div class="min-w-0">
            <label for="verify-files" class="text-sm font-medium">Verify snapshot files</label>
            <p class="mt-1 text-xs text-base-content/60">
              Run the scheduled verification and flag snapshots whose archive is missing on every volume.
            </p>
          </div>
          <input
            id="verify-files"
            type="checkbox"
            class="toggle toggle-primary shrink-0"
            bind:checked={backupSettings.verify_files}
            disabled={!canManageBackup || savingBackup}
            aria-label="Enable snapshot file verification"
          />
        </div>

        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Verification cron expression</span>
          <input
            class="input input-bordered w-full font-mono text-sm"
            type="text"
            maxlength="100"
            bind:value={backupSettings.verify_files_cron}
            disabled={!canManageBackup || savingBackup || !backupSettings.verify_files}
          />
          <span class="mt-1 text-xs text-base-content/60">
            Cron schedule for the verification run (default 0 5 * * *). Environment variables override the stored
            verification settings when set.
          </span>
        </label>

        {#if canManagePostScripts}
          <div class="divider my-0"></div>

          <div>
            <h2 class="font-semibold">Hook scripts</h2>
            <p class="mt-1 text-xs text-base-content/60">
              Run a shell script after every successful backup or restore. Each script is prefixed with
              <code class="font-mono">#!/bin/sh</code>, runs with a 60-second timeout, and streams its output into the
              job log. A non-zero exit code is logged as a warning without changing the job status. Only super
              administrators can edit these scripts.
            </p>
          </div>

          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Post-backup script</span>
            <textarea
              class="textarea textarea-bordered min-h-32 w-full font-mono text-sm"
              maxlength="10000"
              placeholder="echo $BACKUP_FILENAME"
              value={backupSettings.post_backup_script ?? ''}
              oninput={(event) => (backupSettings.post_backup_script = event.currentTarget.value)}
              disabled={savingBackup}
            ></textarea>
            <span class="mt-1 text-xs text-base-content/60">
              Runs after the backup is uploaded to every volume. Available variables:
              <code class="font-mono">$BACKUP_SERVER_ID</code>, <code class="font-mono">$BACKUP_SERVER_NAME</code>,
              <code class="font-mono">$BACKUP_DATABASE_NAME</code>, <code class="font-mono">$BACKUP_DATABASE_TYPE</code>,
              <code class="font-mono">$BACKUP_FILENAME</code>, <code class="font-mono">$BACKUP_FILE_SIZE</code>,
              <code class="font-mono">$BACKUP_CHECKSUM</code>, <code class="font-mono">$BACKUP_VOLUME_NAME</code>.
            </span>
          </label>

          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Post-restore script</span>
            <textarea
              class="textarea textarea-bordered min-h-32 w-full font-mono text-sm"
              maxlength="10000"
              placeholder="echo $RESTORE_DATABASE_NAME"
              value={backupSettings.post_restore_script ?? ''}
              oninput={(event) => (backupSettings.post_restore_script = event.currentTarget.value)}
              disabled={savingBackup}
            ></textarea>
            <span class="mt-1 text-xs text-base-content/60">
              Runs after a restore completes. Available variables:
              <code class="font-mono">$RESTORE_SERVER_ID</code>, <code class="font-mono">$RESTORE_SERVER_NAME</code>,
              <code class="font-mono">$RESTORE_DATABASE_NAME</code>, <code class="font-mono">$RESTORE_DATABASE_TYPE</code>,
              <code class="font-mono">$RESTORE_SOURCE_DATABASE</code>,
              <code class="font-mono">$RESTORE_SNAPSHOT_FILENAME</code>,
              <code class="font-mono">$RESTORE_VOLUME_NAME</code>.
            </span>
          </label>
        {/if}

        {#if canManageBackup}
          <div class="card-actions justify-end border-t border-base-300 pt-4">
            <button type="submit" class="btn btn-primary btn-sm" disabled={savingBackup}>
              {#if savingBackup}
                <span class="loading loading-spinner loading-xs"></span>
              {:else}
                <Save size={15} />
              {/if}
              Save backup settings
            </button>
          </div>
        {/if}
      </form>
    </section>
  {:else if activeTab === 'notifications'}
    <Notifications />
  {:else if activeTab === 'roles'}
    <Roles />
  {/if}
</div>
