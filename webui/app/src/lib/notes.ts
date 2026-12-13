// SPDX-License-Identifier: AGPL-3.0-or-later

import { apiFetch } from './api.js';

/** Turns selected text into a Markdown blockquote. */
export function quote(text: string) {
  return text
    .trim()
    .split('\n')
    .map((line) => `> ${line}`.trimEnd())
    .join('\n');
}

/** Appends a quoted passage to a document's notes, keeping its tags and summary. */
export async function appendQuoteToNotes(endpoint: string, text: string) {
  const current = await apiFetch(endpoint, { redirectOnForbidden: false });
  if (!current.ok) throw new Error('Could not load notes');
  const a = (await current.json()) as { tags?: string[]; notes?: string; summary?: string };
  const notes = a.notes?.trim() ? `${a.notes.trimEnd()}\n\n${quote(text)}` : quote(text);
  const saved = await apiFetch(endpoint, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    redirectOnForbidden: false,
    body: JSON.stringify({ tags: a.tags ?? [], notes, summary: a.summary ?? '' }),
  });
  if (!saved.ok) throw new Error('Could not save notes');
}
