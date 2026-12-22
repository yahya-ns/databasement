<script lang="ts">
  import { onMount } from 'svelte';
  import {
    Building2,
    CalendarClock,
    Camera,
    Cog,
    Cpu,
    Database,
    HardDrive,
    History,
    LayoutDashboard,
    ListChecks,
    LogOut,
    Menu,
    Moon,
    Settings,
    Sun,
    Users,
  } from '@lucide/svelte';
  import { api, onUnauthorized } from './lib/api';
  import { initials } from './lib/format';
  import { matchRoute, navigate, router } from './lib/router.svelte';
  import { app } from './lib/state.svelte';
  import type { AuthState } from './lib/types';
  import Agents from './pages/Agents.svelte';
  import Configuration from './pages/Configuration.svelte';
  import Dashboard from './pages/Dashboard.svelte';
  import Jobs from './pages/Jobs.svelte';
  import Login from './pages/Login.svelte';
  import Restores from './pages/Restores.svelte';
  import Schedules from './pages/Schedules.svelte';
  import ServerForm from './pages/ServerForm.svelte';
  import Servers from './pages/Servers.svelte';
  import SettingsPage from './pages/Settings.svelte';
  import Snapshots from './pages/Snapshots.svelte';
  import UsersPage from './pages/Users.svelte';
  import Volumes from './pages/Volumes.svelte';

  const navItems = [
    { label: 'Dashboard', path: '/', icon: LayoutDashboard },
    { label: 'Database Servers', path: '/servers', icon: Database },
    { label: 'Snapshots', path: '/snapshots', icon: Camera },
    { label: 'Restores', path: '/restores', icon: History },
    { label: 'Jobs', path: '/jobs', icon: ListChecks },
    { label: 'Volumes', path: '/volumes', icon: HardDrive },
    { label: 'Schedules', path: '/schedules', icon: CalendarClock },
    { label: 'Agents', path: '/agents', icon: Cpu },
    { label: 'Users', path: '/users', icon: Users },
    { label: 'Configuration', path: '/configuration', icon: Cog },
    { label: 'Settings', path: '/settings', icon: Settings },
  ];

  let drawerOpen = $state(false);
  let switchingOrg = $state(false);

  const mServerEdit = $derived(matchRoute('/servers/:id/edit', router.path));
  const isDashboard = $derived(router.path === '/' || router.path === '/dashboard');
  const isServers = $derived(router.path === '/servers');
  const isServerNew = $derived(router.path === '/servers/new');
  const isSnapshots = $derived(router.path === '/snapshots');
  const isRestores = $derived(router.path === '/restores');
  const isJobs = $derived(router.path === '/jobs');
  const isVolumes = $derived(router.path === '/volumes');
  const isSchedules = $derived(router.path === '/schedules');
  const isAgents = $derived(router.path === '/agents');
  const isUsers = $derived(router.path === '/users');
  const isConfiguration = $derived(router.path === '/configuration');
  const isSettings = $derived(router.path === '/settings');

  $effect(() => {
    app.applyTheme();
  });

  const isAuthPage =
    router.path === '/login' ||
    router.path === '/setup' ||
    router.path === '/forgot-password' ||
    router.path === '/reset-password' ||
    router.path === '/accept-invitation';

  $effect(() => {
    if (app.ready && app.authenticated && isAuthPage) {
      navigate('/', { replace: true });
    }
  });

  onMount(() => {
    router.start();
    app.routerNavigate = (to: string) => navigate(to, { replace: true });
    onUnauthorized(() => {
      app.reset();
      navigate('/login', { replace: true });
    });
    void app.bootstrap();
  });

  function isActive(path: string): boolean {
    if (path === '/') {
      return router.path === '/' || router.path === '/dashboard';
    }
    return router.path === path || router.path.startsWith(`${path}/`);
  }

  function go(path: string) {
    drawerOpen = false;
    navigate(path);
  }

  async function switchOrg(event: Event) {
    const select = event.currentTarget as HTMLSelectElement;
    const orgId = select.value;
    if (!orgId || orgId === app.orgId) {
      return;
    }
    switchingOrg = true;
    try {
      const state = await api.put<AuthState>('/api/v1/auth/organization', { organization_id: orgId });
      app.apply(state);
      app.toast(`Switched to ${state.current_organization_name}.`);
    } catch (err) {
      app.notifyError(err);
      select.value = app.orgId;
    } finally {
      switchingOrg = false;
    }
  }
</script>

