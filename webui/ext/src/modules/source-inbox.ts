const prefix = 'sourceInbox:v1:';
export const reminderKey = 'sourceInboxReminder';

export type Bookmark = {
  id: string;
  url: string;
  title: string;
  note: string;
  savedAt: string;
  tags: string[];
  reviewed: boolean;
};

export type SuggestedTag = { tag: string; reason: string };

export function sourceURL(raw: string): URL {
  const url = new URL(raw);
  if (
    !['http:', 'https:'].includes(url.protocol) ||
    url.username ||
    url.password ||
    url.href.length > 4096
  )
    throw new Error('Only ordinary HTTP(S) pages can be bookmarked.');
  return url;
}

export function reviewInput(bookmark: Bookmark) {
  const url = sourceURL(bookmark.url);
  url.search = '';
  url.hash = '';
  return { url: url.href, title: bookmark.title, note: bookmark.note };
}

export async function saveBookmark(raw: string, title: string, note: string): Promise<void> {
  const url = sourceURL(raw).href;
  const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(url));
  const id = Array.from(new Uint8Array(hash), (n) => n.toString(16).padStart(2, '0')).join('');
  const key = prefix + id;
  const previous = (await chrome.storage.local.get(key))[key] as Bookmark | undefined;
  const bookmark: Bookmark = {
    id,
    url,
    title: title.trim().slice(0, 300),
    note: note.trim().slice(0, 1000) || previous?.note || '',
    savedAt: previous?.savedAt || new Date().toISOString(),
    tags: previous?.tags || [],
    reviewed: previous?.reviewed || false,
  };
  await chrome.storage.local.set({ [key]: bookmark });
}

export async function listBookmarks(): Promise<Bookmark[]> {
  return Object.entries(await chrome.storage.local.get(null))
    .filter(([key]) => key.startsWith(prefix))
    .map(([, value]) => value as Bookmark)
    .sort((a, b) => b.savedAt.localeCompare(a.savedAt));
}

export async function approveBookmark(id: string, tags: string[]): Promise<void> {
  const key = prefix + id;
  const bookmark = (await chrome.storage.local.get(key))[key] as Bookmark | undefined;
  if (!bookmark) throw new Error('Bookmark no longer exists.');
  await chrome.storage.local.set({ [key]: { ...bookmark, tags, reviewed: true } });
}

export async function removeBookmark(id: string): Promise<void> {
  await chrome.storage.local.remove(prefix + id);
}
