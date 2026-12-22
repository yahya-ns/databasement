<script lang="ts">
  import {
    Check,
    Copy,
    Cpu,
    KeyRound,
    Pencil,
    Plus,
    RefreshCw,
    Terminal,
    Trash2,
  } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import { api } from '../lib/api';
  import { agentStatusClass, copyText, formatDate, timeAgo } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { Agent } from '../lib/types';

  let agents = $state<Agent[]>([]);
  let loading = $state(true);
  let error = $state('');

  let nameModalOpen = $state(false);
  let editing = $state<Agent | null>(null);
  let name = $state('');
  let formError = $state('');
  let saving = $state(false);

  let tokenModalOpen = $state(false);
  let tokenAgentName = $state('');
  let plainToken = $state('');
  let copied = $state(false);

  let busyId = $state('');
  let deletingId = $state('');

  const canManage = $derived(app.can('manage-agents'));

  const tokenCommand = $derived(
    `DATABASEMENT_URL=${window.location.origin}\nDATABASEMENT_AGENT_TOKEN=${plainToken}\ndatabasement agent`
  );

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<{ agents: Agent[] }>('/api/v1/agents');
      agents = res.agents ?? [];
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load agents.';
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
    formError = '';
    nameModalOpen = true;
  }

  function openRename(agent: Agent) {
    editing = agent;
    name = agent.name;
    formError = '';
    nameModalOpen = true;
  }

  async function saveName(event: SubmitEvent) {
    event.preventDefault();
    formError = '';
    saving = true;
    try {
      if (editing) {
        await api.put<{ agent: Agent }>(`/api/v1/agents/${encodeURIComponent(editing.id)}`, { name: name.trim() });
        nameModalOpen = false;
        app.toast('Agent renamed.');
        await load();
      } else {
        const res = await api.post<{ agent: Agent; token: string }>('/api/v1/agents', { name: name.trim() });
        nameModalOpen = false;
        await load();
        showToken(res.agent.name, res.token);
        app.toast('Agent created.');
      }
    } catch (err) {
      formError = err instanceof Error ? err.message : 'Unable to save the agent.';
    } finally {
      saving = false;
    }
  }

  function showToken(agentName: string, token: string) {
    tokenAgentName = agentName;
    plainToken = token;
    copied = false;
    tokenModalOpen = true;
  }

  async function regenerate(agent: Agent) {
    const ok = await app.ask({
      title: 'Regenerate agent token',
      message: `Regenerate the token for "${agent.name}"? The current token stops working immediately and the agent must be reconfigured.`,
      confirmLabel: 'Regenerate token',
      danger: true,
    });
    if (!ok) {
      return;
    }
    busyId = agent.id;
    try {
      const res = await api.post<{ token: string }>(`/api/v1/agents/${encodeURIComponent(agent.id)}/regenerate-token`);
      showToken(agent.name, res.token);
      app.toast('Agent token regenerated.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      busyId = '';
    }
  }

  async function remove(agent: Agent) {
    const ok = await app.ask({
      title: 'Delete agent',
      message: `Delete the agent "${agent.name}"? Servers assigned to it must be reassigned before they can run backups on this server.`,
      confirmLabel: 'Delete agent',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = agent.id;
    try {
      await api.del(`/api/v1/agents/${encodeURIComponent(agent.id)}`);
      app.toast('Agent deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = '';
    }
  }

  async function copyValue(value: string) {
    const ok = await copyText(value);
    if (ok) {
      app.toast('Copied to clipboard.');
    } else {
      app.toast('Unable to copy. Select the text and copy it manually.', 'error');
    }
  }

  async function copyToken() {
    await copyValue(plainToken);
    copied = true;
    setTimeout(() => (copied = false), 2000);
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Agents</h1>
      <p class="mt-1 text-sm text-base-content/60">Remote runners that execute backups and restores close to your databases.</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
      {#if canManage}
        <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
          <Plus size={15} /> Add agent
        </button>
      {/if}
    </div>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      {#if loading && agents.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading agents…
        </div>
      {:else if agents.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <Cpu size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No agents registered</h2>
            <p class="mt-1 text-sm text-base-content/60">
              Register an agent, then run the same Databasement binary with the agent token to execute jobs on another host.
            </p>
          </div>
          {#if canManage}
            <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}><Plus size={15} /> Add agent</button>
          {/if}
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Agent</th>
                <th>Status</th>
                <th>Version</th>
                <th>Servers</th>
                <th>Last heartbeat</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each agents as agent (agent.id)}
                <tr class="hover">
                  <td>
                    <div class="font-semibold">{agent.name}</div>
                    <div class="text-[11px] text-base-content/50">Registered {formatDate(agent.created_at)}</div>
                  </td>
                  <td>
                    <span class="badge badge-sm {agentStatusClass(agent.status)} gap-1.5">
                      <span class="inline-block h-1.5 w-1.5 rounded-full {agent.online ? 'bg-success-content' : 'bg-current opacity-60'}"></span>
                      {agent.status}
                    </span>
                  </td>
                  <td>
                    {#if agent.version_label}
                      <div class="flex items-center gap-1.5">
                        <span class="text-xs">{agent.version_label}</span>
                        {#if agent.needs_update && agent.version_status !== 'legacy'}
                          <span class="badge badge-warning badge-xs">Outdated</span>
                        {/if}
                      </div>
                      {#if agent.commit_hash}
                        <div class="font-mono text-[10px] text-base-content/50">{agent.commit_hash.slice(0, 8)}</div>
                      {/if}
                    {:else if agent.last_heartbeat_at}
                      <span class="badge badge-warning badge-xs">Outdated</span>
                    {:else}
                      <span class="text-xs text-base-content/40">—</span>
                    {/if}
                  </td>
                  <td class="text-xs">{agent.server_count}</td>
                  <td class="text-xs whitespace-nowrap">
                    {#if agent.last_heartbeat_at}
                      <div>{timeAgo(agent.last_heartbeat_at)}</div>
                      <div class="text-[11px] text-base-content/50">{formatDate(agent.last_heartbeat_at)}</div>
                    {:else}
                      <span class="text-base-content/40">Never connected</span>
                    {/if}
                  </td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canManage}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => openRename(agent)}
                          title="Rename agent"
                          aria-label="Rename agent"
                        >
                          <Pencil size={14} />
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => regenerate(agent)}
                          disabled={busyId === agent.id}
                          title="Regenerate token"
                        >
                          {#if busyId === agent.id}
                            <span class="loading loading-spinner loading-xs"></span>
                          {:else}
                            <KeyRound size={14} />
                          {/if}
                          Token
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs text-error"
                          onclick={() => remove(agent)}
                          disabled={deletingId === agent.id}
                          title="Delete agent"
                          aria-label="Delete agent"
                        >
                          {#if deletingId === agent.id}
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

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body gap-3">
      <div class="flex items-center gap-2">
        <Terminal size={18} class="text-primary" />
        <h2 class="font-semibold">Running an agent</h2>
      </div>
      <p class="text-sm text-base-content/60">
        Use the same Databasement binary on the remote host. The agent connects out to this server over HTTPS, claims queued jobs and runs the shared backup engine with no local database required.
      </p>
      <pre class="overflow-x-auto rounded-box bg-base-200 p-3 font-mono text-xs leading-relaxed">DATABASEMENT_URL={window.location.origin}
DATABASEMENT_AGENT_TOKEN=&lt;agent token&gt;
databasement agent</pre>
      <p class="text-xs text-base-content/60">
        Running <code class="font-mono">databasement</code> with <code class="font-mono">DATABASEMENT_URL</code> set starts agent mode automatically. The agent sends a heartbeat every 30 seconds, so its status turns online within a minute of starting.
      </p>
    </div>
  </div>
</div>

<Modal open={nameModalOpen} title={editing ? 'Rename agent' : 'Add agent'} size="sm" onclose={() => (nameModalOpen = false)}>
  <form onsubmit={saveName} class="space-y-4">
    {#if formError}
      <div class="alert alert-error alert-soft text-sm"><span>{formError}</span></div>
    {/if}
    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Agent name</span>
      <input class="input input-bordered w-full" type="text" bind:value={name} placeholder="Backup runner EU" required maxlength="255" />
      {#if !editing}
        <span class="mt-1 block text-xs text-base-content/60">A bearer token is generated when the agent is created and shown once.</span>
      {/if}
    </label>
    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (nameModalOpen = false)} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={saving || name.trim() === ''}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Create agent'}
      </button>
    </div>
  </form>
</Modal>

<Modal open={tokenModalOpen} title={`Token for ${tokenAgentName}`} size="md" onclose={() => (tokenModalOpen = false)}>
  <div class="space-y-4">
    <div class="alert alert-warning alert-soft text-sm">
      <KeyRound size={18} />
      <span>Copy this token now. It is shown only once and cannot be recovered later.</span>
    </div>

    <div>
      <span class="mb-1 block text-sm font-medium">Agent token</span>
      <div class="flex gap-2">
        <input class="input input-bordered w-full font-mono text-xs" type="text" readonly value={plainToken} />
        <button type="button" class="btn btn-outline btn-sm shrink-0 gap-1" onclick={copyToken}>
          {#if copied}<Check size={14} />{:else}<Copy size={14} />{/if}
          Copy
        </button>
      </div>
    </div>

    <div>
      <div class="mb-1 flex items-center justify-between gap-2">
        <span class="text-sm font-medium">Agent configuration</span>
        <button type="button" class="btn btn-ghost btn-xs gap-1" onclick={() => copyValue(tokenCommand)}>
          <Copy size={13} /> Copy
        </button>
      </div>
      <pre class="overflow-x-auto rounded-box bg-base-200 p-3 font-mono text-xs leading-relaxed">{tokenCommand}</pre>
    </div>

    <div class="modal-action">
      <button type="button" class="btn btn-primary btn-sm" onclick={() => (tokenModalOpen = false)}>Done</button>
    </div>
  </div>
</Modal>
