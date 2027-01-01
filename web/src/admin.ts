import { DatePipe, NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component, OnDestroy, OnInit, inject } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router, RouterLink, RouterLinkActive } from '@angular/router';
import { CallbackAddress } from './callback-address';
import { SsoConnections } from './connections';
import { Account, Connection, Page, RequestError, api, nameOf } from './core';
import { ConfirmModal, ModalActions, TrackerModal } from './ui';

interface Provider {
  id: number; revision: number; enabled: boolean; autoRegister: boolean;
  name: string; issuer: string; clientId: string; scopes: string; hasSecret: boolean;
  /** How many people are connected, and how many of them have no other way to sign in. */
  people: number; stranded: number;
}
interface LoginSettings { callbackUrl: string; providers: Provider[] }
/** `works` is null when the client ID and secret could not be checked. */
interface ProviderCheck { works: boolean | null; reason: string }
interface LogEntry { time: string; level: string; message: string; detail: string }

@Component({
  selector: 'admin-page',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [DatePipe, NgTemplateOutlet, FormsModule, RouterLink, RouterLinkActive, TrackerModal, ModalActions, ConfirmModal, CallbackAddress, SsoConnections],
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
  /** The provider being edited or removed, or nothing while adding one. */
  chosen?: Provider;
  /** The connection being removed from the person being edited. */
  connection?: Connection;
  provider = { name: '', issuer: '', clientId: '', clientSecret: '', scopes: '', current: '', enabled: true, autoRegister: false };
  /** What Test found, shown beside it. */
  tested?: { text: string; bad?: boolean; good?: boolean };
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
      else if (this.tab === 'sign-in') this.login = await api<LoginSettings>('/admin/providers');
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
  get providerNeedsPassword() { return this.providerMoved || this.provider.enabled && !this.chosen?.enabled; }

  get passwordPurpose() {
    return !this.chosen ? 'add a provider' : this.providerMoved ? 'change where people sign in' : 'turn a provider on';
  }

  get providerMoved() {
    const { chosen, provider } = this;
    return !chosen || !!provider.clientSecret || provider.issuer.trim() !== chosen.issuer || provider.clientId.trim() !== chosen.clientId;
  }

  /** The providers that give new people an account, as words. */
  get joinWith() {
    const names = (this.login?.providers ?? []).filter(item => item.enabled && item.autoRegister).map(item => item.name);
    return names.length < 2 ? names.join() : names.slice(0, -1).join(', ') + ' or ' + names.at(-1);
  }

  openUser(user?: Account) {
    this.error = '';
    this.editing = user;
    this.form = user ? { displayName: user.displayName, username: user.username, email: user.email, password: '', current: '', admin: user.admin, disabled: user.disabled } : this.blankUser();
    this.modal = 'user';
  }

  close() { this.modal = undefined; this.confirming = undefined; this.editing = undefined; this.chosen = undefined; this.error = ''; this.tested = undefined; }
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

  askToDisconnect(connection: Connection) { this.error = ''; this.connection = connection; this.confirming = 'disconnect'; }

  disconnectUser(user: Account, connection: Connection) {
    return this.act(async () => {
      await api('/admin/users/' + user.id + '/sso/' + connection.providerId, 'DELETE');
      this.users = await api<Account[]>('/admin/users');
      this.editing = this.users.find(item => item.id === user.id);
      this.confirming = undefined;
    });
  }

  openProvider(item?: Provider) {
    this.error = '';
    this.tested = undefined;
    this.chosen = item;
    const { name, issuer, clientId, scopes, enabled, autoRegister } = item
      ?? { name: '', issuer: '', clientId: '', scopes: 'openid,profile,email', enabled: true, autoRegister: false };
    this.provider = { name, issuer, clientId, clientSecret: '', scopes, current: '', enabled, autoRegister };
    this.modal = 'provider';
  }

  private async check(provider = 0, issuer: string, clientId: string, clientSecret = '') {
    const { works, reason } = await api<ProviderCheck>('/admin/providers/test', 'POST', { provider, issuer: issuer.trim(), clientId: clientId.trim(), clientSecret });
    return { text: works ? 'It works' : reason, bad: works === false, good: works === true };
  }

  testSaved(item: Provider) {
    return this.act(async () => {
      const { text, bad, good } = await this.check(item.id, item.issuer, item.clientId);
      this.toasts.show(item.name + (good ? ' works' : ': ' + text), bad);
    });
  }

  /** Tests what is in the open form, saved or not. */
  testForm() {
    return this.act(async () => {
      this.tested = { text: 'Testing…' };
      try {
        this.tested = await this.check(this.chosen?.id, this.provider.issuer, this.provider.clientId, this.provider.clientSecret);
      } catch (error) {
        this.tested = undefined;
        if (!(error instanceof Error) || error instanceof RequestError && error.status === 401) throw error;
        this.tested = { text: error.message, bad: true };
      }
    });
  }

  saveProvider() {
    return this.act(async () => {
      this.tested = undefined;
      const { chosen } = this;
      if (chosen) await api('/admin/providers/' + chosen.id, 'PUT', { revision: chosen.revision, ...this.provider });
      else await api('/admin/providers', 'POST', this.provider);
      await this.providersChanged();
    });
  }

  private async providersChanged() {
    this.login = await api<LoginSettings>('/admin/providers');
    this.close();
    await this.store.load();
  }

  /** Counts who is connected again first, because the question says so. */
  askToRemove(item: Provider) {
    return this.act(async () => {
      this.login = await api<LoginSettings>('/admin/providers');
      this.chosen = this.login.providers.find(other => other.id === item.id);
      if (this.chosen) this.confirming = 'remove-provider';
    });
  }

  removalText({ people, stranded }: Provider) {
    if (!people) return 'Nobody is connected to it. To pause it, turn it off in Edit.';
    return (people === 1 ? '1 person is connected. Their connection is deleted, and they sign in' : people + ' people are connected. Their connections are deleted, and they sign in')
      + ' with their password or another provider. Their accounts stay. To pause it, turn it off in Edit.'
      + (stranded ? ` ${stranded} of them ${stranded === 1 ? 'has' : 'have'} no other way to sign in. Set a password for them in Users first.` : '');
  }

  removeProvider(item: Provider) {
    return this.act(async () => {
      await api('/admin/providers/' + item.id, 'DELETE');
      await this.providersChanged();
    });
  }

  async copy(text: string) {
    try { await navigator.clipboard.writeText(text); this.toasts.show('Callback address copied'); }
    catch { this.toasts.show('Could not copy. Select the address and copy it yourself.', true); }
  }
}
