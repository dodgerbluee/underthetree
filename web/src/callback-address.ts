import { ChangeDetectionStrategy, Component, Input, OnDestroy } from '@angular/core';

/** Where the provider sends people back to, with a button to copy it. */
@Component({
  selector: 'callback-address',
  changeDetection: ChangeDetectionStrategy.Eager,
  template: `
    <span class="callback-label">Callback address</span>
    <code>{{ address }}</code>
    <button type="button" class="primary" aria-label="Copy callback address" (click)="copy()">
      <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
        @if (result === 'copied') { <path d="M20 6 9 17l-5-5"/> }
        @else { <rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/> }
      </svg>
      {{ result === 'copied' ? 'Copied' : 'Copy' }}
    </button>
    <span role="status" [class]="result === 'failed' ? 'callback-failed' : 'screen-reader-only'">{{
      result === 'copied' ? 'Callback address copied' : result === 'failed' ? 'Could not copy. Select the address and copy it yourself.' : '' }}</span>`
})
export class CallbackAddress implements OnDestroy {
  @Input({ required: true }) address = '';
  result?: 'copied' | 'failed';
  private timer?: ReturnType<typeof setTimeout>;

  async copy() {
    clearTimeout(this.timer);
    try {
      await navigator.clipboard.writeText(this.address);
      this.result = 'copied';
      this.timer = setTimeout(() => this.result = undefined, 2000);
    } catch {
      // The clipboard only works over HTTPS.
      this.result = 'failed';
    }
  }

  ngOnDestroy() { clearTimeout(this.timer); }
}
