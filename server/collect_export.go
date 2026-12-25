// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/extractor"
	"github.com/asciimoo/nogon/server/indexer"
	"github.com/asciimoo/nogon/server/model"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/rs/zerolog/log"
)

func serveCollectionExport(c *webContext) {
	job := collectionForCaller(c)
	if job == nil {
		return
	}
	single := c.Request.URL.Query().Get("format") == "single"
	urls, err := model.ListCrawlURLs(job.ID, model.CrawlURLDone, 0)
	if err != nil {
		serveCollectError(c, err)
		return
	}
	next := collectedPages(c.Indexer, job.UserID, urls)
	first := next()
	if first == nil {
		http.Error(c.Response, "no collected pages to export yet", http.StatusNotFound)
		return
	}
	name := exportName(job)
	h := c.Response.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	if single {
		h.Set("Content-Type", "text/markdown; charset=utf-8")
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".md"))
		err = exportSingle(c.Request.Context(), c.Response, job, first, next)
	} else {
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".zip"))
		err = exportZip(c.Request.Context(), c.Response, job, first, next)
	}
	if err != nil {
		if c.Request.Context().Err() == nil {
			log.Error().Err(err).Str("collection", job.ID).Msg("collection export failed")
		}
		// Part of the file is already sent. Break the connection so the
		// browser reports a failed download instead of a complete file.
		panic(http.ErrAbortHandler)
	}
}

// collectedPages returns a function that loads the next indexed page, or nil at the end.
func collectedPages(idx *indexer.Indexer, userID uint, urls []model.CrawlURL) func() *document.Document {
	seen := map[string]bool{}
	return func() *document.Document {
		for len(urls) > 0 {
			u := document.NormalizeURL(urls[0].URL)
			urls = urls[1:]
			// Redirected and deleted pages have no document of their own.
			if d := idx.GetByURLAndUser(u, userID); d != nil && !seen[d.URL] {
				seen[d.URL] = true
				return d
			}
		}
		return nil
	}
}

func exportZip(ctx context.Context, w io.Writer, job *model.CrawlJob, d *document.Document, next func() *document.Document) error {
	z := zip.NewWriter(w)
	now := time.Now()
	add := func(name, text string) error {
		f, err := z.CreateHeader(&zip.FileHeader{Name: name + ".md", Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = io.WriteString(f, text)
		return err
	}
	used := map[string]bool{"_contents": true}
	var contents strings.Builder
	fmt.Fprintf(&contents, "# %s\n\n", exportName(job))
	for ; d != nil; d = next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		title := pageTitle(d)
		base := fileName(title)
		name := base
		for i := 2; used[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s %d", base, i)
		}
		used[strings.ToLower(name)] = true
		if err := add(name, frontMatter(d)+pageMarkdown(ctx, d)); err != nil {
			return err
		}
		fmt.Fprintf(&contents, "- [[%s]]\n", name)
	}
	if err := add("_Contents", contents.String()); err != nil {
		return err
	}
	return z.Close()
}

func exportSingle(ctx context.Context, w io.Writer, job *model.CrawlJob, d *document.Document, next func() *document.Document) error {
	if _, err := fmt.Fprintf(w, "# %s\n", exportName(job)); err != nil {
		return err
	}
	for ; d != nil; d = next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "\n---\n\nSource: <%s>\n\n%s", d.URL, pageMarkdown(ctx, d)); err != nil {
			return err
		}
	}
	return nil
}

func exportName(job *model.CrawlJob) string {
	name := job.Label
	if name == "" {
		name = "links-" + job.ID
		if u, err := url.Parse(job.StartURL); err == nil && job.Kind == model.CollectionSites {
			name = siteDomain(u)
		}
	}
	return fileName(name)
}

func pageTitle(d *document.Document) string {
	if title := strings.Join(strings.Fields(d.Title), " "); title != "" {
		return title
	}
	return d.URL
}

// fileName keeps letters of every script and drops what Windows, the ZIP
// format or Obsidian links cannot hold.
func fileName(title string) string {
	var b strings.Builder
	n := 0
	for _, r := range title {
		if n == 100 {
			break
		}
		if strings.ContainsRune(`\/:*?"<>|#^[]`, r) || !unicode.IsPrint(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	name := strings.Trim(strings.Join(strings.Fields(b.String()), " "), ". ")
	if name == "" {
		return "page"
	}
	return name
}

// frontMatter describes the page as Obsidian properties. JSON strings are valid YAML.
func frontMatter(d *document.Document) string {
	quote := func(s string) string {
		var raw strings.Builder
		e := json.NewEncoder(&raw)
		e.SetEscapeHTML(false)
		_ = e.Encode(s) // A string always encodes.
		return strings.TrimSpace(raw.String())
	}
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntitle: %s\nsource: %s\nsite: %s\n", quote(pageTitle(d)), quote(d.URL), quote(d.Domain))
	if d.Label != "" {
		fmt.Fprintf(&b, "label: %s\n", quote(d.Label))
	}
	fmt.Fprintf(&b, "saved: %s\n---\n\n", time.Unix(d.Added, 0).UTC().Format(time.DateOnly))
	return b.String()
}

// pageMarkdown converts the readable part of a page. Pages that cannot be
// converted keep their plain text.
func pageMarkdown(ctx context.Context, d *document.Document) string {
	body := d.Text
	if d.HTML != "" {
		if p, err := extractor.PreviewContext(ctx, d, ""); err == nil && p.Content != "" {
			if p.Template != "" {
				if d.Text == "" {
					body = "```json\n" + p.Content + "\n```"
				}
			} else if md, err := htmltomarkdown.ConvertString(p.Content, converter.WithDomain(d.URL)); err == nil && strings.TrimSpace(md) != "" {
				body = md
			}
		}
	}
	return "# " + pageTitle(d) + "\n\n" + strings.TrimSpace(body) + "\n"
}
