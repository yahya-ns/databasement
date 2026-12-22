export interface NavigateOptions {
  replace?: boolean;
}

class Router {
  path = $state(typeof window !== 'undefined' ? window.location.pathname : '/');

  start(): void {
    window.addEventListener('popstate', () => {
      this.path = window.location.pathname;
    });
  }

  navigate(to: string, opts: NavigateOptions = {}): void {
    if (to === this.path) {
      return;
    }
    try {
      if (opts.replace) {
        window.history.replaceState(null, '', to);
      } else {
        window.history.pushState(null, '', to);
      }
    } catch {
      // Ignore history failures (e.g. sandboxed iframes).
    }
    this.path = to;
    try {
      window.scrollTo({ top: 0 });
    } catch {
      // Ignore scroll errors.
    }
  }
}

export const router = new Router();

export function navigate(to: string, opts: NavigateOptions = {}): void {
  router.navigate(to, opts);
}

/** Matches a path pattern such as `/servers/:id/edit` against a pathname. */
export function matchRoute(pattern: string, path: string): Record<string, string> | null {
  const patternSegments = pattern.split('/').filter(Boolean);
  const pathSegments = path.split('/').filter(Boolean);
  if (patternSegments.length !== pathSegments.length) {
    return null;
  }
  const params: Record<string, string> = {};
  for (let i = 0; i < patternSegments.length; i++) {
    const p = patternSegments[i];
    const value = pathSegments[i];
    if (p.startsWith(':')) {
      try {
        params[p.slice(1)] = decodeURIComponent(value);
      } catch {
        params[p.slice(1)] = value;
      }
    } else if (p !== value) {
      return null;
    }
  }
  return params;
}
