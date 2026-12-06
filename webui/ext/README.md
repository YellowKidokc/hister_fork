# Source Inbox

Use the amber **Save for review** button to bookmark the active HTTP(S) tab
with an optional note. It writes to this browser profile's extension storage,
without sending the bookmark to Nogon, fetching a page, or asking AI.
This does not toggle Nogon's existing automatic indexing. If that toggle is
already on, the normal visit-based indexing rules still apply.

Open **Source Inbox** to edit and approve tags manually, or select up to five
bookmarks and choose **Review selected with AI**. After confirmation, the
extension sends the title, URL (without query string or fragment) and note to
the configured Nogon server. That server forwards these fields to its configured
AI provider. It does not resolve or fetch the bookmarked site. Remove sensitive
details from titles and notes before using a hosted model. Suggestions are
temporary until you add the tags you want and click **Save approved tags**.
Tags apply only to the bookmark. They do not change indexed documents, start a
crawl, or add a preferred search source.

The optional once-daily prompt appears on the first popup open with pending
bookmarks. It does not run when the browser is closed and never starts AI review.

## Server and extension updates

The bookmark inbox and manual tags work without a server update. AI review
requires the fork's new `/api/source-inbox/suggest` endpoint and server-side
`TP_AI_BASE_URL`, `TP_AI_MODEL` and (where required) `TP_AI_KEY`. The
Synology Compose equivalents are `AI_BASE_URL`, `AI_MODEL` and `AI_KEY`.
Use the provider's OpenAI-compatible base URL. The key stays on the server.
No database migration or clearing of server data is needed for this feature.

- **Already loading an unpacked build in Chrome/Edge:** replace the files in
  that same folder, then click **Reload** on the extension at
  `chrome://extensions` (or `edge://extensions`). Keep the same browser
  profile and extension ID. The manifest key, permissions and existing settings
  keys are unchanged.
- **Using the Web Store edition:** the local ZIP is an unpacked test build,
  not a signed Web Store update. Keep the installed extension and its settings
  intact. Test the ZIP in a separate Chrome/Edge profile using **Load unpacked**
  after extracting it. Sign into or configure your Nogon server there as needed.
  Avoid **Remove** if you want to retain browser-local extension data.

The server index is separate from the extension's local settings and inbox.
Reloading the extension does not clear indexed documents, tags or history
stored on the Nogon server. The new inbox is browser-local and does not sync
across profiles or devices.

Build with `npm ci` at the repo root and `npm -w @nogon/ext run build`.
Run unit tests with `npm -w @nogon/ext test`.
