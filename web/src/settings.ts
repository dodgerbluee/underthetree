import { DatePipe, TitleCasePipe } from '@angular/common';
import { ChangeDetectionStrategy, Component, OnInit, inject } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router, RouterLink, RouterLinkActive } from '@angular/router';
import { SsoConnections } from './connections';
import { Connection, Page, Theme, api, nameOf } from './core';
import { Crop, drawCrop, wholePicture } from './crop';
import { PictureCrop } from './picture-crop';
import { ModalActions, TrackerModal } from './ui';

const linkResults: Record<string, string> = {
  failed: 'Single sign-on could not be connected. Please try again.',
  used: 'That single sign-on login already belongs to another account here. An administrator can disconnect it in Admin > Users, then you can connect again.'
};

@Component({
  selector: 'settings-page',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [DatePipe, TitleCasePipe, FormsModule, RouterLink, RouterLinkActive, PictureCrop, TrackerModal, ModalActions, SsoConnections],
  templateUrl: './settings.html'
})
export class SettingsPage extends Page implements OnInit {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  readonly tabs = [{ id: 'gifts', label: 'Gifts' }, { id: 'appearance', label: 'Appearance' }, { id: 'account', label: 'Account' },
    { id: 'data', label: 'Your data' }];
  readonly themes: Theme[] = ['light', 'dark', 'system'];
  readonly name = nameOf;
  tab = '';
  modal?: 'profile' | 'avatar' | 'password' | 'connect' | 'disconnect' | 'delete';
  /** Why this account cannot be deleted, empty when it can, or missing while that is unknown. */
  deletion?: { refusal: string };
  /** The provider being connected or disconnected. */
  chosen = { id: 0, identifier: '', name: '' };
  profile = { displayName: '', username: '', email: '', password: '' };
  password = { current: '', next: '', confirm: '' };
  avatar: { name: string; image?: ImageBitmap; crop: Crop } = { name: '', crop: wholePicture };

  ngOnInit() {
    this.route.paramMap.subscribe(params => {
      this.modal = undefined;
      this.error = '';
      this.tab = params.get('tab') ?? '';
      if (!this.tabs.some(tab => tab.id === this.tab)) void this.router.navigate(['/settings', this.tabs[0].id], { replaceUrl: true });
      else if (this.tab === 'data') void this.afterCurrent(() => this.loadDeletion());
    });
    const link = this.route.snapshot.queryParamMap.get('link');
    if (!link) return;
    if (link === 'ok') this.toasts.show('Single sign-on is connected.');
    else this.error = linkResults[link] ?? '';
    void this.router.navigate([], { relativeTo: this.route, replaceUrl: true });
  }

  get user() { return this.store.user; }

  /** Providers to sign in with that this account is not connected to. */
  get connectable() {
    return this.store.session?.providers.filter(provider => !this.user?.connections.some(item => item.providerId === provider.id)) ?? [];
  }

  /** Without a password there is nothing to confirm changes with. */
  get noPassword() {
    return this.user?.admin ? 'Another administrator, or the reset command, can set a password for you.' : 'An administrator can set a password for you.';
  }

  /** Changing how you sign in needs the password; changing your name does not. */
  get profileNeedsPassword() {
    const user = this.user;
    return !!user?.hasPassword && (this.profile.username.trim() !== user.username || this.profile.email.trim() !== user.email);
  }

  open(modal: NonNullable<SettingsPage['modal']>, provider?: Connection | SettingsPage['chosen']) {
    const user = this.user;
    if (!user) return;
    this.error = '';
    if (provider) this.chosen = 'id' in provider ? provider : { id: provider.providerId, identifier: '', name: provider.name };
    this.profile = { displayName: user.displayName, username: user.username, email: user.email, password: '' };
    this.password = { current: '', next: '', confirm: '' };
    this.avatar = { name: '', crop: wholePicture };
    this.modal = modal;
  }

  close() {
    this.avatar.image?.close();
    this.avatar = { name: '', crop: wholePicture };
    this.modal = undefined;
    this.error = '';
  }

  get taxRate() { return this.store.taxRatePpm === null ? '' : String(this.store.taxRatePpm / 10000); }

  saveTax(field: HTMLInputElement) {
    return this.act(async () => {
      const ratePpm = field.value === '' ? null : Math.round(field.valueAsNumber * 10000);
      if (!field.validity.valid) throw new Error('Enter a rate between 0% and 100%, with at most four decimal places.');
      if (ratePpm === this.store.taxRatePpm) return;
      await api('/account/tax', 'PUT', { ratePpm });
      this.store.taxRatePpm = ratePpm;
      this.toasts.show(ratePpm === null ? 'Sales tax removed.' : 'Sales tax saved.');
    });
  }

  resetTax(field: HTMLInputElement) {
    field.value = this.taxRate;
    this.error = '';
  }

  saveProfile() {
    return this.act(async () => {
      await api('/account/profile', 'PUT', this.profile);
      await this.store.load();
      this.close();
    });
  }

  savePassword() {
    return this.act(async () => {
      if (this.password.next !== this.password.confirm) throw new Error('The new passwords do not match.');
      await api('/account/password', 'PUT', { current: this.password.current, password: this.password.next });
      this.close();
      this.toasts.show('Password changed. Your other devices are signed out.');
    });
  }

  chooseAvatar(event: Event) {
    const file = (event.target as HTMLInputElement).files?.[0];
    this.avatar.image?.close();
    this.avatar = { name: '', crop: wholePicture };
    if (!file) return;
    return this.act(async () => {
      if (file.size > 20 * 1024 * 1024) throw new Error('Choose an image under 20 MB.');
      const image = await createImageBitmap(file).catch(() => { throw new Error('Choose a supported image.'); });
      if (this.modal === 'avatar') this.avatar = { name: file.name, image, crop: wholePicture };
      else image.close();
    });
  }

  saveAvatar() {
    const { image, crop } = this.avatar;
    if (!image) return;
    return this.act(async () => {
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 128;
      if (!drawCrop(canvas, image, crop)) throw new Error('Could not prepare the picture.');
      const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, 'image/jpeg', .85));
      if (!blob) throw new Error('Could not prepare the picture.');
      await api('/account/avatar', 'PUT', blob);
      await this.store.load();
      this.close();
    });
  }

  removeAvatar() {
    return this.act(async () => {
      await api('/account/avatar', 'DELETE');
      await this.store.load();
      this.close();
    });
  }

  connect() {
    return this.act(async () => {
      const { url } = await api<{ url: string }>('/auth/oidc/link', 'POST', { provider: this.chosen.identifier, password: this.password.current });
      this.close();
      location.assign(url);
    });
  }

  disconnect() {
    return this.act(async () => {
      await api('/account/sso/' + this.chosen.id, 'DELETE', { password: this.password.current });
      await this.store.load();
      this.close();
    });
  }

  loadDeletion() {
    this.deletion = undefined;
    return this.act(async () => { this.deletion = await api<{ refusal: string }>('/account/deletion'); });
  }

  exportData() {
    return this.act(async () => {
      const data = await api<{ exported: string }>('/account/export');
      const address = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }));
      const link = document.createElement('a');
      link.href = address;
      link.download = `under-the-tree-${data.exported.slice(0, 10)}.json`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(address), 60_000);
    });
  }

  deleteAccount() {
    return this.act(async () => {
      await api('/account', 'DELETE', { password: this.password.current });
      this.close();
      this.store.signedOut();
      this.toasts.show('Your account is deleted.');
    });
  }

  signOut() {
    return this.act(async () => {
      await api('/auth/logout', 'POST');
      this.store.signedOut();
    });
  }
}
