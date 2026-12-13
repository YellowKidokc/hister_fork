// SPDX-License-Identifier: AGPL-3.0-or-later

import TurndownService from 'turndown';
import { apiFetch } from './api.js';

export interface MarkdownSource {
  url: string;
  title?: string;
  id?: string;
}

const turndown = new TurndownService({ headingStyle: 'atx', codeBlockStyle: 'fenced' });
turndown.remove(['script', 'style', 'noscript']);

/** Fetches the indexed copy of one document and converts it to Markdown. */
export async function documentMarkdown(source: MarkdownSource, signal?: AbortSignal) {
  const params = new URLSearchParams({ url: source.url });
  if (source.id) params.set('document_id', source.id);
  const resp = await apiFetch(`/preview?${params}`, { signal });
  if (!resp.ok) throw new Error(`Could not load ${source.url}`);
  const data = (await resp.json()) as { title?: string; content?: string; template?: string };
  const title = data.title || source.title || source.url;
  // Video, issue and code templates carry JSON, not HTML; keep them readable as a code block.
  const body =
    data.template && ['video', 'issue', 'code'].includes(data.template)
      ? '```json\n' + (data.content ?? '') + '\n```'
      : turndown.turndown(data.content ?? '');
  return { title, markdown: `# ${title}\n\nSource: <${source.url}>\n\n${body.trim()}\n` };
}

function slug(text: string) {
  return (
    text
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 80) || 'nogon'
  );
}

/**
 * Downloads the selected documents as one Markdown file (one section per page).
 * Returns the URLs that failed so the caller can report them.
 */
export async function downloadMarkdown(
  sources: MarkdownSource[],
  query: string,
  signal?: AbortSignal,
): Promise<string[]> {
  const failed: string[] = [];
  const results: ({ title: string; markdown: string } | undefined)[] = [];
  // Small fixed concurrency keeps the server responsive on large selections.
  let next = 0;
  await Promise.all(
    Array.from({ length: Math.min(4, sources.length) }, async () => {
      while (next < sources.length && !signal?.aborted) {
        const i = next++;
        try {
          results[i] = await documentMarkdown(sources[i], signal);
        } catch {
          if (!signal?.aborted) failed.push(sources[i].url);
        }
      }
    }),
  );
  const parts = results.filter((p) => p !== undefined);
  if (signal?.aborted || parts.length === 0) return failed;
  const text = parts.map((p) => p.markdown).join('\n---\n\n');
  const name = parts.length === 1 ? slug(parts[0].title) : slug(query || 'results');
  const blob = new Blob([text], { type: 'text/markdown;charset=utf-8' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = `${name}.md`;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  return failed;
}
