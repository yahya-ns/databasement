<script lang="ts">
  import { Check, Minus, Pencil, Plus, RefreshCw, ShieldCheck, Trash2 } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import { api } from '../lib/api';
  import { app } from '../lib/state.svelte';
  import type { AbilityInfo, RoleInfo, RolesResponse } from '../lib/types';

  let roles = $state<RoleInfo[]>([]);
  let abilities = $state<AbilityInfo[]>([]);
  let canManage = $state(false);
  let loading = $state(true);
  let error = $state('');

  let modalOpen = $state(false);
  let editing = $state<RoleInfo | null>(null);
  let label = $state('');
  let selectedAbilities = $state<string[]>([]);
  let formError = $state('');
  let saving = $state(false);
  let deletingId = $state<number | null>(null);

  const abilityGroups = $derived(groupAbilities(abilities));
  const canSave = $derived(label.trim() !== '' && !saving);

  function groupAbilities(list: AbilityInfo[]): { label: string; abilities: AbilityInfo[] }[] {
    const groups = new Map<string, AbilityInfo[]>();
    for (const ability of list) {
      const group = ability.group || 'Other';
      if (!groups.has(group)) {
        groups.set(group, []);
      }
      groups.get(group)!.push(ability);
    }
    return [...groups.entries()].map(([groupLabel, groupAbilities]) => ({ label: groupLabel, abilities: groupAbilities }));
  }

  async function load() {
    loading = true;
    error = '';
    try {
      const res = await api.get<RolesResponse>('/api/v1/roles');
      roles = res.roles ?? [];
      abilities = res.abilities ?? [];
      canManage = res.can?.manage === true || app.user?.is_super_admin === true;
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load roles.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  function hasAbility(role: RoleInfo, ability: string): boolean {
    return role.abilities.includes(ability);
  }

  function toggleAbility(name: string) {
    selectedAbilities = selectedAbilities.includes(name)
      ? selectedAbilities.filter((item) => item !== name)
      : [...selectedAbilities, name];
  }

  function openCreate() {
    editing = null;
    label = '';
    selectedAbilities = [];
    formError = '';
    modalOpen = true;
  }

  function openEdit(role: RoleInfo) {
    editing = role;
    label = role.label;
    selectedAbilities = [...role.abilities];
    formError = '';
    modalOpen = true;
  }

  function closeModal() {
    if (saving) {
      return;
    }
    modalOpen = false;
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    formError = '';
    saving = true;
    try {
      const payload = { label: label.trim(), abilities: selectedAbilities };
      if (editing) {
        await api.put<{ role: RoleInfo }>(`/api/v1/roles/${editing.id}`, payload);
        app.toast('Role updated.');
      } else {
        await api.post<{ role: RoleInfo }>('/api/v1/roles', payload);
        app.toast('Role created.');
      }
      modalOpen = false;
      await load();
      if (editing && editing.name === app.role) {
        await app.refresh();
      }
    } catch (err) {
      formError = err instanceof Error ? err.message : 'Unable to save the role.';
    } finally {
      saving = false;
    }
  }

  async function remove(role: RoleInfo) {
    const ok = await app.ask({
      title: 'Delete role',
      message: `Delete the role "${role.label}"? This cannot be undone.`,
      confirmLabel: 'Delete role',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = role.id;
    try {
      await api.del(`/api/v1/roles/${role.id}`);
      app.toast('Role deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = null;
    }
  }
</script>

<div class="space-y-4">
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div>
      <h2 class="font-semibold">Roles &amp; abilities</h2>
      <p class="mt-1 text-xs text-base-content/60">
        Roles are global definitions shared across organizations; changes apply immediately everywhere. Only super
        administrators can edit roles.
      </p>
    </div>
    <div class="flex items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
      {#if canManage}
        <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
          <Plus size={15} /> Add role
        </button>
      {/if}
    </div>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      {#if loading && roles.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading roles…
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th class="min-w-64">Ability</th>
                {#each roles as role (role.id)}
                  <th class="min-w-44 align-top">
                    <div class="flex items-start justify-between gap-2">
                      <div>
                        <div class="flex items-center gap-1.5 font-semibold">
                          <span>{role.label}</span>
                          {#if role.built_in}
                            <span class="badge badge-ghost badge-xs gap-1" title="Built-in role">
                              <ShieldCheck size={10} /> Built-in
                            </span>
                          {/if}
                        </div>
                        <div class="font-mono text-[11px] font-normal text-base-content/50">{role.name}</div>
                        <div class="text-[11px] font-normal text-base-content/50">
                          {role.member_count} {role.member_count === 1 ? 'member' : 'members'}
                        </div>
                      </div>
                      {#if canManage}
                        <div class="flex gap-0.5">
                          <button
                            type="button"
                            class="btn btn-ghost btn-xs"
                            onclick={() => openEdit(role)}
                            title="Edit role"
                            aria-label="Edit role"
                          >
                            <Pencil size={13} />
                          </button>
                          {#if !role.built_in}
                            <button
                              type="button"
                              class="btn btn-ghost btn-xs text-error"
                              onclick={() => remove(role)}
                              disabled={deletingId === role.id}
                              title="Delete role"
                              aria-label="Delete role"
                            >
                              {#if deletingId === role.id}
                                <span class="loading loading-spinner loading-xs"></span>
                              {:else}
                                <Trash2 size={13} />
                              {/if}
                            </button>
                          {/if}
                        </div>
                      {/if}
                    </div>
                  </th>
                {/each}
              </tr>
            </thead>
            <tbody>
              {#each abilityGroups as group (group.label)}
                <tr class="bg-base-200/60">
                  <th colspan={roles.length + 1} class="text-xs font-semibold tracking-wide text-base-content/60 uppercase">
                    {group.label}
                  </th>
                </tr>
                {#each group.abilities as ability (ability.name)}
                  <tr class="hover">
                    <td>
                      <div class="text-sm font-medium">{ability.label}</div>
                      <div class="text-xs text-base-content/60">{ability.description}</div>
                    </td>
                    {#each roles as role (role.id)}
                      <td class="text-center">
                        {#if hasAbility(role, ability.name)}
                          <span class="inline-flex h-6 w-6 items-center justify-center rounded-full bg-success/15 text-success" title="Granted">
                            <Check size={14} />
                          </span>
                        {:else}
                          <span class="inline-flex h-6 w-6 items-center justify-center text-base-content/25" title="Not granted">
                            <Minus size={13} />
                          </span>
                        {/if}
                      </td>
                    {/each}
                  </tr>
                {/each}
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>
  </div>
</div>

<Modal open={modalOpen} title={editing ? 'Edit role' : 'Add role'} size="lg" onclose={closeModal}>
  <form onsubmit={save} class="space-y-4">
    {#if formError}
      <div class="alert alert-error alert-soft text-sm"><span>{formError}</span></div>
    {/if}

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Role name</span>
      <input
        class="input input-bordered w-full"
        type="text"
        bind:value={label}
        placeholder="Backup Auditor"
        required
        maxlength="100"
        autocomplete="off"
      />
      {#if editing}
        <span class="mt-1 text-xs text-base-content/60">
          Internal name: <code class="font-mono">{editing.name}</code> (cannot be changed)
        </span>
      {/if}
    </label>

    <div class="space-y-3">
      <div class="text-sm font-medium">Abilities</div>
      {#each abilityGroups as group (group.label)}
        <div class="rounded-box border border-base-300 bg-base-200/40 p-3">
          <div class="mb-2 text-xs font-semibold tracking-wide text-base-content/60 uppercase">{group.label}</div>
          <div class="grid gap-2 sm:grid-cols-2">
            {#each group.abilities as ability (ability.name)}
              <label class="flex cursor-pointer items-start gap-2 rounded-box p-1 hover:bg-base-200">
                <input
                  type="checkbox"
                  class="checkbox checkbox-primary checkbox-sm mt-0.5"
                  checked={selectedAbilities.includes(ability.name)}
                  onchange={() => toggleAbility(ability.name)}
                />
                <span>
                  <span class="block text-sm font-medium">{ability.label}</span>
                  <span class="block text-xs text-base-content/60">{ability.description}</span>
                </span>
              </label>
            {/each}
          </div>
        </div>
      {/each}
    </div>

    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={closeModal} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={!canSave}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Create role'}
      </button>
    </div>
  </form>
</Modal>
