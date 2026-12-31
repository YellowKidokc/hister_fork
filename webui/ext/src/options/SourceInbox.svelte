<script lang="ts">
  import { onMount } from 'svelte';
  import { ModeWatcher } from 'mode-watcher';
  import { fetchAPI } from '../modules/network';
  import { ensureDefaultServerURL } from '../modules/settings';
  import {
    approveBookmark,
    listBookmarks,
    removeBookmark,
    reminderKey,
    reviewInput,
    type Bookmark,
    type SuggestedTag,
  } from '../modules/source-inbox';

  let entries = $state<Bookmark[]>([]);
  let selected = $state<string[]>([]);
  let proposed = $state<Record<string, SuggestedTag[]>>({});
  let drafts = $state<Record<string, string>>({});
  let failures = $state<Record<string, string>>({});
  let status = $state('');
  let busy = $state(false);
  let reminder = $state(false);
  let awaitingOnly = $state(false);

  async function refresh() {
    entries = await listBookmarks();
    selected = selected.filter((id) => entries.some((entry) => entry.id === id));
    for (const entry of entries) drafts[entry.id] ??= entry.tags.join(', ');
  }

  onMount(() => {
    const listener = () => {
      void refresh().catch(report);
    };
    chrome.storage.onChanged.addListener(listener);
    void (async () => {
      reminder = (await chrome.storage.local.get(reminderKey))[reminderKey]?.enabled === true;
      await refresh();
    })().catch(report);
    return () => chrome.storage.onChanged.removeListener(listener);
  });

  function report(error: unknown) {
    status = error instanceof Error ? error.message : 'Could not complete that action.';
  }

  async function changeReminder(enabled: boolean) {
    try {
      const existing = (await chrome.storage.local.get(reminderKey))[reminderKey];
      await chrome.storage.local.set({ [reminderKey]: { ...existing, enabled } });
      reminder = enabled;
    } catch (error) {
      report(error);
    }
  }

  async function review() {
    if (busy || !selected.length || selected.length > 5) return;
    const batch = entries.filter((entry) => selected.includes(entry.id));
    if (!batch.length) return;
    busy = true;
    try {
      const server = await ensureDefaultServerURL();
      const base = new URL(server.endsWith('/') ? server : server + '/');
      if (
        !['http:', 'https:'].includes(base.protocol) ||
        base.username ||
        base.password ||
        base.search ||
        base.hash
      )
        throw new Error('Enter a valid Nogon server URL in Extension settings.');
      if (
        !confirm(
          `Send the title, URL without query or fragment, and note of ${batch.length} selected bookmark(s) to the AI provider configured on ${base.host}? No pages will be fetched. Tags will only be saved if you approve them.`,
        )
      )
        return;
      const { histerCustomHeaders } = await chrome.storage.local.get('histerCustomHeaders');
      for (const entry of batch) {
        status = `Reviewing ${entry.title || new URL(entry.url).hostname}…`;
        delete failures[entry.id];
        delete proposed[entry.id];
        try {
          const response = await fetchAPI(new URL('api/source-inbox/suggest', base).href, {
            body: reviewInput(entry),
            customHeaders: Array.isArray(histerCustomHeaders) ? histerCustomHeaders : [],
            redirect: 'error',
          });
          if (response.status === 404)
            throw new Error('Update the Nogon server to enable AI review.');
          if (!response.ok)
            throw new Error(
              (await response.text()).trim().slice(0, 250) || `HTTP ${response.status}`,
            );
          const data = await response.json();
          proposed[entry.id] = data.suggestions;
        } catch (error) {
          failures[entry.id] = error instanceof Error ? error.message : 'Review failed.';
        }
      }
      status = 'Review finished. No tags were saved.';
    } catch (error) {
      report(error);
    } finally {
      busy = false;
    }
  }

  function includeTag(entry: Bookmark, tag: string) {
    const tags = (drafts[entry.id] || '')
      .split(',')
      .map((t) => t.trim())
      .filter(Boolean);
    if (!tags.includes(tag)) drafts[entry.id] = [...tags, tag].join(', ');
  }

  async function approve(entry: Bookmark) {
    try {
      const tags = [
        ...new Set(
          (drafts[entry.id] || '')
            .split(',')
            .map((tag) => tag.trim())
            .filter(Boolean),
        ),
      ];
      if (tags.length > 12 || tags.some((tag) => tag.length > 60))
        throw new Error('Use up to 12 tags of up to 60 characters each.');
      await approveBookmark(entry.id, tags);
      await refresh();
      delete proposed[entry.id];
      status = 'Bookmark reviewed. Nothing was indexed.';
    } catch (error) {
      report(error);
    }
  }

  async function remove(entry: Bookmark) {
    if (!confirm('Remove this bookmark from this browser? This does not delete indexed documents.'))
      return;
    try {
      await removeBookmark(entry.id);
      await refresh();
    } catch (error) {
      report(error);
    }
  }
