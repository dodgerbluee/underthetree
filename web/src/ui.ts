import {
  AfterViewInit, ChangeDetectionStrategy, Component, ElementRef, EventEmitter, HostListener, Injectable, Input,
  OnChanges, OnDestroy, Output, SimpleChanges, ViewChild, inject
} from '@angular/core';
import { CanDeactivateFn } from '@angular/router';
import { UiIcon } from './icon';

@Injectable({ providedIn: 'root' })
export class Toasts {
  readonly items: { id: number; text: string; bad: boolean }[] = [];
  changed = () => {};
  private next = 0;

  show(text: string, bad = false) {
    const id = this.next++;
    this.items.push({ id, text, bad });
    this.changed();
    setTimeout(() => this.dismiss(id), 6000);
  }

  dismiss(id: number) {
    const index = this.items.findIndex(item => item.id === id);
    if (index >= 0) this.items.splice(index, 1);
  }
}

@Component({
  selector: 'toast-list',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [UiIcon],
  template: `
    <div #list class="toasts" popover="manual">
      <div role="status">@for (item of toasts.items; track item.id) { @if (!item.bad) {
        <p class="toast">{{ item.text }}<button type="button" class="toast-close" aria-label="Dismiss message" (click)="toasts.dismiss(item.id)"><ui-icon name="close" /></button></p>
      } }</div>
      <div role="alert">@for (item of toasts.items; track item.id) { @if (item.bad) {
        <p class="toast bad">{{ item.text }}<button type="button" class="toast-close" aria-label="Dismiss message" (click)="toasts.dismiss(item.id)"><ui-icon name="close" /></button></p>
      } }</div>
    </div>`
})
export class ToastList implements AfterViewInit {
  readonly toasts = inject(Toasts);
  @ViewChild('list', { static: true }) list!: ElementRef<HTMLElement>;

  ngAfterViewInit() {
    // A popover opened last sits above any open dialog.
    this.toasts.changed = () => {
      const list = this.list.nativeElement;
      if (list.matches(':popover-open')) list.hidePopover();
      list.showPopover();
    };
  }
}

// Remember what opened a dialog. Safari does not focus buttons on click, so clicks count too.
let opener: HTMLElement | undefined;
const remember = (event: Event) => {
  const control = (event.target as Element | null)?.closest?.<HTMLElement>('button, a, input, select, textarea, [tabindex]');
  if (control) opener = control;
};
document.addEventListener('focusin', remember, true);
document.addEventListener('click', remember, true);

const openModals: TrackerModal[] = [];

/** Asks before leaving a page that has unsaved edits in a dialog. */
export const keepUnsavedEdits: CanDeactivateFn<unknown> = async () => {
  for (const modal of [...openModals].reverse()) {
    if (!await modal.mayClose()) return false;
  }
  return true;
};

@Component({
  selector: 'tracker-modal',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [UiIcon],
  template: `
    <dialog #dialog [class]="'tracker-dialog ' + size" [attr.aria-label]="title" (cancel)="cancelled($event)" (close)="closedByBrowser($event)"
      (keydown.escape)="escape($event)" (pointerdown)="pressed = $event.target" (click)="backdrop($event)">
      <header class="dialog-heading">
        <div><h2>{{ title }}</h2>@if (description) { <p class="muted">{{ description }}</p> }</div>
        <button class="icon-button" type="button" aria-label="Close dialog" [disabled]="busy" (click)="requestClose()"><ui-icon name="close" /></button>
      </header>
      <fieldset #body class="dialog-body" [disabled]="busy">
        @if (error && !actionRows) { <p class="message error dialog-message" role="alert">{{ error }}</p> }
        <ng-content />
      </fieldset>
    </dialog>
    <dialog #discard class="tracker-dialog compact" aria-label="Discard changes?" (cancel)="$event.preventDefault(); reply(false)"
      (close)="discard.open || reply(false)" (keydown.escape)="$event.preventDefault(); reply(false)">
      <header class="dialog-heading"><h2>Discard changes?</h2></header>
      <div class="dialog-body">
        <p>What you entered has not been saved.</p>
        <div class="dialog-actions">
          <button type="button" class="secondary" (click)="reply(false)">Keep editing</button>
          <button type="button" class="danger" (click)="reply(true)">Discard changes</button>
        </div>
      </div>
    </dialog>`
})
export class TrackerModal implements AfterViewInit, OnChanges, OnDestroy {
  @Input({ required: true }) title = '';
  @Input() description = '';
  @Input() size: 'compact' | 'regular' | 'wide' = 'regular';
  @Input() busy = false;
  @Input() error = '';
  /** What the form edits. If it differs from when the dialog opened, closing asks first. */
  @Input() watch?: unknown;
  /** Where focus goes on close, when the control that opened the dialog is gone. */
  @Input() returnTo?: HTMLElement;
  @Output() dismiss = new EventEmitter<void>();
  @ViewChild('dialog', { static: true }) dialog!: ElementRef<HTMLDialogElement>;
  @ViewChild('discard', { static: true }) discard!: ElementRef<HTMLDialogElement>;
  @ViewChild('body', { static: true }) body!: ElementRef<HTMLFieldSetElement>;

  actionRows = 0;
  pressed: EventTarget | null = null;
  private readonly opener = opener;
  private initial = '';
  private answer?: (discard: boolean) => void;
  private alive = true;
  private focused?: HTMLElement;

