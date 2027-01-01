import { expect, test } from '@playwright/test';
import { checkScreen, owner } from './people';

test('the first visitor creates the first account', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Create the first account' })).toBeVisible();
  await checkScreen(page);
  await page.getByLabel('Username').fill(owner.username);
  await page.getByLabel('Password').fill(owner.password);
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByRole('heading', { name: /gift list$/ })).toBeVisible();
});
