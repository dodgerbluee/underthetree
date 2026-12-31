import { ChangeDetectionStrategy, Component, OnInit } from '@angular/core';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { AccountMenu } from './account-menu';
import { Page, RequestError, api } from './core';
import { ToastList } from './ui';

@Component({
  selector: 'gift-tracker',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [RouterLink, RouterLinkActive, RouterOutlet, AccountMenu, ToastList],
  templateUrl: './app.html'
})
export class App extends Page implements OnInit {
  async ngOnInit() {
    await this.act(() => this.store.load());
    const params = new URLSearchParams(location.search);
    const signin = params.get('signin');
    if (!signin) return;
    this.error = signin === 'disabled' ? 'This account is disabled. Ask an administrator.' : 'Single sign-on failed. Please try again.';
    params.delete('signin');
    history.replaceState(history.state, '', location.pathname + (params.size ? '?' + params : ''));
  }

  login(username: string, password: string) {
    return this.act(async () => {
      await api('/auth/login', 'POST', { username: username.trim(), password });
      await this.store.load();
    });
  }

  setup(username: string, password: string) {
    return this.act(async () => {
      try {
        await api('/auth/setup', 'POST', { username, password });
      } catch (error) {
        if (error instanceof RequestError && error.status === 409) await this.store.load();
        throw error;
      }
      await this.store.load();
    });
  }

  signOut() {
    return this.act(async () => {
      await api('/auth/logout', 'POST');
      this.store.signedOut();
    });
  }
}