{#if !app.ready}
  <div class="flex min-h-screen flex-col items-center justify-center gap-3 bg-base-200">
    <span class="loading loading-spinner loading-lg text-primary"></span>
    <p class="text-sm text-base-content/60">Starting Databasement…</p>
  </div>
{:else if !app.authenticated || router.path === '/verify-email'}
  <Login />
{:else}
  <div class="drawer lg:drawer-open">
    <input id="app-drawer" type="checkbox" class="drawer-toggle" bind:checked={drawerOpen} />

    <div class="drawer-content flex min-h-screen flex-col bg-base-200">
      <header class="sticky top-0 z-30 flex items-center gap-3 border-b border-base-300 bg-base-100/90 px-4 py-3 backdrop-blur lg:hidden">
        <label for="app-drawer" class="btn btn-square btn-ghost btn-sm" aria-label="Open navigation">
          <Menu size={20} />
        </label>
        <span class="flex items-center gap-2 font-semibold">
          <Database size={18} class="text-primary" />
          Databasement
        </span>
      </header>

      <main class="mx-auto w-full max-w-[1500px] flex-1 p-4 md:p-6 lg:p-8">
        {#key `${router.path}|${app.orgId}`}
          {#if mServerEdit}
            <ServerForm id={mServerEdit.id} />
          {:else if isServerNew}
            <ServerForm />
          {:else if isServers}
            <Servers />
          {:else if isSnapshots}
            <Snapshots />
          {:else if isRestores}
            <Restores />
          {:else if isJobs}
            <Jobs />
          {:else if isVolumes}
            <Volumes />
          {:else if isSchedules}
            <Schedules />
          {:else if isAgents}
            <Agents />
          {:else if isUsers}
            <UsersPage />
          {:else if isConfiguration}
            <Configuration />
          {:else if isSettings}
            <SettingsPage />
          {:else if isDashboard}
            <Dashboard />
          {:else}
            <div class="flex flex-col items-center justify-center gap-4 py-24 text-center">
              <div class="text-6xl font-black text-base-content/15">404</div>
              <div>
                <h1 class="text-xl font-bold">Page not found</h1>
                <p class="mt-1 text-sm text-base-content/60">The page you were looking for does not exist.</p>
              </div>
              <button type="button" class="btn btn-primary btn-sm" onclick={() => go('/')}>Back to dashboard</button>
            </div>
          {/if}
        {/key}
      </main>
    </div>

    <div class="drawer-side z-40">
      <label for="app-drawer" aria-label="Close navigation" class="drawer-overlay"></label>
      <aside class="flex min-h-full w-72 flex-col border-r border-base-300 bg-base-100">
        <div class="flex items-center gap-3 border-b border-base-300 px-5 py-4">
          <div class="flex h-9 w-9 items-center justify-center rounded-xl bg-primary text-primary-content shadow">
            <Database size={20} />
          </div>
          <div class="min-w-0">
            <div class="truncate leading-tight font-bold">Databasement</div>
            <div class="text-[11px] text-base-content/50">v{app.version || '2.0.0'}</div>
          </div>
        </div>

        <div class="border-b border-base-300 px-4 py-3">
          <div class="mb-1 text-[11px] font-semibold tracking-wide text-base-content/50 uppercase">Organization</div>
          {#if app.memberships.length > 1}
            <select
              class="select select-bordered select-sm w-full"
              value={app.orgId}
              onchange={switchOrg}
              disabled={switchingOrg}
              aria-label="Switch organization"
            >
              {#each app.memberships as membership (membership.organization_id)}
                <option value={membership.organization_id}>{membership.organization_name}</option>
              {/each}
            </select>
          {:else}
            <div class="flex items-center gap-2 text-sm font-medium">
              <Building2 size={15} class="shrink-0 text-base-content/50" />
              <span class="truncate">{app.orgName || 'Organization'}</span>
            </div>
          {/if}
          <div class="mt-1.5 text-xs text-base-content/50">
            Signed in as <span class="font-medium capitalize">{app.role || app.user?.role}</span>
          </div>
        </div>

        <nav class="flex-1 overflow-y-auto px-3 py-4">
          <ul class="menu w-full gap-0.5 p-0">
            {#each navItems as item}
              <li>
                <button
                  type="button"
                  class="rounded-lg {isActive(item.path) ? 'menu-active font-semibold' : ''}"
                  onclick={() => go(item.path)}
                >
                  <item.icon size={18} />
                  <span>{item.label}</span>
                </button>
              </li>
            {/each}
          </ul>
        </nav>

        <div class="border-t border-base-300 p-4">
          <div class="mb-3 flex items-center gap-3">
            <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-base-300 text-xs font-bold">
              {initials(app.user?.name ?? '')}
            </div>
            <div class="min-w-0 flex-1">
              <div class="truncate text-sm font-semibold">{app.user?.name}</div>
              <div class="truncate text-xs text-base-content/50">{app.user?.email}</div>
            </div>
            {#if app.user?.is_super_admin}
              <span class="badge badge-secondary badge-xs" title="Super administrator">SA</span>
            {/if}
          </div>
          <div class="flex gap-2">
            <button type="button" class="btn btn-ghost btn-sm flex-1 justify-start gap-2" onclick={() => app.toggleTheme()}>
              {#if app.theme === 'dark'}
                <Sun size={16} /> Light mode
              {:else}
                <Moon size={16} /> Dark mode
              {/if}
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-sm text-error"
              onclick={() => app.logout()}
              title="Sign out"
              aria-label="Sign out"
            >
              <LogOut size={16} />
            </button>
          </div>
        </div>
      </aside>
    </div>
  </div>
{/if}

<div class="toast toast-end z-[100]">
  {#each app.toasts as toast (toast.id)}
    <button
      type="button"
      class="alert cursor-pointer text-sm shadow-lg {toast.kind === 'error'
        ? 'alert-error'
        : toast.kind === 'info'
          ? 'alert-info'
          : 'alert-success'}"
      onclick={() => app.dismissToast(toast.id)}
    >
      <span>{toast.message}</span>
    </button>
  {/each}
</div>

{#if app.confirm}
  <div class="modal modal-open z-[110]" role="alertdialog" aria-modal="true" aria-label={app.confirm.title}>
    <div class="modal-box max-w-md">
      <h3 class="text-lg font-bold">{app.confirm.title}</h3>
      <p class="py-4 text-sm text-base-content/80">{app.confirm.message}</p>
      <div class="modal-action">
        <button type="button" class="btn btn-ghost btn-sm" onclick={() => app.answerConfirm(false)}>Cancel</button>
        <button
          type="button"
          class="btn btn-sm {app.confirm.danger ? 'btn-error' : 'btn-primary'}"
          onclick={() => app.answerConfirm(true)}
        >
          {app.confirm.confirmLabel}
        </button>
      </div>
    </div>
    <button type="button" class="modal-backdrop" aria-label="Cancel" onclick={() => app.answerConfirm(false)}></button>
  </div>
{/if}
