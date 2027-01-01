import { DatePipe } from '@angular/common';
import { ChangeDetectionStrategy, Component, EventEmitter, Input, Output } from '@angular/core';
import { Connection } from './core';

/** The providers an account is connected to. Each row becomes a block on phones. */
@Component({
  selector: 'sso-connections',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [DatePipe],
  template: `
    <table class="connections" role="table">
      <thead role="rowgroup"><tr role="row">
        <th scope="col" role="columnheader">Provider</th><th scope="col" role="columnheader">Connected</th>
        <th scope="col" role="columnheader">Last used</th><th scope="col" role="columnheader"><span class="screen-reader-only">Disconnect</span></th>
      </tr></thead>
      <tbody role="rowgroup">
        @for (item of connections; track item.providerId) {
          <tr role="row">
            <td role="cell"><span class="label" aria-hidden="true">Provider</span>
              <span><strong>{{ item.name }}</strong> @if (!item.enabled) { <span class="badge">Off</span> }</span></td>
            <td role="cell"><span class="label" aria-hidden="true">Connected</span>
              <span>{{ item.connected ? (item.connected * 1000 | date:'mediumDate') : 'Before this was recorded' }}</span></td>
            <td role="cell"><span class="label" aria-hidden="true">Last used</span>
              <span>{{ item.lastUsed ? (item.lastUsed * 1000 | date:'mediumDate') : 'Not yet' }}</span></td>
            <td role="cell"><button type="button" class="secondary" [attr.aria-label]="'Disconnect ' + item.name" [disabled]="disabled"
              (click)="disconnect.emit(item)">Disconnect</button></td>
          </tr>
        }
      </tbody>
    </table>`
})
export class SsoConnections {
  @Input({ required: true }) connections: Connection[] = [];
  @Input() disabled = false;
  @Output() disconnect = new EventEmitter<Connection>();
}
