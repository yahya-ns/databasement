<script lang="ts">
  import { Copy, Mail, Pencil, Plus, RefreshCw, ShieldCheck, Trash2, UserPlus, Users } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import { api } from '../lib/api';
  import { initials } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { AbilityInfo, InvitationView, RoleInfo, UserView } from '../lib/types';

  let users = $state<UserView[]>([]);
  let invitations = $state<InvitationView[]>([]);
  let roles = $state<RoleInfo[]>([]);
  let abilities = $state<AbilityInfo[]>([]);
  let loading = $state(true);
  let error = $state('');

  let modalOpen = $state(false);
  let editing = $state<UserView | null>(null);
  let name = $state('');
  let email = $state('');
  let role = $state('viewer');
  let directAbilities = $state<string[]>([]);
  let password = $state('');
  let passwordConfirmation = $state('');
  let formSuperAdmin = $state(false);
  let formError = $state('');
  let saving = $state(false);
  let deletingId = $state<number | null>(null);
  let invitationUrl = $state('');
  let resendingId = $state<string | null>(null);
  let cancellingId = $state<string | null>(null);

  const canManage = $derived(app.can('manage-users'));
  const callerIsSuper = $derived(app.user?.is_super_admin === true);
  const abilityLabels = $derived(new Map(abilities.map((a) => [a.name, a.label])));
  const selectedRole = $derived(roles.find((r) => r.name === role) ?? null);
  const abilityGroups = $derived(groupAbilities(abilities));
  const visibleInvitations = $derived(invitations.filter((inv) => inv.status !== 'accepted'));
  const canSave = $derived(
    name.trim() !== '' &&
      email.trim() !== '' &&
      !saving &&
      (editing !== null ? password === '' || password === passwordConfirmation : true)
  );

  async function load() {
    loading = true;
    error = '';
    try {
      const [usersRes, invitationsRes] = await Promise.all([
        api.get<{ users: UserView[]; roles: RoleInfo[]; abilities: AbilityInfo[] }>('/api/v1/users'),
        api.get<{ invitations: InvitationView[] }>('/api/v1/invitations'),
      ]);
      users = usersRes.users ?? [];
      roles = usersRes.roles ?? [];
      abilities = usersRes.abilities ?? [];
      invitations = invitationsRes.invitations ?? [];
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to load users.';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void load();
  });

  function roleLabel(name: string): string {
    return roles.find((r) => r.name === name)?.label ?? name;
  }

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

  function toggleDirectAbility(name: string) {
    directAbilities = directAbilities.includes(name)
      ? directAbilities.filter((item) => item !== name)
      : [...directAbilities, name];
  }

  function openCreate() {
    editing = null;
    name = '';
    email = '';
    role = roles.find((r) => r.name === 'viewer')?.name ?? roles[0]?.name ?? 'viewer';
    directAbilities = [];
    password = '';
    passwordConfirmation = '';
    formSuperAdmin = false;
    formError = '';
    modalOpen = true;
  }

  function openEdit(user: UserView) {
    editing = user;
    name = user.name;
    email = user.email;
    role = user.role || 'viewer';
    directAbilities = [...(user.direct_abilities ?? [])];
    password = '';
    passwordConfirmation = '';
    formSuperAdmin = user.is_super_admin;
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
      const payload: Record<string, unknown> = {
        name: name.trim(),
        email: email.trim(),
        role,
        abilities: directAbilities,
      };
      if (editing) {
        payload.password = password;
        payload.password_confirmation = passwordConfirmation;
      }
      if (callerIsSuper) {
        payload.is_super_admin = formSuperAdmin;
      }
      if (editing) {
        await api.put<{ user: UserView }>(`/api/v1/users/${editing.id}`, payload);
        app.toast('User updated.');
      } else {
        const res = await api.post<{ invitation_url?: string; email_sent?: boolean }>('/api/v1/users', payload);
        invitationUrl = res.invitation_url ?? '';
        app.toast(
          res.email_sent === false
            ? 'Invitation created, but the email could not be sent. Share the link manually.'
            : 'Invitation sent.'
        );
      }
      modalOpen = false;
      await load();
      if (editing && editing.id === app.user?.id) {
        await app.refresh();
      }
    } catch (err) {
      formError = err instanceof Error ? err.message : 'Unable to save the user.';
    } finally {
      saving = false;
    }
  }

  async function copyInviteLink() {
    try {
      await navigator.clipboard.writeText(invitationUrl);
      app.toast('Invitation link copied.');
    } catch {
      app.toast('Unable to copy the link. Copy it manually.', 'error');
    }
  }

  async function resendInvitation(inv: InvitationView) {
    resendingId = inv.id;
    try {
      const res = await api.post<{ invitation_url?: string; email_sent?: boolean }>(
        `/api/v1/invitations/${inv.id}/resend`
      );
      invitationUrl = res.invitation_url ?? '';
      app.toast(res.email_sent === false ? 'Invitation link regenerated, but email failed.' : 'Invitation sent again.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      resendingId = null;
    }
  }

  async function cancelInvitation(inv: InvitationView) {
    const ok = await app.ask({
      title: 'Cancel invitation',
      message: `Cancel the invitation for ${inv.email}? The link will stop working.`,
      confirmLabel: 'Cancel invitation',
      danger: true,
    });
    if (!ok) {
      return;
    }
    cancellingId = inv.id;
    try {
      await api.del(`/api/v1/invitations/${inv.id}`);
      app.toast('Invitation cancelled.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      cancellingId = null;
    }
  }

  async function remove(user: UserView) {
    const ok = await app.ask({
      title: 'Delete user',
      message: `Delete "${user.name}" (${user.email})? They will lose access to every organization they belong to.`,
      confirmLabel: 'Delete user',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = user.id;
    try {
      await api.del(`/api/v1/users/${user.id}`);
      app.toast('User deleted.');
      await load();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = null;
    }
  }
</script>

<div class="space-y-6">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="text-2xl font-bold tracking-tight">Users</h1>
      <p class="mt-1 text-sm text-base-content/60">
        People with access to <span class="font-medium text-base-content/80">{app.orgName || 'this organization'}</span> and their roles.
      </p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-ghost btn-sm" onclick={load} disabled={loading}>
        <RefreshCw size={15} class={loading ? 'animate-spin' : ''} /> Refresh
      </button>
      {#if canManage}
        <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}>
          <Plus size={15} /> Add user
        </button>
      {/if}
    </div>
  </div>

  {#if error}
    <div class="alert alert-error"><span>{error}</span></div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body p-0">
      {#if loading && users.length === 0}
        <div class="flex items-center gap-3 p-10 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading users…
        </div>
      {:else if users.length === 0}
        <div class="flex flex-col items-center gap-3 p-12 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <Users size={26} />
          </div>
          <div>
            <h2 class="font-semibold">No users found</h2>
            <p class="mt-1 text-sm text-base-content/60">Add a user to give someone access to this organization.</p>
          </div>
          {#if canManage}
            <button type="button" class="btn btn-primary btn-sm" onclick={openCreate}><Plus size={15} /> Add user</button>
          {/if}
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>User</th>
                <th>Role</th>
                <th>Abilities</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each users as user (user.id)}
                <tr class="hover">
                  <td>
                    <div class="flex items-center gap-3">
                      <div class="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[11px] font-bold text-primary">
                        {initials(user.name)}
                      </div>
                      <div class="min-w-0">
                        <div class="flex items-center gap-1.5 font-semibold">
                          <span class="truncate">{user.name}</span>
                          {#if user.id === app.user?.id}
                            <span class="badge badge-ghost badge-xs">You</span>
                          {/if}
                        </div>
                        <div class="truncate text-xs text-base-content/60">{user.email}</div>
                      </div>
                    </div>
                  </td>
                  <td>
                    <span class="badge badge-outline badge-sm capitalize">{roleLabel(user.role)}</span>
                    {#if user.is_super_admin}
                      <span class="badge badge-secondary badge-sm gap-1" title="Super administrator">
                        <ShieldCheck size={11} /> Super admin
                      </span>
                    {/if}
                  </td>
                  <td>
                    {#if user.abilities.length > 0}
                      <span
                        class="badge badge-ghost badge-sm cursor-help"
                        title={user.abilities.map((a) => abilityLabels.get(a) ?? a).join(', ')}
                      >
                        {user.abilities.length} granted
                      </span>
                    {:else}
                      <span class="text-xs text-base-content/40">View only</span>
                    {/if}
                  </td>
                  <td>
                    <div class="flex justify-end gap-1">
                      {#if canManage}
                        <button
                          type="button"
                          class="btn btn-ghost btn-xs"
                          onclick={() => openEdit(user)}
                          title="Edit user"
                          aria-label="Edit user"
                        >
                          <Pencil size={14} />
                        </button>
                        {#if user.id !== app.user?.id}
                          <button
                            type="button"
                            class="btn btn-ghost btn-xs text-error"
                            onclick={() => remove(user)}
                            disabled={deletingId === user.id}
                            title="Delete user"
                            aria-label="Delete user"
                          >
                            {#if deletingId === user.id}
                              <span class="loading loading-spinner loading-xs"></span>
                            {:else}
                              <Trash2 size={14} />
                            {/if}
                          </button>
                        {/if}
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

  {#if canManage && visibleInvitations.length > 0}
    <div class="card border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body p-0">
        <div class="flex items-center gap-2 border-b border-base-300 px-4 py-3">
          <Mail size={17} class="text-primary" />
          <h2 class="font-semibold">Pending invitations</h2>
        </div>
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Invited user</th>
                <th>Role</th>
                <th>Expires</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each visibleInvitations as inv (inv.id)}
                <tr class="hover">
                  <td>
                    <div class="font-semibold">{inv.name}</div>
                    <div class="text-xs text-base-content/60">{inv.email}</div>
                  </td>
                  <td>
                    <span class="badge badge-outline badge-sm">{roleLabel(inv.role)}</span>
                    {#if inv.is_super_admin}
                      <span class="badge badge-secondary badge-sm">Super admin</span>
                    {/if}
                    {#if inv.status === 'expired'}
                      <span class="badge badge-warning badge-sm">Expired</span>
                    {/if}
                  </td>
                  <td class="text-xs text-base-content/60">{new Date(inv.expires_at).toLocaleString()}</td>
                  <td>
                    <div class="flex justify-end gap-1">
                      <button
                        type="button"
                        class="btn btn-ghost btn-xs"
                        onclick={() => resendInvitation(inv)}
                        disabled={resendingId === inv.id || cancellingId === inv.id}
                        title="Resend invitation"
                        aria-label="Resend invitation"
                      >
                        {#if resendingId === inv.id}
                          <span class="loading loading-spinner loading-xs"></span>
                        {:else}
                          <RefreshCw size={14} />
                        {/if}
                      </button>
                      <button
                        type="button"
                        class="btn btn-ghost btn-xs text-error"
                        onclick={() => cancelInvitation(inv)}
                        disabled={cancellingId === inv.id || resendingId === inv.id}
                        title="Cancel invitation"
                        aria-label="Cancel invitation"
                      >
                        {#if cancellingId === inv.id}
                          <span class="loading loading-spinner loading-xs"></span>
                        {:else}
                          <Trash2 size={14} />
                        {/if}
                      </button>
                    </div>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  {/if}

  <div class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body gap-4">
      <div class="flex items-center gap-2">
        <UserPlus size={18} class="text-primary" />
        <h2 class="font-semibold">Roles in this organization</h2>
      </div>
      <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {#each roles as info (info.name)}
          <div class="rounded-box border border-base-300 bg-base-200/40 p-3">
            <div class="text-sm font-semibold capitalize">{info.label}</div>
            <div class="mt-0.5 font-mono text-[11px] text-base-content/50">{info.name}</div>
            <div class="mt-2 flex flex-wrap gap-1">
              {#if info.abilities.length === 0}
                <span class="text-[11px] text-base-content/50">Read-only access</span>
              {:else}
                {#each info.abilities as ability (ability)}
                  <span class="badge badge-ghost badge-xs">{abilityLabels.get(ability) ?? ability}</span>
                {/each}
              {/if}
            </div>
          </div>
        {/each}
      </div>
    </div>
  </div>
</div>

<Modal open={modalOpen} title={editing ? 'Edit user' : 'Add user'} size="md" onclose={closeModal}>
  <form onsubmit={save} class="space-y-4">
    {#if formError}
      <div class="alert alert-error alert-soft text-sm"><span>{formError}</span></div>
    {/if}

    <div class="grid gap-4 sm:grid-cols-2">
      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Name</span>
        <input class="input input-bordered w-full" type="text" bind:value={name} placeholder="Jane Doe" required maxlength="255" autocomplete="off" />
      </label>
      <label class="form-control w-full">
        <span class="label-text mb-1 block text-sm font-medium">Email</span>
        <input class="input input-bordered w-full" type="email" bind:value={email} placeholder="jane@example.com" required autocomplete="off" />
      </label>
    </div>

    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Role</span>
      <select class="select select-bordered w-full" bind:value={role}>
        {#each roles as info (info.name)}
          <option value={info.name}>{info.label}</option>
        {/each}
      </select>
      {#if selectedRole}
        <div class="mt-2 flex flex-wrap gap-1">
          {#if selectedRole.abilities.length === 0}
            <span class="text-[11px] text-base-content/50">This role can view resources but cannot make changes.</span>
          {:else}
            {#each selectedRole.abilities as ability (ability)}
              <span class="badge badge-ghost badge-xs">{abilityLabels.get(ability) ?? ability}</span>
            {/each}
          {/if}
        </div>
      {/if}
    </label>

    <div class="space-y-3">
      <div>
        <div class="text-sm font-medium">Direct abilities</div>
        <p class="mt-0.5 text-xs text-base-content/60">
          Extra abilities granted to this user in this organization on top of their role.
        </p>
      </div>
      {#each abilityGroups as group (group.label)}
        <div class="rounded-box border border-base-300 bg-base-200/40 p-3">
          <div class="mb-2 text-xs font-semibold tracking-wide text-base-content/60 uppercase">{group.label}</div>
          <div class="grid gap-2 sm:grid-cols-2">
            {#each group.abilities as ability (ability.name)}
              <label class="flex cursor-pointer items-start gap-2 rounded-box p-1 hover:bg-base-200">
                <input
                  type="checkbox"
                  class="checkbox checkbox-primary checkbox-sm mt-0.5"
                  checked={directAbilities.includes(ability.name)}
                  onchange={() => toggleDirectAbility(ability.name)}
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

    {#if callerIsSuper}
      <label class="flex cursor-pointer items-start gap-3 rounded-box border border-base-300 p-3">
        <input type="checkbox" class="checkbox checkbox-secondary checkbox-sm mt-0.5" bind:checked={formSuperAdmin} />
        <span>
          <span class="flex items-center gap-1.5 text-sm font-medium"><ShieldCheck size={14} /> Super administrator</span>
          <span class="mt-0.5 block text-xs text-base-content/60">
            Full access to every organization, global settings, roles and user management.
          </span>
        </span>
      </label>
    {/if}

    {#if editing}
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">New password</span>
          <input
            class="input input-bordered w-full"
            type="password"
            bind:value={password}
            minlength="8"
            autocomplete="new-password"
            placeholder="Leave blank to keep current"
          />
        </label>
        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Confirm password</span>
          <input
            class="input input-bordered w-full"
            type="password"
            bind:value={passwordConfirmation}
            minlength="8"
            autocomplete="new-password"
          />
        </label>
      </div>
    {:else}
      <div class="rounded-box border border-base-300 bg-base-200/50 p-3 text-xs text-base-content/70">
        An invitation email with a link to set their password will be sent. The link expires after 7 days and can be used once.
      </div>
    {/if}

    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={closeModal} disabled={saving}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={!canSave}>
        {#if saving}<span class="loading loading-spinner loading-xs"></span>{/if}
        {editing ? 'Save changes' : 'Send invitation'}
      </button>
    </div>
  </form>
</Modal>

<Modal open={invitationUrl !== ''} title="Invitation link" size="md" onclose={() => (invitationUrl = '')}>
  <div class="space-y-4">
    <p class="text-sm text-base-content/70">
      An email was sent to the invited user. You can also share this one-time link directly; it expires after 7 days.
    </p>
    <div class="flex gap-2">
      <input class="input input-bordered input-sm w-full font-mono text-xs" readonly value={invitationUrl} />
      <button type="button" class="btn btn-primary btn-sm gap-1" onclick={copyInviteLink}>
        <Copy size={14} /> Copy
      </button>
    </div>
    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={() => (invitationUrl = '')}>Close</button>
    </div>
  </div>
</Modal>
