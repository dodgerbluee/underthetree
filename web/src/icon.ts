import { ChangeDetectionStrategy, Component, Input } from '@angular/core';

/** Every icon in the app, as the outline of a 24 by 24 drawing. */
const outlines = {
  list: 'M9 5h12M9 12h12M9 19h12M3 5h1M3 12h1M3 19h1',
  chart: 'M4 20V9m6 11V4m6 16v-7m5 7H2',
  checklist: 'M7 3h10a4 4 0 0 1 4 4v10a4 4 0 0 1-4 4H7a4 4 0 0 1-4-4V7a4 4 0 0 1 4-4ZM7 12l3 3 7-7',
  sun: 'M8 12a4 4 0 1 0 8 0a4 4 0 1 0-8 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5',
  moon: 'M20 15a8 8 0 0 1-11-11 9 9 0 1 0 11 11Z',
  settings: 'M4 7h9m5 0h2M4 17h2m5 0h9M13 7a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0M6 17a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0',
  shield: 'M12 22s7-3 7-10V5l-7-3-7 3v7c0 7 7 10 7 10z',
  'sign-out': 'M10 17l5-5-5-5m5 5H3m9-8h7a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-7',
  github: 'M15 22v-4a3.5 3.5 0 0 0-1-2.7c3.3-.4 6.7-1.6 6.7-7.3a5.7 5.7 0 0 0-1.5-4c.1-.4.7-1.8-.2-3.7 0 0-1.3-.4-4.2 1.5a14.6 14.6 0 0 0-7.6 0C4.3-.1 3 .3 3 .3 2.1 2.2 2.7 3.6 2.8 4a5.7 5.7 0 0 0-1.5 4c0 5.7 3.4 6.9 6.7 7.3A3.5 3.5 0 0 0 7 18v4m0-3c-3 .9-4-1.5-5-2',
  tag: 'M20 13 13 20a2 2 0 0 1-2.8 0L3 12.8V4a1 1 0 0 1 1-1h8.8L20 10.2a2 2 0 0 1 0 2.8ZM7.5 7.5h.01',
  eye: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12ZM9 12a3 3 0 1 0 6 0a3 3 0 1 0-6 0',
  'eye-off': 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12ZM9 12a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 3l18 18',
  stocking: 'M9.6 2.4h9.6a1.2 1.2 0 0 1 1.2 1.2v2.4a1.2 1.2 0 0 1-1.2 1.2H9.6a1.2 1.2 0 0 1-1.2-1.2V3.6a1.2 1.2 0 0 1 1.2-1.2ZM9.6 7.2v6H7.2a4.2 4.2 0 0 0 0 8.4h6a6 6 0 0 0 6-6V7.2M7.2 13.2q3.6 3.6 0 8.4m12-7.2q-4.8 0-4.8 6',
  trash: 'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7',
  'chevron-down': 'm6 9 6 6 6-6',
  'chevron-left': 'm15 6-6 6 6 6',
  'chevron-right': 'm9 6 6 6-6 6',
  'arrow-up': 'M12 20V4m-6 6 6-6 6 6',
  'arrow-down': 'M12 4v16m-6-6 6 6 6-6',
  split: 'M4 8h16m-4-4 4 4-4 4M20 16H4m4-4-4 4 4 4',
  share: 'M12 15V3m-4 4 4-4 4 4M5 11H3v10h18V11h-2',
  people: 'M5 8a4 4 0 1 0 8 0a4 4 0 1 0-8 0M2 20v-2q0-4 7-4t7 4v2m0-16a4 4 0 0 1 0 8m3 3q3 1 3 5',
  gift: 'M4 8h16a1 1 0 0 1 1 1v2a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1ZM5 12v9h14v-9M12 21V8C1 9 6-4 12 8c6-12 11 1 0 0Z',
  grip: 'M9 5h.01M15 5h.01M9 12h.01M15 12h.01M9 19h.01M15 19h.01',
  plus: 'M12 5v14M5 12h14',
  close: 'M6 6l12 12M18 6 6 18',
  check: 'M20 6 9 17l-5-5',
  copy: 'M10 8h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2ZM4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2'
};

export type IconName = keyof typeof outlines;

/** Decoration only: the control around it carries the name. */
@Component({
  selector: 'ui-icon',
  changeDetection: ChangeDetectionStrategy.Eager,
  template: `<svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path [attr.d]="outline" [attr.transform]="name === 'github' ? 'translate(1 1) scale(.92)' : null"/></svg>`
})
export class UiIcon {
  @Input({ required: true }) name!: IconName;
  get outline() { return outlines[this.name]; }
}
