<script lang="ts">
  import {
    Building2,
    Check,
    Copy,
    KeyRound,
    Lock,
    Moon,
    Palette,
    Plus,
    RefreshCw,
    Sun,
    Trash2,
    User,
  } from '@lucide/svelte';
  import Modal from '../components/Modal.svelte';
  import { api } from '../lib/api';
  import { copyText, formatDate, timeAgo } from '../lib/format';
  import { app } from '../lib/state.svelte';
  import type { APIToken, AuthState } from '../lib/types';

  // ---- Profile ----
  let profileName = $state(app.user?.name ?? '');
  let profileEmail = $state(app.user?.email ?? '');
  let profileError = $state('');
  let savingProfile = $state(false);
  let resendingVerification = $state(false);

  async function resendVerification() {
    resendingVerification = true;
    try {
      await api.post('/api/v1/auth/email/verification-notification');
      app.toast('Verification email sent.');
    } catch (err) {
      app.notifyError(err);
    } finally {
      resendingVerification = false;
    }
  }

  async function saveProfile(event: SubmitEvent) {
    event.preventDefault();
    profileError = '';
    savingProfile = true;
    try {
      const state = await api.put<AuthState>('/api/v1/auth/profile', {
        name: profileName.trim(),
        email: profileEmail.trim(),
      });
      app.apply(state);
      profileName = state.user?.name ?? profileName;
      profileEmail = state.user?.email ?? profileEmail;
      app.toast('Profile updated.');
    } catch (err) {
      profileError = err instanceof Error ? err.message : 'Unable to update your profile.';
    } finally {
      savingProfile = false;
    }
  }

  // ---- Password ----
  let currentPassword = $state('');
  let newPassword = $state('');
  let confirmPassword = $state('');
  let passwordError = $state('');
  let savingPassword = $state(false);
  const canSavePassword = $derived(
    currentPassword !== '' && newPassword.length >= 8 && confirmPassword !== '' && !savingPassword
  );

  async function savePassword(event: SubmitEvent) {
    event.preventDefault();
    passwordError = '';
    savingPassword = true;
    try {
      await api.put('/api/v1/auth/password', {
        current_password: currentPassword,
        password: newPassword,
        password_confirmation: confirmPassword,
      });
      currentPassword = '';
      newPassword = '';
      confirmPassword = '';
      app.toast('Password updated.');
    } catch (err) {
      passwordError = err instanceof Error ? err.message : 'Unable to update your password.';
    } finally {
      savingPassword = false;
    }
  }

  // ---- Organization ----
  let orgChoice = $state(app.orgId);
  let switchingOrg = $state(false);

  async function switchOrg(event: SubmitEvent) {
    event.preventDefault();
    if (!orgChoice || orgChoice === app.orgId) {
      return;
    }
    switchingOrg = true;
    try {
      const state = await api.put<AuthState>('/api/v1/auth/organization', { organization_id: orgChoice });
      app.apply(state);
      app.toast(`Switched to ${state.current_organization_name}.`);
    } catch (err) {
      app.notifyError(err);
      orgChoice = app.orgId;
    } finally {
      switchingOrg = false;
    }
  }

  // ---- Appearance ----
  function setTheme(theme: 'light' | 'dark') {
    if (app.theme !== theme) {
      app.toggleTheme();
    }
  }

  // ---- Personal API tokens ----
  let tokens = $state<APIToken[]>([]);
  let tokensLoading = $state(true);
  let tokensError = $state('');

  let createOpen = $state(false);
  let tokenName = $state('');
  let createError = $state('');
  let creating = $state(false);

  let revealOpen = $state(false);
  let revealedName = $state('');
  let revealedToken = $state('');
  let copied = $state(false);

  let deletingId = $state('');

  const canCreateToken = $derived(tokenName.trim() !== '' && !creating);

  async function loadTokens() {
    tokensLoading = true;
    tokensError = '';
    try {
      const res = await api.get<{ tokens: APIToken[] }>('/api/v1/tokens');
      tokens = res.tokens ?? [];
    } catch (err) {
      tokensError = err instanceof Error ? err.message : 'Unable to load API tokens.';
    } finally {
      tokensLoading = false;
    }
  }

  $effect(() => {
    void loadTokens();
  });

  function openCreateToken() {
    tokenName = '';
    createError = '';
    createOpen = true;
  }

  function closeCreateToken() {
    if (!creating) {
      createOpen = false;
    }
  }

  async function createToken(event: SubmitEvent) {
    event.preventDefault();
    createError = '';
    creating = true;
    try {
      const res = await api.post<{ id: string; name: string; token: string }>('/api/v1/tokens', {
        name: tokenName.trim(),
      });
      createOpen = false;
      tokenName = '';
      revealedName = res.name;
      revealedToken = res.token;
      copied = false;
      revealOpen = true;
      app.toast('API token created.');
      await loadTokens();
    } catch (err) {
      createError = err instanceof Error ? err.message : 'Unable to create the API token.';
    } finally {
      creating = false;
    }
  }

  async function copyRevealedToken() {
    const ok = await copyText(revealedToken);
    if (ok) {
      app.toast('Copied to clipboard.');
      copied = true;
      setTimeout(() => (copied = false), 2000);
    } else {
      app.toast('Unable to copy. Select the text and copy it manually.', 'error');
    }
  }

  async function deleteToken(token: APIToken) {
    const ok = await app.ask({
      title: 'Revoke API token',
      message: `Revoke "${token.name}"? Any integration using this token stops working immediately.`,
      confirmLabel: 'Revoke token',
      danger: true,
    });
    if (!ok) {
      return;
    }
    deletingId = token.id;
    try {
      await api.del(`/api/v1/tokens/${encodeURIComponent(token.id)}`);
      app.toast('API token revoked.');
      await loadTokens();
    } catch (err) {
      app.notifyError(err);
    } finally {
      deletingId = '';
    }
  }
