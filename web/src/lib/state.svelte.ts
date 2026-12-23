import { api } from './api';
import type { Membership, UserView } from './types';
import type { AuthState } from './types';

export type ToastKind = 'success' | 'error' | 'info';

export interface Toast {
  id: number;
  kind: ToastKind;
  message: string;
}

export interface ConfirmRequest {
  title: string;
  message: string;
  confirmLabel: string;
  danger: boolean;
  resolve: (ok: boolean) => void;
}

function initialTheme(): 'light' | 'dark' {
  try {
    const saved = localStorage.getItem('ds-theme');
    if (saved === 'dark' || saved === 'light') {
      return saved;
    }
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  } catch {
    return 'light';
  }
}

class AppState {
  ready = $state(false);
  setupRequired = $state(false);
  user = $state<UserView | null>(null);
  memberships = $state<Membership[]>([]);
  orgId = $state('');
  orgName = $state('');
  abilities = $state<string[]>([]);
  version = $state('');
  toasts = $state<Toast[]>([]);
  confirm = $state<ConfirmRequest | null>(null);
  theme = $state<'light' | 'dark'>(initialTheme());

  private toastSeq = 0;

  get authenticated(): boolean {
    return this.user !== null;
  }

  get role(): string {
    return this.user?.role ?? '';
  }

  can(ability: string): boolean {
    if (!this.user) {
      return false;
    }
    return this.user.is_super_admin || this.abilities.includes(ability);
  }

  apply(state: AuthState): void {
    this.setupRequired = !!state.setup_required;
    this.user = state.user;
    this.memberships = state.memberships ?? [];
    this.orgId = state.current_organization_id ?? '';
    this.orgName = state.current_organization_name ?? '';
    this.abilities = state.abilities ?? [];
    this.version = state.version ?? '';
  }

  reset(): void {
    this.user = null;
    this.memberships = [];
    this.orgId = '';
    this.orgName = '';
    this.abilities = [];
  }

  async bootstrap(): Promise<void> {
    try {
      const state = await api.get<AuthState>('/api/v1/auth/state');
      this.apply(state);
    } catch {
      this.reset();
    } finally {
      this.ready = true;
      this.applyTheme();
    }
  }

  async refresh(): Promise<void> {
    try {
      const state = await api.get<AuthState>('/api/v1/auth/state');
      this.apply(state);
    } catch {
      // Keep the current state on transient errors.
    }
  }

  async logout(): Promise<void> {
    try {
      await api.post('/api/v1/auth/logout');
    } catch {
      // Ignore network errors on logout; the local session is cleared anyway.
    }
    this.reset();
    this.routerNavigate('/login');
  }

  /** Assigned by App.svelte so logout can navigate without a circular import. */
  routerNavigate: (to: string) => void = () => {};

  toast(message: string, kind: ToastKind = 'success'): void {
    const id = ++this.toastSeq;
    this.toasts = [...this.toasts, { id, kind, message }];
    setTimeout(() => this.dismissToast(id), 5000);
  }

  dismissToast(id: number): void {
    this.toasts = this.toasts.filter((t) => t.id !== id);
  }

  notifyError(err: unknown): void {
    const message = err instanceof Error ? err.message : String(err ?? 'Something went wrong.');
    this.toast(message, 'error');
  }

  ask(options: {
    title: string;
    message: string;
    confirmLabel?: string;
    danger?: boolean;
  }): Promise<boolean> {
    return new Promise((resolve) => {
      this.confirm = {
        title: options.title,
        message: options.message,
        confirmLabel: options.confirmLabel ?? 'Confirm',
        danger: options.danger ?? false,
        resolve,
      };
    });
  }

  answerConfirm(ok: boolean): void {
    const pending = this.confirm;
    this.confirm = null;
    pending?.resolve(ok);
  }

  setTheme(theme: 'light' | 'dark'): void {
    this.theme = theme;
    try {
      localStorage.setItem('ds-theme', theme);
    } catch {
      // Ignore storage errors (private mode).
    }
    this.applyTheme();
  }

  toggleTheme(): void {
    this.setTheme(this.theme === 'dark' ? 'light' : 'dark');
  }

  /** Follows the OS preference while the user has not picked a theme. */
  watchSystemTheme(): () => void {
    const media = window.matchMedia?.('(prefers-color-scheme: dark)');
    if (!media) {
      return () => {};
    }
    const onChange = (event: MediaQueryListEvent) => {
      try {
        if (localStorage.getItem('ds-theme')) {
          return;
        }
      } catch {
        // Storage blocked: keep following the system preference.
      }
      this.theme = event.matches ? 'dark' : 'light';
      this.applyTheme();
    };
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }

  applyTheme(): void {
    document.documentElement.setAttribute('data-theme', this.theme === 'dark' ? 'databasement-dark' : 'databasement');
  }
}

export const app = new AppState();
