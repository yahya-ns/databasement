<script lang="ts">
  import { ArrowRight, Building2, Database, Mail, User } from '@lucide/svelte';
  import { api } from '../lib/api';
  import { navigate } from '../lib/router.svelte';
  import { app } from '../lib/state.svelte';
  import type { AuthState } from '../lib/types';

  let name = $state('');
  let email = $state('');
  let orgName = $state('');
  let password = $state('');
  let passwordConfirmation = $state('');
  let error = $state('');
  let submitting = $state(false);

  const setupMode = $derived(app.setupRequired);

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    submitting = true;
    try {
      if (setupMode) {
        if (password !== passwordConfirmation) {
          error = 'The password confirmation does not match.';
          return;
        }
        const state = await api.post<AuthState>('/api/v1/auth/setup', {
          name,
          email,
          organization_name: orgName,
          password,
          password_confirmation: passwordConfirmation,
        });
        app.apply(state);
        app.toast('Administrator account created. Welcome to Databasement.');
      } else {
        const state = await api.post<AuthState>('/api/v1/auth/login', { email, password });
        app.apply(state);
        app.toast(`Welcome back, ${state.user?.name ?? 'there'}.`);
      }
      navigate('/', { replace: true });
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to continue.';
    } finally {
      submitting = false;
    }
  }
</script>

<div class="relative flex min-h-screen items-center justify-center overflow-hidden bg-base-200 p-4">
  <div class="pointer-events-none absolute -top-32 -left-32 h-96 w-96 rounded-full bg-primary/15 blur-3xl"></div>
  <div class="pointer-events-none absolute -right-32 -bottom-32 h-96 w-96 rounded-full bg-secondary/15 blur-3xl"></div>

  <div class="relative z-10 w-full max-w-md">
    <div class="mb-6 flex flex-col items-center text-center">
      <div class="mb-3 flex h-14 w-14 items-center justify-center rounded-2xl bg-primary text-primary-content shadow-lg">
        <Database size={30} />
      </div>
      <h1 class="text-2xl font-bold tracking-tight">Databasement</h1>
      <p class="mt-1 text-sm text-base-content/60">
        {setupMode ? 'Create the first administrator account for this instance.' : 'Sign in to manage your database backups.'}
      </p>
    </div>

    <div class="card border border-base-300 bg-base-100 shadow-xl">
      <form class="card-body gap-4" onsubmit={submit}>
        {#if error}
          <div class="alert alert-error alert-soft text-sm"><span>{error}</span></div>
        {/if}

        {#if setupMode}
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Your name</span>
            <div class="input input-bordered flex w-full items-center gap-2">
              <User size={16} class="text-base-content/50" />
              <input
                class="grow"
                type="text"
                bind:value={name}
                placeholder="Jane Doe"
                autocomplete="name"
                required
              />
            </div>
          </label>
        {/if}

        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Email address</span>
          <div class="input input-bordered flex w-full items-center gap-2">
            <Mail size={16} class="text-base-content/50" />
            <input
              class="grow"
              type="email"
              bind:value={email}
              placeholder="you@example.com"
              autocomplete="email"
              required
            />
          </div>
        </label>

        {#if setupMode}
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Organization name</span>
            <div class="input input-bordered flex w-full items-center gap-2">
              <Building2 size={16} class="text-base-content/50" />
              <input
                class="grow"
                type="text"
                bind:value={orgName}
                placeholder="My Organization"
                autocomplete="organization"
              />
            </div>
          </label>
        {/if}

        <label class="form-control w-full">
          <span class="label-text mb-1 block text-sm font-medium">Password</span>
          <input
            class="input input-bordered w-full"
            type="password"
            bind:value={password}
            placeholder={setupMode ? 'At least 8 characters' : 'Your password'}
            autocomplete={setupMode ? 'new-password' : 'current-password'}
            minlength={setupMode ? 8 : undefined}
            required
          />
        </label>

        {#if setupMode}
          <label class="form-control w-full">
            <span class="label-text mb-1 block text-sm font-medium">Confirm password</span>
            <input
              class="input input-bordered w-full"
              type="password"
              bind:value={passwordConfirmation}
              placeholder="Repeat the password"
              autocomplete="new-password"
              minlength="8"
              required
            />
          </label>
        {/if}

        <button type="submit" class="btn btn-primary mt-1 w-full" disabled={submitting}>
          {#if submitting}
            <span class="loading loading-spinner loading-sm"></span>
          {:else}
            <ArrowRight size={16} />
          {/if}
          {setupMode ? 'Create account' : 'Sign in'}
        </button>
      </form>
    </div>

    <p class="mt-6 text-center text-xs text-base-content/50">
      Databasement{#if app.version} · v{app.version}{/if}
    </p>
  </div>
</div>
