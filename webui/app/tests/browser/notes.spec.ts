// SPDX-License-Identifier: AGPL-3.0-or-later
import { expect, test } from '@playwright/test';

import { mockAPI, previewPath } from './fixtures';

test('adding a passage never discards unsaved notes', async ({ page }) => {
  await mockAPI(page);
  let stored = { tags: ['grace'], notes: 'Saved earlier', summary: '' };
  await page.route('**/api/document/annotations?*', async (route) => {
    if (route.request().method() === 'POST') stored = route.request().postDataJSON();
    await route.fulfill({ json: stored });
  });
  await page.goto(previewPath());
  const details = page.getByRole('button', { name: 'Show document details' });
  await details.click();
  await page.getByText('Tags, notes, and summary').click();
  const notes = page.getByLabel('Notes', { exact: true });
  await expect(notes).toHaveValue('Saved earlier');
  await notes.fill('Typed but not saved');

  const add = page.getByRole('button', { name: 'Add selection to notes' });
  await page.getByText('Saved article content').selectText();
  await add.click();
  await expect(page.getByText('Save your open notes first.')).toBeVisible();
  await expect(notes).toHaveValue('Typed but not saved');
  expect(stored.notes).toBe('Saved earlier');

  await page.getByRole('button', { name: 'Save annotations' }).click();
  await expect(page.getByText('Annotations saved.')).toBeVisible();
  await page.getByText('Saved article content').selectText();
  await add.click();
  await expect(page.getByText('Added to notes.')).toBeVisible();
  expect(stored).toMatchObject({
    tags: ['grace'],
    notes: 'Typed but not saved\n\n> Saved article content',
  });
});
