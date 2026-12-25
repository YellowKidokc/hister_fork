<script lang="ts">
  import { onMount } from 'svelte';
  import { apiFetch, fetchConfig } from '#lib/api.js';
  import { redirectToAuth } from '#lib/auth-navigation.js';
  import { Button } from '@nogon/components/ui/button';
  import { Input } from '@nogon/components/ui/input';
  import { Label } from '@nogon/components/ui/label';
  import { Textarea } from '@nogon/components/ui/textarea';
  import * as Alert from '@nogon/components/ui/alert';
  import * as Card from '@nogon/components/ui/card';
  import { Download, Globe, LoaderCircle, Pause, Play, Trash2 } from '@lucide/svelte';

  interface Collection {
    id: string;
    start_url: string;
    label: string;
    kind: 'site' | 'links';
    status: string;
    error?: string;
    max_pages?: number;
    pending: number;
    done: number;
    failed: number;
    skipped: number;
    errors?: { url: string; error: string }[];
  }

  const statusText: Record<string, string> = {
    queued: 'Waiting to start',
    running: 'Collecting',
    interrupted: 'Continuing soon',
    completed: 'Finished',
    paused: 'Paused',
    limit: 'Page limit reached',
    blocked: 'Site refused for now',
    error: 'Stopped by an error',
  };
  const active = new Set(['queued', 'running', 'interrupted']);

  let urls = $state('');
  let label = $state('');
  let mode = $state<'site' | 'links'>('site');
  let maxPages = $state(5000);
  let files = $state<FileList | undefined>();
  let fileInput = $state<HTMLInputElement | null>(null);
  let submitting = $state(false);
  let message = $state('');
  let isError = $state(false);
  let collections = $state<Collection[] | null>(null);
  let details = $state<Record<string, Collection>>({});
  let busy = $state('');
  let offline = $state(false);

  const canSubmit = $derived(!submitting && (urls.trim() !== '' || !!files?.length));

  onMount(() => {
    let timer: ReturnType<typeof setTimeout>;
    let closed = false;
    async function poll() {
      if (!document.hidden) await load();
      if (!closed) timer = setTimeout(poll, 3000);
    }
    void (async () => {
      const cfg = await fetchConfig().catch(() => null);
      if (cfg?.public && !cfg.canWrite) redirectToAuth();
      else if (!closed) await poll();
    })();
    return () => {
      closed = true;
      clearTimeout(timer);
    };
  });

  async function load() {
    try {
      const res = await apiFetch('/collect');
      if (!res.ok) throw new Error();
      collections = (await res.json()).collections;
      offline = false;
    } catch {
      offline = true;
    }
  }

  function report(text: string, error = false) {
    message = text;
    isError = error;
  }

  async function start(e: Event) {
    e.preventDefault();
    if (!canSubmit) return;
    submitting = true;
    message = '';
    try {
      const body = new FormData();
      body.set('urls', urls);
      body.set('label', label);
      body.set('mode', mode);
      if (mode === 'site') body.set('max_pages', String(maxPages));
      if (files?.[0]) body.set('file', files[0]);
      const res = await apiFetch('/collect', { method: 'POST', body });
      if (!res.ok) {
        report((await res.text()).trim() || 'Could not start collecting.', true);
        return;
      }
      const started = (await res.json()).collections as Collection[];
      report(
        mode === 'site'
          ? `Collecting ${started.length} ${started.length === 1 ? 'site' : 'sites'}. You can close this page.`
          : 'Collecting your links. You can close this page.',
      );
      urls = '';
      files = undefined;
      if (fileInput) fileInput.value = '';
      await load();
    } catch {
      report('Could not reach the server. Your links are still here; try again.', true);
    } finally {
      submitting = false;
    }
  }

  async function act(c: Collection, action: 'pause' | 'resume' | 'delete') {
    if (
      action === 'delete' &&
      !confirm(`Remove "${name(c)}" from this list? Its pages stay in your index.`)
    )
      return;
    busy = c.id;
    try {
      const res = await apiFetch(`/collect/${c.id}/${action}`, { method: 'POST' });
      if (!res.ok) throw new Error();
      await load();
    } catch {
      report(`Could not ${action} "${name(c)}". Try again.`, true);
    } finally {
      busy = '';
    }
  }

  async function showErrors(c: Collection) {
    if (details[c.id]) {
      delete details[c.id];
      return;
    }
    try {
      const res = await apiFetch(`/collect/${c.id}`);
      if (!res.ok) throw new Error();
      details[c.id] = await res.json();
    } catch {
      report('Could not load the failed pages.', true);
    }
  }

  function name(c: Collection) {
    if (c.kind === 'links') return c.label || 'List of links';
    try {
      return new URL(c.start_url).hostname.replace(/^www\./, '');
    } catch {
      return c.start_url;
    }
  }

  const outline =
    'border-brutal-border h-9 rounded-none border-[2px] px-3 text-xs font-bold uppercase';
