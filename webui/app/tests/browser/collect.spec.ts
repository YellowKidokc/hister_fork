// SPDX-License-Identifier: AGPL-3.0-or-later
import { expect, test } from '@playwright/test';

import { mockAPI } from './fixtures';

test('collects whole sites, shows progress and offers Markdown', async ({ page }) => {
  await mockAPI(page);
  const site = {
    id: 'ab12cd34',
    start_url: 'https://www.example.com/',
    label: 'Logos',
    kind: 'site',
    status: 'running',
    pending: 12,
    done: 1234,
    failed: 1,
    skipped: 0,
  };
  let collections: (typeof site)[] = [];
  let reject = true;
  const posted: string[] = [];
  await page.route('**/api/collect**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (request.method() === 'GET') {
      const errors = [{ url: 'https://example.com/gone', error: 'unexpected status 404' }];
      return route.fulfill({
        json: path.endsWith('/collect') ? { collections } : { ...site, errors },
      });
    }
    if (path.endsWith('/pause')) {
      collections = [{ ...site, status: 'paused' }];
      return route.fulfill({ json: collections[0] });
    }
    posted.push(request.postData() ?? '');
    if (reject) {
      reject = false;
      return route.fulfill({ status: 400, body: 'no http:// or https:// links found\n' });
    }
    collections = [site];
    return route.fulfill({ status: 202, json: { collections } });
  });

  await page.goto('/');
  await page.getByRole('button', { name: 'Open navigation menu' }).click();
  await page.getByRole('menuitem', { name: 'Collect' }).click();
  await expect(page.getByText('Nothing collected yet.')).toBeVisible();
  const start = page.getByRole('button', { name: 'Start collecting' });
  await expect(start).toBeDisabled();
  const urls = page.getByLabel('Websites or links');
  await urls.fill('example.com');
  await page.getByLabel('Label (optional)').fill('Logos');
  await start.click();
  await expect(page.getByText('links found')).toBeVisible();
  await expect(urls).toHaveValue('example.com');

  await start.click();
  await expect(page.getByText('Collecting 1 site. You can close this page.')).toBeVisible();
  await expect(urls).toHaveValue('');
  for (const field of ['name="mode"\r\n\r\nsite', 'name="max_pages"\r\n\r\n5000', '\r\n\r\nLogos'])
    expect(posted[1]).toContain(field);

  const card = page.getByRole('article', { name: 'example.com' });
  await expect(card).toContainText('1,234 saved · 12 waiting · 1 failed');
  await expect(card.getByRole('link', { name: 'Markdown files' })).toHaveAttribute(
    'href',
    'api/collect/ab12cd34/export',
  );
  await card.getByRole('button', { name: 'Show failed pages' }).click();
  await expect(card).toContainText('unexpected status 404');
  await card.getByRole('button', { name: 'Pause' }).click();
  await expect(card).toContainText('Paused');
  await expect(card.getByRole('button', { name: 'Continue' })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});
