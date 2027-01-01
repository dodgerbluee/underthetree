import { ChangeDetectionStrategy, Component, Input, OnDestroy } from '@angular/core';
import { UiIcon } from './icon';

/** Where the provider sends people back to, with a button to copy it. */
@Component({
  selector: 'callback-address',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [UiIcon],
  template: `
    <span class="callback-label">Callback address</span>
    <code>{{ address }}</code>
    <button type="button" class="primary" aria-label="Copy callback address" (click)="copy()">
      <ui-icon [name]="result === 'copied' ? 'check' : 'copy'" />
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
