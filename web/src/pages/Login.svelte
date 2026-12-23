<script lang="ts">
  import { untrack } from 'svelte';
  import { ArrowRight, Building2, Database, Mail, Moon, Sun, User } from '@lucide/svelte';
  import { api } from '../lib/api';
  import { navigate, router } from '../lib/router.svelte';
  import { app } from '../lib/state.svelte';
  import type { AuthState } from '../lib/types';

  let name = $state('');
  let email = $state('');
  let orgName = $state('');
  let password = $state('');
  let passwordConfirmation = $state('');
  let error = $state('');
  let message = $state('');
  let submitting = $state(false);

  let resetToken = $state('');
  let resetEmail = $state('');
  let resetDone = $state(false);

  let verifyToken = $state('');
  let verifyState = $state<'idle' | 'loading' | 'success' | 'error'>('idle');
  let verifyMessage = $state('');

  let inviteToken = $state('');
  let inviteUser = $state<{ name: string; email: string } | null>(null);
  let inviteLoading = $state(false);
  let inviteError = $state('');

  const mode = $derived(
    router.path === '/forgot-password'
      ? 'forgot'
      : router.path === '/reset-password'
        ? 'reset'
        : router.path === '/verify-email'
          ? 'verify'
          : router.path === '/accept-invitation'
            ? 'invitation'
            : app.setupRequired
              ? 'setup'
              : 'login'
  );
  const setupMode = $derived(mode === 'setup');

  function queryParam(key: string): string {
    try {
      return new URLSearchParams(window.location.search).get(key) ?? '';
    } catch {
      return '';
    }
  }

  $effect(() => {
    const current = mode;
    untrack(() => {
      error = '';
      message = '';
      submitting = false;
      if (current === 'reset') {
        resetToken = queryParam('token');
        resetEmail = queryParam('email');
        resetDone = false;
      } else if (current === 'verify') {
        verifyToken = queryParam('token');
        verifyState = 'idle';
        verifyMessage = '';
        if (verifyToken) {
          void verifyEmail();
        }
      } else if (current === 'invitation') {
        inviteToken = queryParam('token');
        inviteUser = null;
        inviteError = '';
        password = '';
        passwordConfirmation = '';
        if (inviteToken) {
          void loadInvitation();
        } else {
          inviteError = 'This invitation link is missing a token.';
        }
      }
    });
  });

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

  async function submitForgot(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    message = '';
    submitting = true;
    try {
      const res = await api.post<{ message?: string }>('/api/v1/auth/forgot-password', { email: email.trim() });
      message = res.message ?? 'If an account exists for that email address, a password reset link has been sent.';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to send the reset link.';
    } finally {
      submitting = false;
    }
  }

  async function submitReset(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    if (password !== passwordConfirmation) {
      error = 'The password confirmation does not match.';
      return;
    }
    submitting = true;
    try {
      await api.post('/api/v1/auth/reset-password', {
        token: resetToken,
        email: resetEmail.trim(),
        password,
        password_confirmation: passwordConfirmation,
      });
      resetDone = true;
      password = '';
      passwordConfirmation = '';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to reset the password.';
    } finally {
      submitting = false;
    }
  }

  async function verifyEmail() {
    verifyState = 'loading';
    verifyMessage = '';
    try {
      await api.post('/api/v1/auth/verify-email', { token: verifyToken });
      verifyState = 'success';
      verifyMessage = 'Your email address has been verified.';
      if (app.authenticated) {
        void app.refresh();
      }
    } catch (err) {
      verifyState = 'error';
      verifyMessage = err instanceof Error ? err.message : 'Unable to verify the email address.';
    }
  }

  async function loadInvitation() {
    inviteLoading = true;
    inviteError = '';
    try {
      inviteUser = await api.get<{ name: string; email: string }>(
        `/api/v1/auth/invitation?token=${encodeURIComponent(inviteToken)}`
      );
    } catch (err) {
      inviteUser = null;
      inviteError = err instanceof Error ? err.message : 'This invitation link is invalid or has expired.';
    } finally {
      inviteLoading = false;
    }
  }

  async function submitInvitation(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    if (password !== passwordConfirmation) {
      error = 'The password confirmation does not match.';
      return;
    }
    submitting = true;
    try {
      const state = await api.post<AuthState>('/api/v1/auth/invitation', {
        token: inviteToken,
        password,
        password_confirmation: passwordConfirmation,
      });
      app.apply(state);
      app.toast('Welcome! Your account is ready.');
      navigate('/', { replace: true });
    } catch (err) {
      error = err instanceof Error ? err.message : 'Unable to accept the invitation.';
    } finally {
      submitting = false;
    }
  }

  const title = $derived(
    {
      setup: 'Databasement',
      login: 'Databasement',
      forgot: 'Forgot password',
      reset: 'Reset password',
      verify: 'Verify email',
      invitation: 'Complete your registration',
    }[mode]
  );
  const subtitle = $derived(
    mode === 'invitation' && inviteUser
      ? `Welcome, ${inviteUser.name}! Set your password to complete your account setup.`
      : {
          setup: 'Create the first administrator account for this instance.',
          login: 'Sign in to manage your database backups.',
          forgot: 'Enter your email to receive a password reset link.',
          reset: 'Choose a new password for your account.',
          verify: 'Confirm your email address.',
          invitation: 'Set your password to complete your account setup.',
        }[mode]
  );