  ngAfterViewInit() {
    this.initial = JSON.stringify(this.watch) ?? '';
    openModals.push(this);
    this.dialog.nativeElement.showModal();
    const body = this.body.nativeElement;
    (body.querySelector<HTMLElement>('input:not([readonly]), select, textarea') ?? body.querySelector('button'))?.focus();
  }

  ngOnChanges(changes: SimpleChanges) {
    if (!changes['busy'] || changes['busy'].firstChange) return;
    // Disabling the fields drops focus, so put it back when they return.
    const active = document.activeElement;
    if (this.busy) this.focused = active instanceof HTMLElement && this.body.nativeElement.contains(active) ? active : undefined;
    else setTimeout(() => {
      if (this.alive && this.focused?.isConnected && !this.body.nativeElement.contains(document.activeElement)) this.focused.focus();
    });
  }

  ngOnDestroy() {
    this.alive = false;
    openModals.splice(openModals.indexOf(this), 1);
    this.answer?.(false);
    this.discard.nativeElement.close();
    this.dialog.nativeElement.close();
    this.returnFocus();
  }

  private returnFocus(attempts = 60) {
    setTimeout(() => {
      if (document.activeElement && document.activeElement !== document.body) return;
      // A list may redraw its rows after saving, so a row's button is found again by its key.
      const key = this.opener?.dataset['focusKey'];
      const target = [this.opener, key && document.querySelector<HTMLElement>(`[data-focus-key="${key}"]`), this.returnTo]
        .find((item): item is HTMLElement => item instanceof HTMLElement && item.isConnected);
      // Controls stay disabled until the request that closed the dialog has finished.
      if (target && !target.matches(':disabled')) target.focus();
      else if (attempts) this.returnFocus(attempts - 1);
      else document.querySelector('main')?.focus();
    }, 30);
  }

  private get dirty() { return this.watch !== undefined && JSON.stringify(this.watch) !== this.initial; }

  mayClose(): Promise<boolean> {
    if (this.busy) return Promise.resolve(false);
    if (!this.dirty) return Promise.resolve(true);
    this.answer?.(false);
    const answer = new Promise<boolean>(resolve => this.answer = resolve);
    if (!this.discard.nativeElement.open) this.discard.nativeElement.showModal();
    return answer;
  }

  /** The one way out for Close, Cancel, Escape and the backdrop. */
  async requestClose(leave = () => this.dismiss.emit()) {
    if (await this.mayClose() && this.alive) leave();
  }

  reply(discard: boolean) {
    const answer = this.answer;
    this.answer = undefined;
    if (this.discard.nativeElement.open) this.discard.nativeElement.close();
    answer?.(discard);
  }

  cancelled(event: Event) {
    if (event.target !== this.dialog.nativeElement) return;
    event.preventDefault();
    void this.requestClose();
  }

  escape(event: Event) {
    if ((event as KeyboardEvent).isComposing) return;
    const select = (event.target as Element).closest('select');
    if (select && CSS.supports('selector(:open)') && select.matches(':open')) return;
    event.preventDefault();
    event.stopPropagation();
    void this.requestClose();
  }

  // Browsers may close a dialog on a second Back or Escape without asking.
  closedByBrowser(event: Event) {
    if (!this.alive || event.target !== this.dialog.nativeElement) return;
    this.dialog.nativeElement.showModal();
    void this.requestClose();
  }

  backdrop(event: MouseEvent) {
    // Letting go outside after selecting text in a field is not a click on the backdrop.
    if (event.target === this.dialog.nativeElement && this.pressed === event.target) void this.requestClose();
  }

  @HostListener('window:beforeunload', ['$event'])
  unload(event: Event) { if (this.dirty) event.preventDefault(); }
}

/** The bottom row of a dialog: extra buttons, Cancel, then the main action, with any error above. */
@Component({
  selector: 'modal-actions',
  changeDetection: ChangeDetectionStrategy.Eager,
  template: `
    @if (modal.error) { <p class="message error dialog-message" role="alert">{{ modal.error }}</p> }
    <div class="dialog-actions">
      <ng-content select=".extra" />
      <button type="button" class="secondary" (click)="modal.requestClose(leave)">Cancel</button>
      <ng-content />
    </div>`
})
export class ModalActions implements OnDestroy {
  readonly modal = inject(TrackerModal);
  @Input() leave?: () => void;
  constructor() { this.modal.actionRows++; }
  ngOnDestroy() { this.modal.actionRows--; }
}

@Component({
  selector: 'confirm-modal',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [TrackerModal, ModalActions],
  template: `
    <tracker-modal size="compact" [title]="title" [busy]="busy" [error]="error" [returnTo]="returnTo" (dismiss)="dismiss.emit()">
      <div class="confirm-text"><ng-content /></div>
      <modal-actions>
        <button type="button" [class]="danger ? 'danger' : 'primary'" (click)="confirm.emit()">{{ busy ? 'Working…' : action }}</button>
      </modal-actions>
    </tracker-modal>`
})
export class ConfirmModal {
  @Input({ required: true }) title = '';
  @Input({ required: true }) action = '';
  @Input() danger = true;
  @Input() busy = false;
  @Input() error = '';
  @Input() returnTo?: HTMLElement;
  @Output() confirm = new EventEmitter<void>();
  @Output() dismiss = new EventEmitter<void>();
}