</script>

<ModeWatcher />
<main class="mx-auto max-w-4xl space-y-5 p-6">
  <header class="space-y-2">
    <p class="font-bold tracking-widest text-amber-600">NOGON · BOOKMARKS</p>
    <h1 class="text-3xl font-bold">Source Inbox</h1>
    <p>Bookmarks are stored in this browser. Saving one here does not trigger indexing or AI.</p>
    <a href="options.html" class="underline">Extension settings</a>
  </header>
  <div class="flex flex-wrap items-center gap-4">
    <button
      type="button"
      class="rounded border border-amber-600 bg-amber-100 px-3 py-2 font-bold text-amber-950 disabled:opacity-50"
      onclick={() => void review().catch(report)}
      disabled={busy || !selected.length || selected.length > 5}
    >
      Review selected with AI
    </button>
    <span>{selected.length} selected (up to 5 per review)</span>
    <label>
      <input
        type="checkbox"
        checked={reminder}
        onchange={(event) => void changeReminder(event.currentTarget.checked)}
      /> Remind me once a day when I open the extension
    </label>
    <label><input type="checkbox" bind:checked={awaitingOnly} /> Awaiting review only</label>
  </div>
  <p role="status">{status}</p>
  {#each entries.filter((entry) => !awaitingOnly || !entry.reviewed) as entry (entry.id)}
    <article class="space-y-3 rounded border p-4" style="overflow-wrap:anywhere">
      <label class="flex items-start gap-2">
        <input type="checkbox" value={entry.id} bind:group={selected} disabled={busy} /> Select {entry.title ||
          entry.url}
      </label>
      <p>
        <a class="underline" href={entry.url} target="_blank" rel="noreferrer noopener">
          {entry.url}
        </a>
      </p>
      {#if entry.note}<p>{entry.note}</p>{/if}
      <p>
        {entry.reviewed ? 'Reviewed' : 'Awaiting review'}{entry.tags.length
          ? ' · ' + entry.tags.join(', ')
          : ''}
      </p>
      {#if failures[entry.id]}<p role="alert">{failures[entry.id]}</p>{/if}
      {#if proposed[entry.id]}
        <p class="font-bold">AI suggestions (not applied)</p>
        {#each proposed[entry.id] as suggestion (suggestion.tag)}
          <div>
            <button
              type="button"
              class="mr-2 rounded border px-2 py-1"
              onclick={() => includeTag(entry, suggestion.tag)}
            >
              Use {suggestion.tag}
            </button>{suggestion.reason}
          </div>
        {:else}<p>No confident suggestions. You can enter your own tags.</p>{/each}
      {/if}
      <label class="block">
        Tags (comma separated) <input
          class="rounded border bg-transparent px-2 py-1"
          bind:value={drafts[entry.id]}
        />
      </label>
      <button
        type="button"
        class="rounded border px-2 py-1 font-bold"
        onclick={() => void approve(entry)}
        disabled={busy}
      >
        Save approved tags
      </button>
      <button
        type="button"
        class="rounded border px-2 py-1"
        onclick={() => void remove(entry)}
        disabled={busy}
      >
        Remove bookmark
      </button>
    </article>
  {:else}
    <p>No bookmarks in this view.</p>
  {/each}
</main>
