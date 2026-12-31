import { Injectable, inject } from '@angular/core';
import { Toasts } from './ui';

export type Theme = 'system' | 'light' | 'dark';

export interface Account {
  id: number; username: string; displayName: string; email: string; admin: boolean; disabled: boolean;
  hasPassword: boolean; hasOidc: boolean; hasAvatar: boolean; created: number | null; lastLogin: number | null;
}

export interface Session {
  user: Account | null; expiresAt: number; oidc: boolean; providerName: string; setup: boolean;
  /** A first single sign-on waiting for the password of the account that has its username. */
  connect: { username: string; refusal: string } | null;
  version: string; sourceUrl: string;
}

export class RequestError extends Error {
  constructor(message: string, readonly status: number) { super(message); }
}

export async function api<T>(path: string, method = 'GET', data?: unknown): Promise<T> {
  const upload = data instanceof Blob;
  const response = await fetch('/api' + path, {
    method,
    ...(data === undefined ? {} : upload ? { body: data } : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) })
  }).catch(() => { throw new Error('Could not reach the server. Check your connection and try again.'); });
  if (!response.ok) {
    const body = await response.json().catch(() => ({}));
    throw new RequestError(body.error || 'The request could not be completed.', response.status);
  }
  return response.status === 204 ? undefined as T : response.json();
}

export const nameOf = (user: Account) => user.displayName || user.username;

/** Who is signed in, and what every screen needs to know about them. */
@Injectable({ providedIn: 'root' })
export class Store {
  session?: Session;
  taxRatePpm: number | null = null;
  avatarUrl = '';
  theme: Theme = 'system';
  private readonly systemTheme = window.matchMedia('(prefers-color-scheme: dark)');

  constructor() {
    try {
      const saved = localStorage.getItem('christmas-theme');
      if (saved === 'light' || saved === 'dark') this.theme = saved;
    } catch {}
    this.applyTheme();
  }

  get user() { return this.session?.user ?? null; }
  get darkMode() { return this.theme === 'dark' || (this.theme === 'system' && this.systemTheme.matches); }

  setTheme(theme: Theme) {
    this.theme = theme;
    this.applyTheme();
    try { localStorage.setItem('christmas-theme', theme); } catch {}
  }

  private applyTheme() {
    const root = document.documentElement;
    if (this.theme === 'system') root.removeAttribute('data-theme');
    else root.dataset['theme'] = this.theme;
  }

  async load() {
    const session = await api<Session>('/auth/session');
    this.avatarUrl = session.user?.hasAvatar ? '/api/account/avatar?v=' + Date.now() : '';
    if (session.user) this.taxRatePpm = (await api<{ ratePpm: number | null }>('/account/tax')).ratePpm;
    this.session = session;
  }

  signedOut() {
    this.taxRatePpm = null;
    this.avatarUrl = '';
    if (this.session) this.session = { ...this.session, user: null };
  }
}

/** Runs one request at a time and keeps its progress and error for the template. */
export abstract class Page {
  readonly store = inject(Store);
  protected readonly toasts = inject(Toasts);
  busy = false;
  error = '';
  private running = Promise.resolve();

  act(action: () => Promise<void>): Promise<void> {
    if (this.busy) return Promise.resolve();
    this.error = '';
    this.busy = true;
    return this.running = this.run(action);
  }

  /** For navigation, which cannot be refused because something else is still loading. */
  async afterCurrent(action: () => Promise<void> | void) {
    await this.running;
    await action();
  }

  private async run(action: () => Promise<void>) {
    try {
      await action();
    } catch (error) {
      if (error instanceof RequestError && error.status === 401 && this.store.user) {
        this.store.signedOut();
        this.toasts.show('Your session ended. Sign in again.', true);
      }
      this.error = error instanceof Error ? error.message : 'Something went wrong.';
    } finally {
      this.busy = false;
    }
  }
}
