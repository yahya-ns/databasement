<script lang="ts">
  import { Bell, Pencil, Plus, RefreshCw, Send, Trash2 } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import { api } from '../lib/api';
  import { formatDate } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { NotificationChannel, NotificationChannelsResponse, NotificationTypeOption } from '../lib/types';

  interface ConfigField {
    field: string;
    label: string;
    secret?: boolean;
    required?: boolean;
    hint?: string;
    placeholder?: string;
  }

  function configFields(type: string): ConfigField[] {
    switch (type) {
      case 'email':
        return [{ field: 'to', label: 'Recipient emails', hint: 'Separate multiple addresses with a comma.', required: true }];
      case 'slack':
        return [{ field: 'webhook_url', label: 'Webhook URL', secret: true, required: true }];
      case 'discord':
        return [
          { field: 'token', label: 'Bot token', secret: true, required: true },
          { field: 'channel_id', label: 'Channel ID', required: true },
        ];
      case 'discord_webhook':
        return [{ field: 'url', label: 'Webhook URL', secret: true, required: true }];
      case 'telegram':
        return [
          { field: 'bot_token', label: 'Bot token', secret: true, required: true },
          { field: 'chat_id', label: 'Chat ID', required: true },
          { field: 'topic_id', label: 'Topic ID', hint: 'Optional message thread ID for a forum topic.' },
        ];
      case 'pushover':
        return [
          { field: 'token', label: 'App token', secret: true, required: true },
          { field: 'user_key', label: 'User key', secret: true, required: true },
        ];
      case 'gotify':
        return [
          { field: 'url', label: 'Server URL', placeholder: 'https://gotify.example.com', required: true },
          { field: 'token', label: 'App token', secret: true, required: true },
        ];
      case 'pushplus':
        return [
          { field: 'token', label: 'Token', secret: true, required: true },
          { field: 'channel', label: 'Channel (optional)', placeholder: 'wechat', hint: 'PushPlus delivery channel, e.g. wechat, app or mail.' },
          { field: 'topic', label: 'Topic (optional)', hint: 'Group code to push to members of a PushPlus group.' },
        ];
      case 'webhook':
        return [
          { field: 'url', label: 'Webhook URL', required: true },
          { field: 'secret', label: 'Secret (optional)', secret: true },
        ];
      default:
        return [];
    }
  }

  let channels = $state<NotificationChannel[]>([]);
  let types = $state<NotificationTypeOption[]>([]);
  let canManage = $state(false);
  let loading = $state(true);
  let error = $state('');
  let modalOpen = $state(false);
  let editing = $state<NotificationChannel | null>(null);
  let name = $state('');
  let channelType = $state('email');
  let enabled = $state(true);
  let config = $state<Record<string, string>>({});
  let formError = $state('');
  let saving = $state(false);
  let testingId = $state('');
  let deletingId = $state('');

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<NotificationChannelsResponse>('/api/v1/notification-channels');
      channels = res.channels ?? [];
      types = res.types ?? [];
      canManage = res.can?.manage === true;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load notification channels.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  function configString(channel: NotificationChannel, key: string): string {
    const value = channel.config?.[key];
    return typeof value === 'string' ? value : typeof value === 'number' ? String(value) : '';
  }

  function openCreate() {
    editing = null;
    name = '';
    channelType = types[0]?.value ?? 'email';
    enabled = true;
    config = {};
    formError = '';
    modalOpen = true;
  }

  function openEdit(channel: NotificationChannel) {
    editing = channel;
    name = channel.name;
    channelType = channel.type;
    enabled = channel.enabled;
    config = {};
    for (const f of configFields(channel.type)) {
      config[f.field] = configString(channel, f.field);
    }
    formError = '';
    modalOpen = true;
  }

  function onTypeChange(event: Event) {
    channelType = (event.currentTarget as HTMLSelectElement).value;
    config = {};
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    formError = '';
    if (!name.trim()) {
      formError = 'The name field is required.';
      return;
    }
    saving = true;
    try {
      const payload = { name: name.trim(), type: channelType, config, enabled };
      if (editing) {
        await api.put(`/api/v1/notification-channels/${encodeURIComponent(editing.id)}`, payload);
        app.toast('Notification channel saved.');
      } else {
        await api.post('/api/v1/notification-channels', payload);
        app.toast('Notification channel created.');
      }
      modalOpen = false;
      await load();
    } catch (err) {
      formError = err instanceof Error ? err.message : 'Unable to save the notification channel.';
    } finally {
      saving = false;
    }
  }

  async function test(channel: NotificationChannel) {
    testingId = channel.id;
    try {
      const res = await api.post<{ success: boolean; message: string }>(
        `/api/v1/notification-channels/${encodeURIComponent(channel.id)}/test`,
        {},
      );
      app.toast(res.message || (res.success ? 'Test notification sent.' : 'Failed to send test notification.'), res.success ? 'success' : 'error');
    } catch (err) {
      app.notifyError(err);
    } finally {
      testingId = '';
    }
  }

  async function remove(channel: NotificationChannel) {
    const ok = await app.ask({
      title: 'Delete notification channel',
      message: `Delete the notification channel "${channel.name}"? This action cannot be undone.`,
      confirmLabel: 'Delete channel',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = channel.id;
    try {
      await api.del(`/api/v1/notification-channels/${encodeURIComponent(channel.id)}`);
      app.toast('Notification channel deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = '';
    }
  }

  function summary(channel: NotificationChannel): string {
    const values = Object.entries(channel.config ?? {})
      .filter(([, value]) => typeof value === 'string' && value !== '')
      .map(([key, value]) => `${key}: ${String(value)}`);
    return values.length > 0 ? values.join(' · ') : (channel.stored_secrets?.length ? 'Secrets stored' : 'No configuration');
  }

  const fields = $derived(configFields(channelType));
</script>

<section class="card border border-base-300 bg-base-100 shadow-sm">
  <div class="card-body gap-4">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 class="flex items-center gap-2 font-semibold">
          <Bell size={17} class="text-primary" /> Notification channels
        </h2>
        <p class="mt-1 text-xs text-base-content/60">
          Assign channels per database server to receive alerts on backup and restore events.
          {canManage ? '' : 'Only users with the "Manage notifications" ability can modify channels.'}
        </p>
      </div>
      <div class="flex items-center gap-2">
        <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
          <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
        </button>
        {#if canManage}
          <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
            <Plus size={15} /> Add channel
          </button>
        {/if}
      </div>
    </div>

    {#if error}
      <div class="alert alert-error alert-soft text-sm"><span>{error}</span></div>
    {/if}

    {#if loading && channels.length === 0}
      <div class="flex items-center gap-3 p-6 text-base-content/60">
        <span class="loading loading-spinner loading-md"></span> Loading notification channels…
      </div>
    {:else if channels.length === 0}
      <div class="flex flex-col items-center gap-2 py-8 text-center">
        <div class="flex h-12 w-12 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
          <Bell size={22} />
        </div>
        <div class="font-semibold">No notification channels configured</div>
        <p class="text-sm text-base-content/60">Add a channel and attach it to a database server's notification settings.</p>
      </div>
    {:else}
      <div class="overflow-x-auto">
        <table class="table table-sm">
          <thead>
            <tr>
              <th>Name</th>
              <th>Type</th>
              <th>Configuration</th>
              <th>Status</th>
              <th>Created</th>
              <th class="text-right">Actions</th>
            </tr>
          </thead>
          <tbody>
            {#each channels as channel (channel.id)}
              <tr class="hover">
                <td class="font-semibold">{channel.name}</td>
                <td><span class="badge badge-outline badge-sm">{channel.type_label}</span></td>
                <td class="max-w-[22rem] truncate text-xs text-base-content/70" title={summary(channel)}>{summary(channel)}</td>
                <td>
                  <span class="badge badge-sm {channel.enabled ? 'badge-success' : 'badge-ghost'}">
                    {channel.enabled ? 'Enabled' : 'Disabled'}
                  </span>
                </td>
                <td class="text-xs whitespace-nowrap">{formatDate(channel.created_at)}</td>
                <td>
                  <div class="flex justify-end gap-1">
                    {#if canManage}
                      <button type="button" class="btn btn-ghost btn-xs" onclick={() => test(channel)} disabled={testingId === channel.id} title="Send test notification">
                        {#if testingId === channel.id}
                          <span class="loading loading-spinner loading-xs"></span>
                        {:else}
                          <Send size={14} />
                        {/if}
                        Test
                      </button>
                      <button type="button" class="btn btn-ghost btn-xs" onclick={() => openEdit(channel)} title="Edit channel" aria-label="Edit channel">
                        <Pencil size={14} />
                      </button>
                      <button type="button" class="btn btn-ghost btn-xs text-error" onclick={() => remove(channel)} disabled={deletingId === channel.id} title="Delete channel" aria-label="Delete channel">
                        {#if deletingId === channel.id}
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
</section>

<Modal open={modalOpen} title={editing ? 'Edit notification channel' : 'Add notification channel'} size="md" onclose={() => (modalOpen = false)}>
  <form onsubmit={save} class="space-y-4">
    {#if formError}
      <div class="alert alert-error alert-soft text-sm"><span>{formError}</span></div>
    {/if}

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Name</span>
      <input class="input input-bordered w-full" type="text" bind:value={name} placeholder="e.g. DBA Team Alerts" required maxlength="255" />
    </label>

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Type</span>
      {#if editing}
        <input class="input input-bordered w-full" type="text" value={editing.type_label} disabled />
      {:else}
        <select class="select select-bordered w-full" value={channelType} onchange={onTypeChange}>
          {#each types as t (t.value)}
            <option value={t.value}>{t.label}</option>
          {/each}
        </select>
      {/if}
    </label>

    {#each fields as f (f.field)}
      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">{f.label}</span>
        <input
          class="input input-bordered w-full font-mono text-sm"
          type={f.secret ? 'password' : 'text'}
          value={config[f.field] ?? ''}
          oninput={(event) => (config = { ...config, [f.field]: event.currentTarget.value })}
          placeholder={f.secret && editing?.stored_secrets?.includes(f.field) ? '********' : (f.placeholder ?? '')}
          autocomplete={f.secret ? 'new-password' : 'off'}
          required={f.required && !(editing?.stored_secrets?.includes(f.field) && !config[f.field])}
        />
        {#if f.hint}
          <span class="mt-1 text-xs text-base-content/60">{f.hint}</span>
        {/if}
      </label>
    {/each}

    {#if editing && editing.stored_secrets.length > 0}
      <p class="text-xs text-base-content/60">Leave secret fields blank to keep existing values.</p>
    {/if}

    <label class="flex cursor-pointer items-center justify-between gap-3 rounded-box border border-base-300 bg-base-200/40 p-3">
      <span class="text-sm font-medium">Enabled</span>
      <input type="checkbox" class="toggle toggle-primary toggle-sm" bind:checked={enabled} />
    </label>

    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (modalOpen = false)} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={saving}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Create channel'}
      </button>
    </div>
  </form>
</Modal>
