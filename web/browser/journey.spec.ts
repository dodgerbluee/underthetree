import { readFile } from 'node:fs/promises';
import { Page, expect, test } from '@playwright/test';
import { checkScreen, owner, signIn } from './people';

// Each size has its own person, who starts with nothing.
const password = 'a-long-password';
const personFor = (project: string) => ({ username: 'sam-' + project, password });

test.describe.configure({ mode: 'serial' });

// Sign-ins are limited by address, so each test comes from one of its own.
let address = 0;
test.beforeEach(({ context }, { project }) => context.setExtraHTTPHeaders({ 'X-Forwarded-For': `${project.name === 'phone' ? '192.0.2' : '198.51.100'}.${++address}` }));

async function open(page: Page, item: 'Settings' | 'Admin') {
  await page.getByRole('button', { name: /account menu/ }).click();
  await page.getByRole('link', { name: item, exact: true }).click();
}

test('an administrator adds a person', async ({ page }, { project }) => {
  await page.goto('/');
  await checkScreen(page);
  await signIn(page, owner);
  await page.getByRole('button', { name: /account menu/ }).click();
  await checkScreen(page);
  await page.getByRole('link', { name: 'Admin', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Users' })).toBeVisible();
  await checkScreen(page);
  await page.getByRole('button', { name: 'Add user' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add user' });
  await dialog.getByLabel('Username').fill(personFor(project.name).username);
  await dialog.getByLabel('Password').fill(password);
  await checkScreen(page);
  await dialog.getByRole('button', { name: 'Add user' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText(personFor(project.name).username).first()).toBeVisible();
  for (const tab of ['Sign-in', 'Logs']) {
    await page.getByRole('link', { name: tab }).click();
    await expect(page.getByRole('heading', { name: tab === 'Logs' ? 'Logs' : 'Single sign-on' })).toBeVisible();
    await checkScreen(page);
  }
});

test('an administrator keeps several sign-in providers', async ({ page }, { project }) => {
  await signIn(page, owner);
  await page.goto('/admin/sign-in');
  const names = ['Home', 'Work'].map(name => `${name} ${project.name}`);
  for (const name of names) {
    await page.getByRole('button', { name: 'Add provider' }).click();
    const dialog = page.getByRole('dialog', { name: 'Add provider' });
    await dialog.getByRole('textbox', { name: 'Address' }).fill('https://id.example.com/');
    await dialog.getByLabel('Client ID').fill('gifts');
    await dialog.getByLabel('Client secret').fill('made-up-secret');
    await dialog.getByLabel('Name on the button').fill(name);
    await dialog.getByLabel('Your current password').fill(owner.password);
    // Nothing answers at that address, so it can only be saved while it is off.
    await dialog.getByRole('switch', { name: 'On', exact: true }).uncheck();
    await dialog.getByRole('button', { name: 'Add provider' }).click();
    await expect(dialog).toBeHidden();
  }
  await expect(page.getByRole('button', { name: `Edit ${names[1]}` })).toBeVisible();
  await checkScreen(page);
  await page.getByRole('button', { name: `Edit ${names[1]}` }).click();
  const edit = page.getByRole('dialog', { name: `Edit ${names[1]}` });
  await edit.getByLabel('Name on the button').fill(names[0]);
  await page.route('**/admin/providers/test', (route) => route.fulfill({ json: { works: true, reason: '' } }));
  await edit.getByRole('button', { name: 'Test', exact: true }).click();
  await expect(edit.locator('.badge.good')).toHaveText('It works');
  await edit.getByRole('button', { name: 'Save provider' }).click();
  await expect(edit.getByRole('alert')).toContainText('already has that name');
  await edit.getByRole('button', { name: 'Cancel' }).click();
  await page.getByRole('dialog', { name: 'Discard changes?' }).getByRole('button', { name: 'Discard changes' }).click();
  for (const name of names) {
    await page.getByRole('button', { name: `Remove ${name}` }).click();
    const question = page.getByRole('dialog', { name: `Remove ${name}?` });
    await expect(question).toContainText('Nobody is connected to it. To pause it, turn it off in Edit.');
    await checkScreen(page);
    await question.getByRole('button', { name: 'Remove provider' }).click();
    await expect(page.getByRole('button', { name: `Edit ${name}` })).toBeHidden();
  }
});

test('a person plans their gifts', async ({ page }, { project }) => {
  await signIn(page, personFor(project.name));
  await page.getByRole('button', { name: 'Add group' }).click();
  await page.getByLabel('Group name').fill('Family');
  await page.getByRole('dialog').getByRole('button', { name: 'Add group' }).click();
  await expect(page.getByRole('button', { name: /^Family/ })).toBeVisible();

  const dialog = page.getByRole('dialog', { name: 'Add gift' });
  for (const [recipient, gift, price] of [['Alex', 'Wooden train', '45.99'], ['Alex', 'Puzzle', '15'], ['Billie', 'Scarf', '25']]) {
    await page.getByRole('button', { name: /Add gift$/ }).click();
    const people = dialog.locator('#gift-recipient-1');
    const known = (await people.locator('option').allTextContents()).map(name => name.trim());
    await people.selectOption(known.includes(recipient) ? recipient : '+ New recipient');
    if (!known.includes(recipient)) await dialog.getByLabel('New recipient name').fill(recipient);
    await dialog.getByLabel('Gift', { exact: true }).fill(gift);
    await dialog.getByLabel('Price').fill(price);
    if (gift === 'Scarf') await checkScreen(page);
    await dialog.getByRole('button', { name: 'Save gift' }).click();
    await expect(dialog).toBeHidden();
  }
  await page.getByRole('button', { name: 'Scarf', exact: true }).click();
  await page.getByRole('dialog', { name: 'Edit gift' }).getByLabel('Status').selectOption('Purchased');
  await page.getByRole('button', { name: 'Save gift' }).click();
  await expect(page.locator('tr', { hasText: 'Scarf' })).toContainText('Purchased');
  await checkScreen(page);

  await page.getByRole('button', { name: /^Family/ }).click();
  await page.getByRole('button', { name: 'Gift history' }).click();
  await expect(page.getByRole('dialog', { name: 'Gift history' }).getByRole('listitem')).toHaveCount(4);
  await checkScreen(page);
  await page.keyboard.press('Escape');

  await page.getByRole('link', { name: 'Compare years' }).click();
  await expect(page.getByRole('heading', { name: 'Billie' })).toBeVisible();
  await checkScreen(page);

  await page.getByRole('link', { name: /Checklist/ }).click();
  await page.getByRole('button', { name: 'Add task' }).click();
  await page.getByRole('textbox', { name: 'Task' }).fill('Send cards');
  await page.getByRole('dialog').getByRole('button', { name: 'Add task' }).click();
  await page.getByRole('checkbox', { name: 'Send cards' }).check();
  await expect(page.getByText('1 of 1 tasks complete')).toBeVisible();
  await checkScreen(page);
});

test('unsaved edits are kept until they are discarded', async ({ page }, { project }) => {
  await signIn(page, personFor(project.name));
  await page.getByRole('button', { name: 'Puzzle', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Edit gift' });
  await dialog.getByLabel('Notes').fill('Ask about the size');
  await page.keyboard.press('Escape');
  const question = page.getByRole('dialog', { name: 'Discard changes?' });
  await question.getByRole('button', { name: 'Keep editing' }).click();
  await expect(dialog.getByLabel('Notes')).toHaveValue('Ask about the size');
  await page.keyboard.press('Escape');
  await question.getByRole('button', { name: 'Discard changes' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole('button', { name: 'Puzzle', exact: true })).toBeFocused();
});

test('signing in again in another tab does not lose what was typed', async ({ page, context }, { project }) => {
  const person = personFor(project.name);
  await signIn(page, person);
  await page.getByRole('button', { name: 'Puzzle', exact: true }).click();
  await page.getByLabel('Notes').fill('Typed before the other tab');
  const other = await context.newPage();
  await other.goto('/');
  await other.getByRole('button', { name: /account menu/ }).click();
  await other.getByRole('button', { name: 'Sign out' }).click();
  await signIn(other, person);
  await other.close();
  await page.getByRole('button', { name: 'Save gift' }).click();
  await expect(page.getByRole('dialog', { name: 'Edit gift' })).toBeHidden();
  await page.getByRole('button', { name: 'Puzzle', exact: true }).click();
  await expect(page.getByLabel('Notes')).toHaveValue('Typed before the other tab');
});

test('settings change in place', async ({ page }, { project }) => {
  await signIn(page, personFor(project.name));
  await open(page, 'Settings');
  const rate = page.getByLabel('Sales tax');
  await rate.fill('8.25');
  await rate.press('Enter');
  await expect(page.getByText('Sales tax saved.')).toBeVisible();
  await rate.fill('101');
  await rate.blur();
  await expect(page.getByRole('alert').filter({ hasText: 'Enter a rate' })).toBeVisible();
  await checkScreen(page);
  await rate.press('Escape');
  await expect(rate).toHaveValue('8.25');
  await page.reload();
  await expect(rate).toHaveValue('8.25');

  await page.getByRole('link', { name: 'Appearance' }).click();
  await page.getByRole('button', { name: 'Dark', exact: true }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.getByRole('button', { name: 'System', exact: true }).click();
  await checkScreen(page);
});

test('a picture is cropped before it is saved', async ({ page }, { project }) => {
  await signIn(page, personFor(project.name));
  await page.goto('/settings/account');
  await checkScreen(page);
  await page.getByRole('button', { name: 'Change picture' }).click();
  // Left half red, right half blue.
  const picture = await page.evaluate(() => {
    const canvas = document.createElement('canvas');
    [canvas.width, canvas.height] = [400, 200];
    const context = canvas.getContext('2d')!;
    context.fillStyle = '#f00'; context.fillRect(0, 0, 200, 200);
    context.fillStyle = '#00f'; context.fillRect(200, 0, 200, 200);
    return canvas.toDataURL('image/png').split(',')[1];
  });
  await page.getByLabel('Image').setInputFiles({ name: 'halves.png', mimeType: 'image/png', buffer: Buffer.from(picture, 'base64') });
  const canvas = page.getByRole('application', { name: /Your picture/ });
  await checkScreen(page);
  const box = (await canvas.boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x - box.width, box.y + box.height / 2, { steps: 4 });
  await page.mouse.up();
  await canvas.press('ArrowRight');
  await page.getByRole('button', { name: 'Save picture' }).click();
  await expect(page.getByRole('dialog', { name: 'Change picture' })).toBeHidden();
  const colour = await page.evaluate(async () => {
    const image = await createImageBitmap(await (await fetch('/api/account/avatar')).blob());
    const canvas = document.createElement('canvas');
    const context = canvas.getContext('2d')!;
    context.drawImage(image, 0, 0);
    return [image.width, ...context.getImageData(4, 64, 1, 1).data];
  });
  expect(colour[0]).toBe(128);
  expect(colour[1]).toBeLessThan(40);
  expect(colour[3]).toBeGreaterThan(200);
});

test('people can take their data and leave', async ({ page }, { project }) => {
  const person = personFor(project.name);
  await signIn(page, person);
  await page.goto('/settings/data');
  await expect(page.getByText('You have gift lists, which would be lost.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Delete account' })).toBeDisabled();
  await checkScreen(page);
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'Export data' }).click()]);
  expect(download.suggestedFilename()).toMatch(/^under-the-tree-\d{4}-\d\d-\d\d\.json$/);
  const data = JSON.parse(await readFile(await download.path(), 'utf8'));
  expect(data.profile.username).toBe(person.username);
  expect(data.lists[0].gifts.map((gift: { name: string }) => gift.name).sort()).toEqual(['Puzzle', 'Scarf', 'Wooden train']);

  // Someone without lists can leave.
  const guest = { username: 'guest-' + project.name, password };
  await page.getByRole('button', { name: /account menu/ }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await signIn(page, owner);
  await open(page, 'Admin');
  await page.getByRole('button', { name: 'Add user' }).click();
  await page.getByRole('dialog').getByLabel('Username').fill(guest.username);
  await page.getByRole('dialog').getByLabel('Password').fill(password);
  await page.getByRole('dialog').getByRole('button', { name: 'Add user' }).click();
  await expect(page.getByRole('dialog')).toBeHidden();
  await page.getByRole('button', { name: /account menu/ }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await signIn(page, guest);
  await page.goto('/settings/data');
  await page.getByRole('button', { name: 'Delete account' }).click();
  const dialog = page.getByRole('dialog', { name: 'Delete your account?' });
  await dialog.getByLabel('Current password').fill(password);
  await checkScreen(page);
  await dialog.getByRole('button', { name: 'Delete account' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await page.getByLabel('Username').fill(guest.username);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page.getByText('Incorrect username or password')).toBeVisible();
});