</script>

<div class="space-y-6">
  <div>
    <h1 class="text-2xl font-bold tracking-tight">Settings</h1>
    <p class="mt-1 text-sm text-base-content/60">Manage your profile, security, workspace and personal API tokens.</p>
  </div>

  <div class="grid gap-6 lg:grid-cols-2">
    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <form class="card-body gap-4" onsubmit={saveProfile}>
        <div class="flex items-center gap-2">
          <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
            <User size={17} />
          </div>
          <h2 class="font-semibold">Profile</h2>
        </div>

        {#if profileError}
          <div class="alert alert-error alert-soft text-sm"><span>{profileError}</span></div>
        {/if}

        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Name</span>
          <input class="input input-bordered w-full" type="text" bind:value={profileName} required maxlength="255" autocomplete="name" />
        </label>

        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Email</span>
          <input class="input input-bordered w-full" type="email" bind:value={profileEmail} required autocomplete="email" />
          <span class="mt-1 text-xs text-base-content/60">
            Used to sign in to Databasement. Changing it requires verifying the new address.
          </span>
        </label>

        {#if app.user && !app.user.email_verified_at}
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-box border border-warning/40 bg-warning/10 px-3 py-2 text-xs">
            <span>Your email address is not verified yet.</span>
            <button type="button" class="btn btn-outline btn-xs" onclick={resendVerification} disabled={resendingVerification}>
              {#if resendingVerification}<span class="loading loading-spinner loading-xs"></span>{/if}
              Resend verification email
            </button>
          </div>
        {/if}

        <div class="card-actions justify-end">
          <button type="submit" class="btn btn-primary btn-sm" disabled={savingProfile || profileName.trim() === '' || profileEmail.trim() === ''}>
            {#if savingProfile}<span class="loading loading-spinner loading-xs"></span>{/if}
            Save profile
          </button>
        </div>
      </form>
    </section>

    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <form class="card-body gap-4" onsubmit={savePassword}>
        <div class="flex items-center gap-2">
          <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
            <Lock size={17} />
          </div>
          <h2 class="font-semibold">Password</h2>
        </div>

        {#if passwordError}
          <div class="alert alert-error alert-soft text-sm"><span>{passwordError}</span></div>
        {/if}

        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Current password</span>
          <input class="input input-bordered w-full" type="password" bind:value={currentPassword} required autocomplete="current-password" />
        </label>

        <div class="grid gap-4 sm:grid-cols-2">
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">New password</span>
            <input
              class="input input-bordered w-full"
              type="password"
              bind:value={newPassword}
              required
              minlength="8"
              autocomplete="new-password"
              placeholder="At least 8 characters"
            />
          </label>
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Confirm password</span>
            <input
              class="input input-bordered w-full"
              type="password"
              bind:value={confirmPassword}
              required
              minlength="8"
              autocomplete="new-password"
            />
          </label>
        </div>

        <div class="card-actions justify-end">
          <button type="submit" class="btn btn-primary btn-sm" disabled={!canSavePassword}>
            {#if savingPassword}<span class="loading loading-spinner loading-xs"></span>{/if}
            Update password
          </button>
        </div>
      </form>
    </section>

    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body gap-4">
        <div class="flex items-center gap-2">
          <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
            <Building2 size={17} />
          </div>
          <h2 class="font-semibold">Organization</h2>
        </div>

        {#if app.memberships.length > 1}
          <form class="space-y-3" onsubmit={switchOrg}>
            <label class="form-control w-full">
              <span class="label-text mb-1 block text-sm font-medium">Active organization</span>
              <select class="select select-bordered w-full" bind:value={orgChoice} disabled={switchingOrg}>
                {#each app.memberships as membership (membership.organization_id)}
                  <option value={membership.organization_id}>{membership.organization_name}</option>
                {/each}
              </select>
            </label>
            <p class="text-xs text-base-content/60">
              Switching changes the active workspace for this browser session. Your role is per organization: you are
              <span class="font-medium capitalize">{app.role}</span> in {app.orgName}.
            </p>
            <div class="card-actions justify-end">
              <button type="submit" class="btn btn-primary btn-sm" disabled={switchingOrg || orgChoice === app.orgId}>
                {#if switchingOrg}<span class="loading loading-spinner loading-xs"></span>{/if}
                Switch organization
              </button>
            </div>
          </form>
        {:else}
          <div class="rounded-box border border-base-300 bg-base-200/40 p-3">
            <div class="text-sm font-semibold">{app.orgName || 'Organization'}</div>
            <div class="mt-0.5 text-xs text-base-content/60">
              Your role: <span class="font-medium capitalize">{app.role}</span>. You belong to a single organization.
            </div>
          </div>
        {/if}
      </div>
    </section>

    <section class="card border border-base-300 bg-base-100 shadow-sm">
      <div class="card-body gap-4">
        <div class="flex items-center gap-2">
          <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
            <Palette size={17} />
          </div>
          <h2 class="font-semibold">Appearance</h2>
        </div>

        <div>
          <span class="label-text mb-2 block text-sm font-medium">Theme</span>
          <div class="join">
            <button
              type="button"
              class="btn join-item btn-sm {app.theme === 'light' ? 'btn-primary' : 'btn-outline'}"
              onclick={() => setTheme('light')}
              aria-pressed={app.theme === 'light'}
            >
              <Sun size={15} /> Light
            </button>
            <button
              type="button"
              class="btn join-item btn-sm {app.theme === 'dark' ? 'btn-primary' : 'btn-outline'}"
              onclick={() => setTheme('dark')}
              aria-pressed={app.theme === 'dark'}
            >
              <Moon size={15} /> Dark
            </button>
          </div>
          <p class="mt-2 text-xs text-base-content/60">The selected theme is stored in this browser only.</p>
        </div>

        <div class="mt-auto flex items-center justify-between rounded-box border border-base-300 bg-base-200/40 px-3 py-2 text-xs">
          <span class="text-base-content/60">Databasement version</span>
          <span class="font-mono font-medium">v{app.version || '2.0.0'}</span>
        </div>
      </div>
    </section>
  </div>

  <section class="card border border-base-300 bg-base-100 shadow-sm">
    <div class="card-body gap-4 p-0">
      <div class="flex flex-wrap items-start justify-between gap-3 p-5 pb-0">
        <div>
          <div class="flex items-center gap-2">
            <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <KeyRound size={17} />
            </div>
            <h2 class="font-semibold">Personal API tokens</h2>
          </div>
          <p class="mt-1 text-xs text-base-content/60">
            Authenticate scripts and integrations against the REST API with <code class="font-mono">Authorization: Bearer &lt;token&gt;</code>.
            Tokens act as you inside the current organization.
          </p>
        </div>
        <div class="flex items-center gap-2">
          <button type="button" class="btn btn-ghost btn-sm" onclick={loadTokens} disabled={tokensLoading}>
            <RefreshCw size={15} class={tokensLoading ? 'animate-spin' : ''} /> Refresh
          </button>
          <button type="button" class="btn btn-primary btn-sm" onclick={openCreateToken}>
            <Plus size={15} /> Create token
          </button>
        </div>
      </div>

      {#if tokensError}
        <div class="px-5"><div class="alert alert-error text-sm"><span>{tokensError}</span></div></div>
      {/if}

      {#if tokensLoading && tokens.length === 0}
        <div class="flex items-center gap-3 p-8 text-base-content/60">
          <span class="loading loading-spinner loading-md"></span> Loading tokens…
        </div>
      {:else if tokens.length === 0}
        <div class="flex flex-col items-center gap-2 px-6 py-10 text-center">
          <div class="flex h-12 w-12 items-center justify-center rounded-2xl bg-base-200 text-base-content/50">
            <KeyRound size={24} />
          </div>
          <h3 class="font-semibold">No API tokens yet</h3>
          <p class="max-w-md text-sm text-base-content/60">
            Create a personal token to call the Databasement API from automation. The token value is shown only once at creation time.
          </p>
        </div>
      {:else}
        <div class="overflow-x-auto">
          <table class="table table-sm">
            <thead>
              <tr>
                <th>Name</th>
                <th>Created</th>
                <th>Last used</th>
                <th class="text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {#each tokens as token (token.id)}
                <tr class="hover">
                  <td class="font-medium">{token.name}</td>
                  <td class="text-xs whitespace-nowrap">{formatDate(token.created_at)}</td>
                  <td class="text-xs whitespace-nowrap">
                    {#if token.last_used_at}
                      <span title={formatDate(token.last_used_at)}>{timeAgo(token.last_used_at)}</span>
                    {:else}
                      <span class="text-base-content/40">Never used</span>
                    {/if}
                  </td>
                  <td>
                    <div class="flex justify-end">
                      <button
                        type="button"
                        class="btn btn-ghost btn-xs text-error"
                        onclick={() => deleteToken(token)}
                        disabled={deletingId === token.id}
                        title="Revoke token"
                        aria-label="Revoke token"
                      >
                        {#if deletingId === token.id}
                          <span class="loading loading-spinner loading-xs"></span>
                        {:else}
                          <Trash2 size={14} />
                        {/if}
                        Revoke
                      </button>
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
</div>

<Modal open={createOpen} title="Create API token" size="sm" onclose={closeCreateToken}>
  <form onsubmit={createToken} class="space-y-4">
    {#if createError}
      <div class="alert alert-error alert-soft text-sm"><span>{createError}</span></div>
    {/if}
    <label class="form-control w-full">
      <span class="label-text mb-1 block text-sm font-medium">Token name</span>
      <input
        class="input input-bordered w-full"
        type="text"
        bind:value={tokenName}
        placeholder="CI backup trigger"
        required
        maxlength="255"
        autocomplete="off"
      />
      <span class="mt-1 text-xs text-base-content/60">A label to help you remember where this token is used.</span>
    </label>
    <div class="modal-action">
      <button type="button" class="btn btn-ghost btn-sm" onclick={closeCreateToken} disabled={creating}>Cancel</button>
      <button type="submit" class="btn btn-primary btn-sm" disabled={!canCreateToken}>
        {#if creating}<span class="loading loading-spinner loading-xs"></span>{/if}
        Create token
      </button>
    </div>
  </form>
</Modal>

<Modal open={revealOpen} title={`Token "${revealedName}"`} size="md" onclose={() => (revealOpen = false)}>
  <div class="space-y-4">
    <div class="alert alert-warning alert-soft text-sm">
      <KeyRound size={18} />
      <span>Copy this token now. It is shown only once and cannot be recovered later.</span>
    </div>

    <div>
      <span class="mb-1 block text-sm font-medium">API token</span>
      <div class="flex gap-2">
        <input class="input input-bordered w-full font-mono text-xs" type="text" readonly value={revealedToken} />
        <button type="button" class="btn btn-outline btn-sm shrink-0 gap-1" onclick={copyRevealedToken}>
          {#if copied}<Check size={14} />{:else}<Copy size={14} />{/if}
          Copy
        </button>
      </div>
    </div>

    <div>
      <span class="mb-1 block text-sm font-medium">Example request</span>
      <pre class="overflow-x-auto rounded-box bg-base-200 p-3 font-mono text-xs leading-relaxed">curl -H "Authorization: Bearer {revealedToken}" \
  -H "Accept: application/json" \
  {window.location.origin}/api/v1/servers</pre>
    </div>

    <div class="modal-action">
      <button type="button" class="btn btn-primary btn-sm" onclick={() => (revealOpen = false)}>Done</button>
    </div>
  </div>
</Modal>
