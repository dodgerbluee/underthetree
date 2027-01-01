import { DatePipe, NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component, OnDestroy, OnInit, inject } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router, RouterLink, RouterLinkActive } from '@angular/router';
import { CallbackAddress } from './callback-address';
import { Account, Page, RequestError, api, nameOf } from './core';
import { ConfirmModal, ModalActions, TrackerModal } from './ui';

interface LoginSettings {
  revision: number; enabled: boolean; autoRegister: boolean;
  name: string; issuer: string; clientId: string; scopes: string; hasSecret: boolean; callbackUrl: string;
}
/** `works` is null when the client ID and secret could not be checked. */
interface ProviderCheck { works: boolean | null; reason: string }
interface LogEntry { time: string; level: string; message: string; detail: string }

@Component({
  selector: 'admin-page',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [DatePipe, NgTemplateOutlet, FormsModule, RouterLink, RouterLinkActive, TrackerModal, ModalActions, ConfirmModal, CallbackAddress],
  templateUrl: './admin.html'
})
export class AdminPage extends Page implements OnInit, OnDestroy {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  readonly tabs = [{ id: 'users', label: 'Users' }, { id: 'sign-in', label: 'Sign-in' }, { id: 'logs', label: 'Logs' }];
  readonly levels = [{ id: 'DEBUG', label: 'Everything' }, { id: 'WARN', label: 'Warnings' }, { id: 'ERROR', label: 'Errors' }];
  readonly name = nameOf;
  tab = '';
  loaded = false;
  users: Account[] = [];
  login?: LoginSettings;
  logs: LogEntry[] = [];
  level = 'DEBUG';
  paused = false;
  entry?: LogEntry;
  editing?: Account;
  form = this.blankUser();
  modal?: 'user' | 'provider';
  confirming?: 'delete' | 'disconnect' | 'remove-provider';
  provider = { name: '', issuer: '', clientId: '', clientSecret: '', scopes: '', current: '', enabled: true, autoRegister: false };
  /** What Test found, shown beside it. */
  tested?: { text: string; bad?: boolean };
  private timer?: ReturnType<typeof setInterval>;

  ngOnInit() {
    if (!this.store.user?.admin) { void this.router.navigate(['/'], { replaceUrl: true }); return; }
    this.route.paramMap.subscribe(params => {
      this.close();
      this.entry = undefined;
      this.tab = params.get('tab') ?? '';
      if (!this.tabs.some(tab => tab.id === this.tab)) void this.router.navigate(['/admin', this.tabs[0].id], { replaceUrl: true });
      else void this.afterCurrent(() => this.load());
    });
    this.timer = setInterval(() => {
      if (this.tab === 'logs' && !this.paused && !this.busy && !this.entry && document.visibilityState === 'visible') void this.refreshLogs().catch(() => {});
    }, 2000);
  }

  ngOnDestroy() { clearInterval(this.timer); }

  load() {
    this.loaded = false;
    return this.act(async () => {
      if (this.tab === 'users') this.users = await api<Account[]>('/admin/users');
      else if (this.tab === 'sign-in') this.login = await api<LoginSettings>('/admin/login');
      else await this.refreshLogs();
      this.loaded = true;
    });
  }

  private async refreshLogs() {
    const level = this.level;
    const logs = await api<LogEntry[]>('/admin/logs?level=' + level);
    if (level === this.level) this.logs = logs;
  }

  setLevel(level: string) { this.level = level; return this.act(() => this.refreshLogs()); }

  private blankUser() { return { displayName: '', username: '', email: '', password: '', current: '', admin: false, disabled: false }; }

  get editingSelf() { return !!this.editing && this.editing.id === this.store.user?.id; }

  /** Making an administrator or setting a password needs your own password. */
  get needsPassword() { return this.form.admin && !this.editing?.admin || !!this.editing && !!this.form.password; }

  /** So does deciding which provider signs people in. */
  get providerNeedsPassword() { return this.providerMoved || this.provider.enabled && !this.login?.enabled; }

