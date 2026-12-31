import { DatePipe, DecimalPipe, TitleCasePipe } from '@angular/common';
import { ChangeDetectionStrategy, Component, OnInit, inject } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router, RouterLink, RouterLinkActive } from '@angular/router';
import { Page, Theme, api, nameOf } from './core';
import { ModalActions, TrackerModal } from './ui';

const linkResults: Record<string, string> = {
  failed: 'Single sign-on could not be connected. Please try again.',
  used: 'That single sign-on login already belongs to another account here. An administrator can disconnect it in Admin > Users, then you can connect again.'
};

@Component({
  selector: 'settings-page',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [DatePipe, DecimalPipe, TitleCasePipe, FormsModule, RouterLink, RouterLinkActive, TrackerModal, ModalActions],
  templateUrl: './settings.html'
})
export class SettingsPage extends Page implements OnInit {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  readonly tabs = [{ id: 'gifts', label: 'Gifts' }, { id: 'appearance', label: 'Appearance' }, { id: 'account', label: 'Account' }];
  readonly themes: Theme[] = ['light', 'dark', 'system'];
  readonly name = nameOf;
  tab = '';
  modal?: 'tax' | 'profile' | 'avatar' | 'password' | 'connect' | 'disconnect';
  tax: { rate: number | null } = { rate: null };
  profile = { displayName: '', username: '', email: '', password: '' };
  password = { current: '', next: '', confirm: '' };
  avatar: { file?: File; name: string } = { name: '' };

  ngOnInit() {
    this.route.paramMap.subscribe(params => {
      this.modal = undefined;
      this.error = '';
      this.tab = params.get('tab') ?? '';
      if (!this.tabs.some(tab => tab.id === this.tab)) void this.router.navigate(['/settings', this.tabs[0].id], { replaceUrl: true });
    });
    const link = this.route.snapshot.queryParamMap.get('link');
    if (!link) return;
    if (link === 'ok') this.toasts.show('Single sign-on is connected.');
    else this.error = linkResults[link] ?? '';
    void this.router.navigate([], { relativeTo: this.route, replaceUrl: true });
  }

  get user() { return this.store.user; }

  /** Without a password there is nothing to confirm changes with. */
  get noPassword() {
    return this.user?.admin ? 'Another administrator, or the reset command, can set a password for you.' : 'An administrator can set a password for you.';
  }

  /** Changing how you sign in needs the password; changing your name does not. */
  get profileNeedsPassword() {
    const user = this.user;
    return !!user?.hasPassword && (this.profile.username.trim() !== user.username || this.profile.email.trim() !== user.email);
  }

  open(modal: NonNullable<SettingsPage['modal']>) {
    const user = this.user;
    if (!user) return;
    this.error = '';
    this.tax = { rate: this.store.taxRatePpm === null ? null : this.store.taxRatePpm / 10000 };
    this.profile = { displayName: user.displayName, username: user.username, email: user.email, password: '' };
    this.password = { current: '', next: '', confirm: '' };
    this.avatar = { name: '' };
    this.modal = modal;
  }

  close() { this.modal = undefined; this.error = ''; }

  saveTax() {
    return this.act(async () => {
      const { rate } = this.tax;
      const ratePpm = rate === null ? null : Math.round(rate * 10000);
      if (ratePpm !== null && (ratePpm < 0 || ratePpm > 1000000)) throw new Error('Enter a rate between 0% and 100%.');
      await api('/account/tax', 'PUT', { ratePpm });
      this.store.taxRatePpm = ratePpm;
      this.close();
    });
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
    this.avatar = { file, name: file?.name ?? '' };
  }

  saveAvatar() {
    const file = this.avatar.file;
    if (!file) return;
    return this.act(async () => {
      if (file.size > 8 * 1024 * 1024) throw new Error('Choose an image under 8 MB.');
      const image = await createImageBitmap(file).catch(() => { throw new Error('Choose a supported image.'); });
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 128;
      const context = canvas.getContext('2d');
      if (!context) { image.close(); throw new Error('Could not prepare the picture.'); }
      const size = Math.min(image.width, image.height);
      context.fillStyle = '#fff';
      context.fillRect(0, 0, 128, 128);
      context.drawImage(image, (image.width - size) / 2, (image.height - size) / 2, size, size, 0, 0, 128, 128);
      image.close();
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
      const { url } = await api<{ url: string }>('/auth/oidc/link', 'POST', { password: this.password.current });
      this.close();
      location.assign(url);
    });
  }

  disconnect() {
    return this.act(async () => {
      await api('/account/sso', 'DELETE', { password: this.password.current });
      await this.store.load();
      this.close();
    });
  }

  signOut() {
    return this.act(async () => {
      await api('/auth/logout', 'POST');
      this.store.signedOut();
    });
  }
}
