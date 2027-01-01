import AxeBuilder from '@axe-core/playwright';
import { Page, expect } from '@playwright/test';

export const owner = { username: 'robin', password: 'robins-password' };

export async function signIn(page: Page, { username, password }: typeof owner) {
  await page.goto('/');
  await page.getByLabel('Username').fill(username);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByRole('button', { name: `${username}, account menu` })).toBeVisible();
}

/** Checks what is on screen in light and in dark, and that a phone never scrolls sideways. */
export async function checkScreen(page: Page) {
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    const { violations } = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze();
    expect(violations.map(({ id, nodes }) => ({ id, colorScheme, where: nodes.map(node => node.target.join(' ') + ': ' + node.failureSummary) }))).toEqual([]);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0);
}
