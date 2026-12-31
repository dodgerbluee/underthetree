import { ChangeDetectionStrategy, Component, ElementRef, EventEmitter, HostListener, Output, ViewChild, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Store, nameOf } from './core';

@Component({
  selector: 'account-menu',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [RouterLink],
  template: `
    @if (store.user; as user) {
    <div class="avatar-menu-container">
      <button #trigger class="avatar-trigger" type="button"
        aria-controls="account-menu-actions" [attr.aria-expanded]="open" (click)="open = !open">
        <span class="avatar-button" aria-hidden="true">
          @if (store.avatarUrl) { <img [src]="store.avatarUrl" alt=""> }
          @else { <span>{{ name(user).charAt(0).toUpperCase() }}</span> }
        </span>
        <span class="username-role" aria-hidden="true">{{ name(user) }}</span>
        <span class="screen-reader-only">{{ name(user) }}, account menu</span>
      </button>
      @if (open) {
        <div class="avatar-menu" id="account-menu-actions">
          <div class="avatar-menu-identity"><strong>{{ name(user) }}</strong><small>{{ user.username }}</small></div>
          <button type="button" class="avatar-menu-item" (click)="store.setTheme(store.darkMode ? 'light' : 'dark')">
            <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              @if (store.darkMode) { <circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5"/> }
              @else { <path d="M20 15a8 8 0 0 1-11-11 9 9 0 1 0 11 11Z"/> }
            </svg>{{ store.darkMode ? 'Light mode' : 'Dark mode' }}
          </button>
          <a class="avatar-menu-item" routerLink="/settings" (click)="open = false">
            <svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 7h9m5 0h2M4 17h2m5 0h9"/><circle cx="15.5" cy="7" r="2.5"/><circle cx="8.5" cy="17" r="2.5"/></svg>Settings
          </a>
          @if (user.admin) {
            <a class="avatar-menu-item" routerLink="/admin" (click)="open = false">
              <svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 22s7-3 7-10V5l-7-3-7 3v7c0 7 7 10 7 10z"/></svg>Admin
            </a>
          }
          <div class="avatar-menu-divider"></div>
          <button type="button" class="avatar-menu-item" (click)="open = false; signOut.emit()">
            <svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M10 17l5-5-5-5m5 5H3m9-8h7a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-7"/></svg>Sign out
          </button>
          @if (store.session; as session) {
            <a class="avatar-menu-version" [href]="session.sourceUrl + '/releases'" target="_blank" rel="noopener">Version {{ session.version }}</a>
          }
        </div>
      }
    </div>
    }`
})
export class AccountMenu {
  readonly store = inject(Store);
  readonly name = nameOf;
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