</script>

<div class="login-shell relative flex min-h-screen flex-col overflow-hidden bg-base-200">
  <div class="pointer-events-none absolute inset-0 bg-[radial-gradient(circle_at_15%_10%,color-mix(in_oklab,var(--color-primary)_14%,transparent),transparent_38%),radial-gradient(circle_at_85%_90%,color-mix(in_oklab,var(--color-accent)_12%,transparent),transparent_36%)]" aria-hidden="true"></div>
  <header class="relative z-10 flex items-center justify-between px-5 py-4 md:px-8">
    <div class="flex items-center gap-2.5">
      <span class="flex h-8 w-8 items-center justify-center rounded-lg bg-primary text-primary-content shadow-sm">
        <Database size={17} />
      </span>
      <span class="text-sm font-bold tracking-tight">Databasement</span>
    </div>
    <button
      type="button"
      class="btn btn-ghost btn-sm gap-2 text-base-content/70"
      onclick={() => app.toggleTheme()}
      aria-label={app.theme === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
    >
      {#if app.theme === 'dark'}<Sun size={16} /> Light{:else}<Moon size={16} /> Dark{/if}
    </button>
  </header>

  <div class="relative z-10 flex flex-1 items-center justify-center p-4 pb-10">
    <div class="page-enter w-full max-w-[26rem]">
      <div class="mb-6 flex flex-col items-center text-center">
        <div class="mb-4 flex h-14 w-14 items-center justify-center rounded-2xl bg-primary text-primary-content shadow-md">
          <Database size={28} />
        </div>
        <h1 class="page-title">{title}</h1>
        <p class="mt-1.5 max-w-xs text-sm text-base-content/62">{subtitle}</p>
      </div>

      <div class="card border border-base-300/80 bg-base-100 shadow-xl shadow-base-content/5">
        <div class="card-body gap-5 p-6">
        {#if error}
          <div class="alert alert-error alert-soft text-sm"><span>{error}</span></div>
        {/if}
        {#if message}
          <div class="alert alert-success alert-soft text-sm"><span>{message}</span></div>
        {/if}

        {#if mode === 'verify'}
          {#if verifyState === 'loading'}
            <div class="flex items-center justify-center gap-3 py-4 text-sm text-base-content/70">
              <span class="loading loading-spinner loading-sm"></span> Verifying your email address…
            </div>
          {:else if verifyState === 'success'}
            <div class="alert alert-success alert-soft text-sm"><span>{verifyMessage}</span></div>
            <button type="button" class="btn btn-primary w-full" onclick={() => navigate(app.authenticated ? '/' : '/login', { replace: true })}>
              {app.authenticated ? 'Go to dashboard' : 'Sign in'}
            </button>
          {:else if verifyState === 'error'}
            <div class="alert alert-error alert-soft text-sm"><span>{verifyMessage}</span></div>
            <button type="button" class="btn btn-primary w-full" onclick={() => navigate('/login', { replace: true })}>Back to sign in</button>
          {:else if !verifyToken}
            <div class="alert alert-warning alert-soft text-sm"><span>This verification link is missing a token.</span></div>
            <button type="button" class="btn btn-primary w-full" onclick={() => navigate(app.authenticated ? '/' : '/login', { replace: true })}>Continue</button>
          {/if}
        {:else if mode === 'invitation'}
          {#if inviteLoading}
            <div class="flex items-center justify-center gap-3 py-4 text-sm text-base-content/70">
              <span class="loading loading-spinner loading-sm"></span> Checking your invitation…
            </div>
          {:else if inviteError}
            <div class="alert alert-error alert-soft text-sm"><span>{inviteError}</span></div>
            <button type="button" class="btn btn-primary w-full" onclick={() => navigate('/login', { replace: true })}>Back to sign in</button>
          {:else if inviteUser}
            <form class="space-y-4" onsubmit={submitInvitation}>
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Email address</span>
                <input class="input input-bordered w-full" type="email" value={inviteUser.email} readonly disabled />
              </label>
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Password</span>
                <input class="input input-bordered w-full" type="password" bind:value={password} placeholder="At least 8 characters" autocomplete="new-password" minlength="8" required />
              </label>
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Confirm password</span>
                <input class="input input-bordered w-full" type="password" bind:value={passwordConfirmation} placeholder="Repeat the password" autocomplete="new-password" minlength="8" required />
              </label>
              <button type="submit" class="btn btn-primary mt-1 w-full" disabled={submitting}>
                {#if submitting}<span class="loading loading-spinner loading-sm"></span>{/if}
                Complete registration
              </button>
            </form>
          {/if}
        {:else if mode === 'forgot'}
          <form class="space-y-4" onsubmit={submitForgot}>
            <label class="form-control w-full">
              <span class="label-text mb-1 block text-sm font-medium">Email address</span>
              <div class="input input-bordered flex w-full items-center gap-2">
                <Mail size={16} class="text-base-content/50" />
                <input class="grow" type="email" bind:value={email} placeholder="you@example.com" autocomplete="email" required />
              </div>
            </label>
            <button type="submit" class="btn btn-primary w-full" disabled={submitting}>
              {#if submitting}<span class="loading loading-spinner loading-sm"></span>{/if}
              Email password reset link
            </button>
            <div class="text-center text-sm">
              <button type="button" class="link" onclick={() => navigate('/login')}>Back to sign in</button>
            </div>
          </form>
        {:else if mode === 'reset'}
          {#if resetDone}
            <div class="alert alert-success alert-soft text-sm"><span>Your password has been reset. You can now sign in with your new password.</span></div>
            <button type="button" class="btn btn-primary w-full" onclick={() => navigate('/login', { replace: true })}>Sign in</button>
          {:else}
            <form class="space-y-4" onsubmit={submitReset}>
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Email address</span>
                <input class="input input-bordered w-full" type="email" bind:value={resetEmail} autocomplete="email" required />
              </label>
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">New password</span>
                <input class="input input-bordered w-full" type="password" bind:value={password} autocomplete="new-password" minlength="8" required />
              </label>
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Confirm password</span>
                <input class="input input-bordered w-full" type="password" bind:value={passwordConfirmation} autocomplete="new-password" minlength="8" required />
              </label>
              <button type="submit" class="btn btn-primary w-full" disabled={submitting || !resetToken}>
                {#if submitting}<span class="loading loading-spinner loading-sm"></span>{/if}
                Reset password
              </button>
              <div class="text-center text-sm">
                <button type="button" class="link" onclick={() => navigate('/forgot-password')}>Request a new link</button>
              </div>
            </form>
          {/if}
        {:else}
          <form class="space-y-4" onsubmit={submit}>
            {#if setupMode}
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Your name</span>
                <div class="input input-bordered flex w-full items-center gap-2">
                  <User size={16} class="text-base-content/50" />
                  <input class="grow" type="text" bind:value={name} placeholder="Jane Doe" autocomplete="name" required />
                </div>
              </label>
            {/if}
            <label class="form-control w-full">
              <span class="label-text mb-1 block text-sm font-medium">Email address</span>
              <div class="input input-bordered flex w-full items-center gap-2">
                <Mail size={16} class="text-base-content/50" />
                <input class="grow" type="email" bind:value={email} placeholder="you@example.com" autocomplete="email" required />
              </div>
            </label>
            {#if setupMode}
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Organization name</span>
                <div class="input input-bordered flex w-full items-center gap-2">
                  <Building2 size={16} class="text-base-content/50" />
                  <input class="grow" type="text" bind:value={orgName} placeholder="My Organization" autocomplete="organization" />
                </div>
              </label>
            {/if}
            <label class="form-control w-full">
              <span class="label-text mb-1 block text-sm font-medium">Password</span>
              <input class="input input-bordered w-full" type="password" bind:value={password} placeholder={setupMode ? 'At least 8 characters' : 'Your password'} autocomplete={setupMode ? 'new-password' : 'current-password'} minlength={setupMode ? 8 : undefined} required />
            </label>
            {#if setupMode}
              <label class="form-control w-full">
                <span class="label-text mb-1 block text-sm font-medium">Confirm password</span>
                <input class="input input-bordered w-full" type="password" bind:value={passwordConfirmation} placeholder="Repeat the password" autocomplete="new-password" minlength="8" required />
              </label>
            {:else}
              <div class="flex justify-end">
                <button type="button" class="link link-hover text-xs font-medium text-primary" onclick={() => navigate('/forgot-password')}>Forgot your password?</button>
              </div>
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
        {/if}
      </div>
      </div>

      <p class="mt-6 flex items-center justify-center gap-1.5 text-center text-xs text-base-content/50 tabular-nums">
        <span>Databasement</span>
        {#if app.version}<span aria-hidden="true">&middot;</span><span>v{app.version}</span>{/if}
      </p>
    </div>
  </div>
</div>
