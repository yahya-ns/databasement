<script lang="ts">
  import { Cog, RefreshCw, Save } from '@lucide/svelte';
  import { api } from '../lib/api';
  import { app } from '../lib/state.svelte';
  import type { ApplicationSettings, ApplicationSettingsResponse, EnvironmentVariable } from '../lib/types';

  let environment = $state<EnvironmentVariable[]>([]);
  let settings = $state<ApplicationSettings>({ adminer_enabled: true });
  let canManage = $state(false);
  let loading = $state(true);
  let error = $state('');
  let saving = $state(false);
  let activeTab = $state<'application'>('application');

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<ApplicationSettingsResponse>('/api/v1/settings/application');
      environment = res.environment ?? [];
      settings = res.settings ?? { adminer_enabled: true };
      canManage = res.can?.manage === true;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load application settings.';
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
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Configuration</h1>
      <p class="mt-1 text-sm text-base-content/60">Application-wide configuration and runtime settings.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
    </div>
  </div>

  <div role="tablist" class="tabs tabs-border">
    <button
      type="button"
      role="tab"
      class="tab gap-2 {activeTab === 'application' ? 'tab-active' : ''}"
      aria-selected={activeTab === 'application'}
      onclick={() => (activeTab = 'application')}
    >
      <Cog size={15} /> Application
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
            <label for="adminer-enabled" class="text-sm font-medium">Database Browser</label>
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
  {/if}
</div>
