import { provideZoneChangeDetection } from '@angular/core';
import { bootstrapApplication } from '@angular/platform-browser';
import { Routes, UrlMatchResult, UrlSegment, provideRouter, withRouterConfig } from '@angular/router';
import { AdminPage } from './admin';
import { App } from './app';
import { SettingsPage } from './settings';
import { keepUnsavedEdits } from './ui';
import { Workspace } from './workspace';

// One route for all three gift views, so the chosen year and list survive switching between them.
const workspace = (segments: UrlSegment[]): UrlMatchResult | null =>
  segments.length === 0 || (segments.length === 1 && ['compare', 'checklist'].includes(segments[0].path))
    ? { consumed: segments, posParams: Object.fromEntries(segments.map(segment => ['view', segment])) } : null;

const canDeactivate = [keepUnsavedEdits];
const routes: Routes = [
  { path: 'settings', pathMatch: 'full', redirectTo: 'settings/gifts' },
  { path: 'settings/:tab', component: SettingsPage, canDeactivate },
  { path: 'admin', pathMatch: 'full', redirectTo: 'admin/users' },
  { path: 'admin/:tab', component: AdminPage, canDeactivate },
  { matcher: workspace, component: Workspace, canDeactivate },
  { path: '**', redirectTo: '' }
];

bootstrapApplication(App, {
  providers: [provideZoneChangeDetection(), provideRouter(routes, withRouterConfig({ canceledNavigationResolution: 'computed' }))]
}).catch(error => console.error(error));