</script>

<svelte:head>
  <title>Nogon - Collect</title>
</svelte:head>

<div class="min-h-0 flex-1 overflow-y-auto">
  <div class="mx-auto flex w-full max-w-5xl flex-col gap-5 px-4 py-6 md:px-6 md:py-8">
    {#if message}
      <Alert.Root variant={isError ? 'error' : 'success'} class="border-[3px]">
        <Alert.Description class="font-inter text-sm">{message}</Alert.Description>
      </Alert.Root>
    {/if}

    <Card.Root>
      <Card.Header class="border-brutal-border border-b-[3px] px-5 py-4">
        <Card.Title class="font-space text-card-foreground text-xl font-extrabold uppercase">
          Collect websites
        </Card.Title>
        <Card.Description class="font-inter text-text-brand-secondary text-sm">
          The server fetches and indexes pages in the background, even after a restart. Export them
          as Markdown at any time.
        </Card.Description>
      </Card.Header>
      <Card.Content class="p-5">
        <form onsubmit={start} class="space-y-5">
          <div class="space-y-2">
            <Label for="collect-urls" class="font-outfit text-text-brand text-sm font-black">
              Websites or links
            </Label>
            <Textarea
              id="collect-urls"
              bind:value={urls}
              placeholder={'example.com\nhttps://example.org/articles'}
              class="bg-page-bg border-brutal-border font-fira text-text-brand focus-visible:border-nogon-coral min-h-32 w-full rounded-none border-[3px] p-3 text-sm focus-visible:ring-0"
            />
          </div>
          <div class="space-y-2">
            <Label for="collect-file" class="font-outfit text-text-brand text-sm font-black">
              Or upload a list (.txt, .csv, .tsv, .xlsx)
            </Label>
            <input
              id="collect-file"
              type="file"
              accept=".txt,.md,.csv,.tsv,.xlsx"
              bind:this={fileInput}
              bind:files
              class="font-inter text-text-brand file:border-brutal-border file:bg-page-bg block w-full text-sm file:mr-3 file:border-2 file:border-solid file:px-3 file:py-1.5 file:font-bold"
            />
          </div>
          <fieldset class="space-y-2">
            <legend class="font-outfit text-text-brand mb-2 text-sm font-black">
              What to fetch
            </legend>
            <label class="font-inter text-text-brand flex items-center gap-2 text-sm">
              <input type="radio" name="mode" value="site" bind:group={mode} />
              Whole website: follow every link within each site
            </label>
            <label class="font-inter text-text-brand flex items-center gap-2 text-sm">
              <input type="radio" name="mode" value="links" bind:group={mode} />
              Only these pages
            </label>
          </fieldset>
          <div class="grid gap-4 sm:grid-cols-2">
            <div class="space-y-2">
              <Label for="collect-label" class="font-outfit text-text-brand text-sm font-black">
                Label (optional)
              </Label>
              <Input
                id="collect-label"
                variant="brutal"
                bind:value={label}
                maxlength={200}
                autocomplete="off"
              />
            </div>
            {#if mode === 'site'}
              <div class="space-y-2">
                <Label for="collect-max" class="font-outfit text-text-brand text-sm font-black">
                  Most pages per site
                </Label>
                <Input
                  id="collect-max"
                  type="number"
                  variant="brutal"
                  min={1}
                  max={100000}
                  required
                  bind:value={maxPages}
                />
              </div>
            {/if}
          </div>
          <Button
            type="submit"
            disabled={!canSubmit}
            class="bg-nogon-coral font-outfit text-primary-foreground border-brutal-border hover:bg-nogon-coral/90 h-10 gap-2 border-[3px] px-5 text-sm font-extrabold uppercase"
          >
            {#if submitting}
              <LoaderCircle class="size-4 animate-spin" />
            {:else}
              <Globe class="size-4" />
            {/if}
            Start collecting
          </Button>
        </form>
      </Card.Content>
    </Card.Root>

    <section aria-labelledby="collections-title" class="space-y-3">
      <h2
        id="collections-title"
        class="font-space text-text-brand text-lg font-extrabold uppercase"
      >
        Your collections
      </h2>
      {#if offline}
        <p role="status" class="font-inter text-nogon-rose text-sm">
          Can't reach the server. Trying again…
        </p>
      {/if}
      {#if collections?.length === 0}
        <p class="font-inter text-text-brand-secondary text-sm">Nothing collected yet.</p>
      {/if}
      {#each collections ?? [] as c (c.id)}
        <article
          aria-label={name(c)}
          class="border-brutal-border bg-card-surface space-y-3 border-[3px] p-4"
        >
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h3 class="font-outfit text-text-brand min-w-0 text-base font-bold break-all">
              {name(c)}
              {#if c.label && c.kind === 'site'}
                <span class="text-text-brand-muted text-sm font-normal">{c.label}</span>
              {/if}
            </h3>
            <span
              class="font-inter text-text-brand flex items-center gap-1.5 text-sm font-semibold"
            >
              {#if c.status === 'running'}<LoaderCircle class="size-3.5 animate-spin" />{/if}
              {statusText[c.status] ?? c.status}
            </span>
          </div>
          <p class="font-inter text-text-brand-secondary text-sm">
            {c.done.toLocaleString()} saved · {c.pending.toLocaleString()} waiting · {c.failed.toLocaleString()}
            failed
          </p>
          {#if c.error}
            <p class="font-inter text-nogon-rose text-sm break-words">{c.error}</p>
          {/if}
          <div class="flex flex-wrap gap-2">
            {#if c.done > 0}
              <Button
                href={`api/collect/${c.id}/export`}
                download
                data-sveltekit-reload
                variant="outline"
                class={outline}
              >
                <Download class="size-3.5" /> Markdown files
              </Button>
              <Button
                href={`api/collect/${c.id}/export?format=single`}
                download
                data-sveltekit-reload
                variant="outline"
                class={outline}
              >
                <Download class="size-3.5" /> One file
              </Button>
            {/if}
            {#if active.has(c.status)}
              <Button
                variant="outline"
                class={outline}
                disabled={busy === c.id}
                onclick={() => act(c, 'pause')}
              >
                <Pause class="size-3.5" /> Pause
              </Button>
            {:else if c.status !== 'completed' || c.failed > 0}
              <Button
                variant="outline"
                class={outline}
                disabled={busy === c.id}
                onclick={() => act(c, 'resume')}
              >
                <Play class="size-3.5" />
                {c.status === 'completed' ? 'Retry failed' : 'Continue'}
              </Button>
            {/if}
            {#if c.failed > 0}
              <Button
                variant="outline"
                class={outline}
                aria-expanded={!!details[c.id]}
                onclick={() => showErrors(c)}
              >
                {details[c.id] ? 'Hide failed pages' : 'Show failed pages'}
              </Button>
            {/if}
            <Button
              variant="outline"
              class={outline}
              disabled={busy === c.id}
              onclick={() => act(c, 'delete')}
            >
              <Trash2 class="size-3.5" /> Remove
            </Button>
          </div>
          {#if details[c.id]}
            <ul
              class="font-inter text-text-brand-secondary max-h-64 space-y-2 overflow-y-auto text-xs"
            >
              {#each details[c.id].errors ?? [] as failure (failure.url)}
                <li class="break-all">
                  <span class="text-text-brand">{failure.url}</span><br />{failure.error}
                </li>
              {/each}
            </ul>
          {/if}
        </article>
      {/each}
    </section>
  </div>
</div>
