<script lang="ts">
  import { onMount } from 'svelte';
  import {
    Building2,
    CalendarClock,
    Camera,
    CircleAlert,
    CircleCheck,
    Cog,
    Cpu,
    Database,
    HardDrive,
    History,
    Info,
    LayoutDashboard,
    ListChecks,
    LogOut,
    Menu,
    Moon,
    Settings,
    ShieldCheck,
    Sun,
    Users,
    X,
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

  const navGroups = [
    {
      label: 'Operations',
      items: [
        { label: 'Dashboard', path: '/', icon: LayoutDashboard },
        { label: 'Database servers', path: '/servers', icon: Database },
        { label: 'Snapshots', path: '/snapshots', icon: Camera },
        { label: 'Restores', path: '/restores', icon: History },
        { label: 'Jobs', path: '/jobs', icon: ListChecks },
      ],
    },
    {
      label: 'Storage and automation',
      items: [
        { label: 'Volumes', path: '/volumes', icon: HardDrive },
        { label: 'Schedules', path: '/schedules', icon: CalendarClock },
        { label: 'Agents', path: '/agents', icon: Cpu },
      ],
    },
    {
      label: 'Administration',
      items: [
        { label: 'Users', path: '/users', icon: Users },
        { label: 'Configuration', path: '/configuration', icon: Cog },
        { label: 'Settings', path: '/settings', icon: Settings },
      ],
    },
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
    const stopThemeWatch = app.watchSystemTheme();
    router.start();
    app.routerNavigate = (to: string) => navigate(to, { replace: true });
    onUnauthorized(() => {
      app.reset();
      navigate('/login', { replace: true });
    });
    void app.bootstrap();
    return stopThemeWatch;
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
    <p class="text-sm text-base-content/60">Starting Databasement...</p>
  </div>
{:else if !app.authenticated || router.path === '/verify-email'}
  <Login />
{:else}
  <div class="drawer lg:drawer-open">
    <input id="app-drawer" type="checkbox" class="drawer-toggle" bind:checked={drawerOpen} />

    <div class="drawer-content flex min-h-screen flex-col bg-base-200">
      <header class="sticky top-0 z-30 flex items-center gap-2 border-b border-base-300 bg-base-100/95 px-4 py-2.5 backdrop-blur lg:hidden">
        <label for="app-drawer" class="btn btn-square btn-ghost btn-sm" aria-label="Open navigation">
          <Menu size={20} />
        </label>
        <span class="flex flex-1 items-center gap-2 font-bold tracking-tight">
          <span class="flex h-7 w-7 items-center justify-center rounded-lg bg-primary text-primary-content">
            <Database size={16} />
          </span>
          Databasement
        </span>
        <button
          type="button"
          class="btn btn-square btn-ghost btn-sm"
          onclick={() => app.toggleTheme()}
          aria-label={app.theme === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
          title={app.theme === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
        >
          {#if app.theme === 'dark'}<Sun size={18} />{:else}<Moon size={18} />{/if}
        </button>
      </header>

      <main class="mx-auto w-full max-w-[1440px] flex-1 p-4 md:p-6 lg:p-8">
        <div>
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
        </div>
      </main>
    </div>

    <div class="drawer-side z-40">
      <label for="app-drawer" aria-label="Close navigation" class="drawer-overlay"></label>
      <aside class="flex min-h-full w-72 flex-col border-r border-base-300 bg-base-100">
        <div class="flex items-center gap-3 px-5 pt-5 pb-4">
          <div class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-primary text-primary-content shadow-sm">
            <Database size={21} />
          </div>
          <div class="min-w-0">
            <div class="truncate text-[1.05rem] leading-tight font-bold tracking-tight">Databasement</div>
            <div class="mt-0.5 text-xs font-medium text-base-content/50 tabular-nums">Version {app.version || '2.0.0'}</div>
          </div>
        </div>

        <div class="px-4 pb-4">
          <div class="rounded-xl border border-base-300/70 bg-base-200/60 p-3">
            <div class="eyebrow-label mb-1.5">Organization</div>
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
              <div class="flex items-center gap-2 text-sm font-semibold">
                <Building2 size={15} class="shrink-0 text-base-content/45" />
                <span class="truncate">{app.orgName || 'Organization'}</span>
              </div>
            {/if}
            <div class="mt-1.5 text-xs text-base-content/55">
              Signed in as <span class="font-semibold text-base-content/75 capitalize">{app.role || app.user?.role}</span>
            </div>
          </div>
        </div>

        <nav class="flex-1 overflow-y-auto px-3 pb-4" aria-label="Main navigation">
          {#each navGroups as group (group.label)}
            <div class="mb-1">
              <div class="eyebrow-label px-3 pt-3 pb-1.5">{group.label}</div>
              <ul class="menu w-full gap-0.5 p-0">
                {#each group.items as item (item.path)}
                  <li>
                    <button
                      type="button"
                      class="group relative w-full gap-2.5 px-3 py-2 text-sm {isActive(item.path)
                        ? 'bg-primary/10 font-semibold text-primary hover:bg-primary/15'
                        : 'font-medium text-base-content/75 hover:bg-base-200 hover:text-base-content'}"
                      aria-current={isActive(item.path) ? 'page' : undefined}
                      onclick={() => go(item.path)}
                    >
                      {#if isActive(item.path)}
                        <span class="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-primary" aria-hidden="true"></span>
                      {/if}
                      <item.icon size={18} class={isActive(item.path) ? '' : 'text-base-content/55 group-hover:text-base-content/75'} />
                      <span>{item.label}</span>
                    </button>
                  </li>
                {/each}
              </ul>
            </div>
          {/each}
        </nav>

        <div class="border-t border-base-300 p-4">
          <div class="mb-3 flex items-center gap-3">
            <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-primary/12 text-xs font-bold text-primary">
              {initials(app.user?.name ?? '')}
            </div>
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-1.5">
                <div class="truncate text-sm font-semibold">{app.user?.name}</div>
                {#if app.user?.is_super_admin}
                  <ShieldCheck size={14} class="shrink-0 text-accent" aria-label="Super administrator" />
                {/if}
              </div>
              <div class="truncate text-xs text-base-content/50">{app.user?.email}</div>
            </div>
          </div>
          <div class="flex gap-1.5">
            <button
              type="button"
              class="btn btn-ghost btn-sm flex-1 justify-start gap-2 text-base-content/70"
              onclick={() => app.toggleTheme()}
              aria-label={app.theme === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
            >
              {#if app.theme === 'dark'}
                <Sun size={16} /> Light mode
              {:else}
                <Moon size={16} /> Dark mode
              {/if}
            </button>
            <button
              type="button"
              class="btn btn-ghost btn-sm btn-square text-base-content/60 hover:text-error"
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

<div class="toast toast-end z-[100] gap-2" aria-live="polite">
  {#each app.toasts as toast (toast.id)}
    <div
      class="alert max-w-sm items-start gap-2.5 py-3 pr-2 text-sm shadow-lg {toast.kind === 'error'
        ? 'alert-error'
        : toast.kind === 'info'
          ? 'alert-info'
          : 'alert-success'}"
      role="status"
    >
      {#if toast.kind === 'error'}
        <CircleAlert size={17} class="mt-0.5 shrink-0" />
      {:else if toast.kind === 'info'}
        <Info size={17} class="mt-0.5 shrink-0" />
      {:else}
        <CircleCheck size={17} class="mt-0.5 shrink-0" />
      {/if}
      <span class="min-w-0 flex-1 break-words">{toast.message}</span>
      <button
        type="button"
        class="btn btn-ghost btn-xs btn-square shrink-0"
        onclick={() => app.dismissToast(toast.id)}
        aria-label="Dismiss notification"
      >
        <X size={14} />
      </button>
    </div>
  {/each}
</div>

{#if app.confirm}
  <div class="modal modal-open z-[110]" role="alertdialog" aria-modal="true" aria-label={app.confirm.title}>
    <div class="modal-box max-w-md p-6">
      <h3 class="text-lg font-bold tracking-tight">{app.confirm.title}</h3>
      <p class="py-3 text-sm leading-relaxed text-base-content/75">{app.confirm.message}</p>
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
