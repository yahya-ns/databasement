export class ApiError extends Error {
  status: number;
  errors?: Record<string, string[]>;

  constructor(status: number, message: string, errors?: Record<string, string[]>) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.errors = errors;
  }
}

let unauthorizedHandler: (() => void) | null = null;

/** Registers the callback fired when an authenticated API call returns 401. */
export function onUnauthorized(fn: () => void): void {
  unauthorizedHandler = fn;
}

function firstErrorMessage(data: unknown, fallback: string): string {
  if (data && typeof data === 'object') {
    const record = data as Record<string, unknown>;
    if (record.errors && typeof record.errors === 'object') {
      for (const key of Object.keys(record.errors as Record<string, unknown>)) {
        const list = (record.errors as Record<string, unknown>)[key];
        if (Array.isArray(list) && list.length > 0) {
          return String(list[0]);
        }
      }
    }
    if (typeof record.message === 'string' && record.message.trim() !== '') {
      return record.message;
    }
  }
  return fallback;
}

async function request<T>(method: string, url: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
  };
  const init: RequestInit = {
    method,
    headers,
    credentials: 'same-origin',
  };
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }

  let response: Response;
  try {
    response = await fetch(url, init);
  } catch {
    throw new ApiError(0, 'Network error. Please check your connection and try again.');
  }

  const text = await response.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }

  if (!response.ok) {
    if (response.status === 401 && url !== '/api/v1/auth/state' && unauthorizedHandler) {
      unauthorizedHandler();
    }
    const errors =
      data && typeof data === 'object' && 'errors' in data
        ? ((data as { errors?: Record<string, string[]> }).errors ?? undefined)
        : undefined;
    throw new ApiError(response.status, firstErrorMessage(data, response.statusText || 'Request failed.'), errors);
  }

  return data as T;
}

export const api = {
  get<T>(url: string): Promise<T> {
    return request<T>('GET', url);
  },
  post<T>(url: string, body?: unknown): Promise<T> {
    return request<T>('POST', url, body ?? {});
  },
  put<T>(url: string, body?: unknown): Promise<T> {
    return request<T>('PUT', url, body ?? {});
  },
  del<T>(url: string): Promise<T> {
    return request<T>('DELETE', url);
  },
};