  get passwordPurpose() {
    return !this.login?.issuer ? 'add a provider' : this.providerMoved ? 'change where people sign in' : 'turn a provider on';
  }

  get providerMoved() {
    const { login, provider } = this;
    return !!login && (!!provider.clientSecret || provider.issuer.trim() !== login.issuer || provider.clientId.trim() !== login.clientId);
  }

  openUser(user?: Account) {
    this.error = '';
    this.editing = user;
    this.form = user ? { displayName: user.displayName, username: user.username, email: user.email, password: '', current: '', admin: user.admin, disabled: user.disabled } : this.blankUser();
    this.modal = 'user';
  }

  close() { this.modal = undefined; this.confirming = undefined; this.editing = undefined; this.error = ''; this.tested = undefined; }
  cancelConfirm() { this.confirming = undefined; this.error = ''; }

  saveUser() {
    return this.act(async () => {
      const { disabled, ...details } = this.form;
      if (this.editing) await api('/admin/users/' + this.editing.id, 'PUT', { ...details, disabled });
      else await api('/admin/users', 'POST', details);
      const self = this.editingSelf;
      this.users = await api<Account[]>('/admin/users');
      this.close();
      if (self) await this.store.load();
    });
  }

  deleteUser(user: Account) {
    return this.act(async () => {
      await api('/admin/users/' + user.id, 'DELETE', { username: user.username });
      this.users = this.users.filter(item => item.id !== user.id);
      this.close();
    });
  }

  disconnectUser(user: Account) {
    return this.act(async () => {
      await api('/admin/users/' + user.id + '/sso', 'DELETE');
      this.users = await api<Account[]>('/admin/users');
      this.editing = this.users.find(item => item.id === user.id);
      this.confirming = undefined;
    });
  }

  openProvider() {
    const login = this.login;
    if (!login) return;
    this.error = '';
    this.tested = undefined;
    const saved = login.issuer ? login : { name: '', enabled: true, autoRegister: false };
    this.provider = { name: saved.name, issuer: login.issuer, clientId: login.clientId, clientSecret: '', scopes: login.scopes, current: '',
      enabled: saved.enabled, autoRegister: saved.autoRegister };
    this.modal = 'provider';
  }

  private async check(issuer: string, clientId: string, clientSecret = '') {
    const { works, reason } = await api<ProviderCheck>('/admin/login/test', 'POST', { issuer: issuer.trim(), clientId: clientId.trim(), clientSecret });
    return { text: works ? 'It works' : reason, bad: works === false };
  }

  testSaved(login: LoginSettings) {
    return this.act(async () => {
      const { text, bad } = await this.check(login.issuer, login.clientId);
      this.toasts.show(login.name + (text === 'It works' ? ' works' : ': ' + text), bad);
    });
  }

  /** Tests what is in the open form, saved or not. */
  testForm() {
    return this.act(async () => {
      this.tested = { text: 'Testing…' };
      try {
        this.tested = await this.check(this.provider.issuer, this.provider.clientId, this.provider.clientSecret);
      } catch (error) {
        this.tested = undefined;
        if (!(error instanceof Error) || error instanceof RequestError && error.status === 401) throw error;
        this.tested = { text: error.message, bad: true };
      }
    });
  }

  saveProvider(provider = this.provider) {
    return this.act(async () => {
      this.tested = undefined;
      await api('/admin/login', 'PUT', { revision: this.login?.revision, ...provider });
      this.login = await api<LoginSettings>('/admin/login');
      this.close();
      await this.store.load();
    });
  }

  removeProvider() {
    return this.saveProvider({ name: '', issuer: '', clientId: '', clientSecret: '', scopes: '', current: '', enabled: false, autoRegister: false });
  }

  async copy(text: string) {
    try { await navigator.clipboard.writeText(text); this.toasts.show('Callback address copied'); }
    catch { this.toasts.show('Could not copy. Select the address and copy it yourself.', true); }
  }
}
