import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  approveBookmark,
  listBookmarks,
  removeBookmark,
  reviewInput,
  saveBookmark,
} from './source-inbox.ts';

test('bookmark locally, deduplicate, approve explicitly, and leave existing settings alone', async () => {
  const data = { histerURL: 'https://nogon.example/', histerToken: 'unchanged' };
  globalThis.chrome = {
    storage: {
      local: {
        get: async (key) =>
          key === null ? structuredClone(data) : { [key]: structuredClone(data[key]) },
        set: async (entries) => Object.assign(data, structuredClone(entries)),
        remove: async (key) => delete data[key],
      },
    },
  };
  const url = 'https://example.org/post?secret=123#notes';
  await saveBookmark(url, 'Mind and matter', 'Read later');
  const [saved] = await listBookmarks();
  assert.equal(saved.url, url);
  assert.equal(saved.reviewed, false);
  assert.deepEqual(saved.tags, []);
  assert.deepEqual(reviewInput(saved), {
    url: 'https://example.org/post',
    title: 'Mind and matter',
    note: 'Read later',
  });
  await assert.rejects(() => saveBookmark('file:///private', 'Private', ''));
  await assert.rejects(() => saveBookmark('https://user:pass@example.org/', 'Credentials', ''));
  await approveBookmark(saved.id, ['Mind']);
  await saveBookmark(url, 'Mind and matter', '');
  const [updated, unexpected] = await listBookmarks();
  assert.equal(unexpected, undefined);
  assert.equal(updated.savedAt, saved.savedAt);
  assert.equal(updated.note, saved.note);
  assert.equal(updated.reviewed, true);
  assert.deepEqual(updated.tags, ['Mind']);
  await removeBookmark(saved.id);
  assert.deepEqual(await listBookmarks(), []);
  assert.deepEqual(data, { histerURL: 'https://nogon.example/', histerToken: 'unchanged' });
});
