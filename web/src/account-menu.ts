import { ChangeDetectionStrategy, Component, ElementRef, EventEmitter, HostListener, Output, ViewChild, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Store } from './core';
import { UiIcon } from './icon';

@Component({
  selector: 'account-menu',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [RouterLink, UiIcon],
  template: `
    @if (store.user; as user) {
    <div class="avatar-menu-container">
      <button #trigger class="avatar-trigger" type="button"
        aria-controls="account-menu-actions" [attr.aria-expanded]="open" (click)="open = !open">
        <span class="avatar-button" aria-hidden="true">
          @if (store.avatarUrl) { <img [src]="store.avatarUrl" alt=""> }
          @else { <span>{{ user.username.charAt(0).toUpperCase() }}</span> }
        </span>
        <span class="username-role" aria-hidden="true">{{ user.username }}</span>
        <span class="screen-reader-only">{{ user.username }}, account menu</span>
      </button>
      @if (open) {
        <div class="avatar-menu" id="account-menu-actions">
          <strong class="avatar-menu-identity">{{ user.username }}</strong>
          <button type="button" class="avatar-menu-item" (click)="store.setTheme(store.darkMode ? 'light' : 'dark')">
            <ui-icon [name]="store.darkMode ? 'sun' : 'moon'" />{{ store.darkMode ? 'Light mode' : 'Dark mode' }}
          </button>
          <a class="avatar-menu-item" routerLink="/settings" (click)="open = false">
            <ui-icon name="settings" />Settings
          </a>
          @if (user.admin) {
            <a class="avatar-menu-item" routerLink="/admin" (click)="open = false">
              <ui-icon name="shield" />Admin
            </a>
          }
          <div class="avatar-menu-divider"></div>
          <button type="button" class="avatar-menu-item" (click)="open = false; signOut.emit()">
            <ui-icon name="sign-out" />Sign out
          </button>
          @if (store.session; as session) {
            <div class="avatar-menu-release">
              <a class="avatar-menu-item" [href]="session.sourceUrl" target="_blank" rel="noopener noreferrer" aria-label="Under the Tree on GitHub">
                <ui-icon name="github" />GitHub
              </a>
              <a class="avatar-menu-item avatar-menu-version" [href]="session.sourceUrl + '/releases'" target="_blank" rel="noopener noreferrer" [attr.aria-label]="'Version ' + session.version + ', release notes'">
                {{ session.version }}<ui-icon name="tag" />
              </a>
            </div>
          }
        </div>
      }
    </div>
    }`
})
export class AccountMenu {
  readonly store = inject(Store);
  @Output() signOut = new EventEmitter<void>();
  @ViewChild('trigger') trigger?: ElementRef<HTMLButtonElement>;
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  open = false;

  @HostListener('document:click', ['$event'])
  outside(event: MouseEvent) {
    if (this.open && !this.host.nativeElement.contains(event.target as Node)) this.open = false;
  }

  @HostListener('keydown.escape', ['$event'])
  escape(event: Event) {
    if (!this.open) return;
    event.stopPropagation();
    this.open = false;
    this.trigger?.nativeElement.focus();
  }
}
