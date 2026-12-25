// SPDX-License-Identifier: AGPL-3.0-or-later

package crawler

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/asciimoo/nogon/config"
)

const (
	maxSitemapFiles = 50
	maxSitemapSize  = 50 << 20
)

// SitemapURLs returns up to limit page addresses that a site publishes in its
// sitemaps, so pages that no other page links to are found too. origin has the
// form https://example.com. Unreadable sitemaps are skipped.
func SitemapURLs(ctx context.Context, cfg *config.CrawlerConfig, origin string, limit int) []string {
	client, err := NewHTTPClient(cfg)
	if err != nil {
		return nil
	}
	get := func(rawURL string) []byte {
		resp, err := client.Get(ctx, rawURL)
		if err != nil {
			return nil
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil
		}
		var body io.Reader = bufio.NewReader(resp.Body)
		if magic, err := body.(*bufio.Reader).Peek(2); err == nil && magic[0] == 0x1f && magic[1] == 0x8b {
			if body, err = gzip.NewReader(body); err != nil {
				return nil
			}
		}
		raw, err := io.ReadAll(io.LimitReader(body, maxSitemapSize))
		if err != nil {
			return nil
		}
		return raw
	}

	var queue []string
	for line := range strings.Lines(string(get(origin + "/robots.txt"))) {
		if name, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "sitemap") {
			queue = append(queue, strings.TrimSpace(value))
		}
	}
	if len(queue) == 0 {
		queue = []string{origin + "/sitemap.xml"}
	}
	seen := map[string]bool{}
	var pages []string
	for files := 0; len(queue) > 0 && files < maxSitemapFiles && ctx.Err() == nil; files++ {
		next := queue[0]
		queue = queue[1:]
		if u, err := url.Parse(next); err != nil || (u.Scheme != "http" && u.Scheme != "https") || seen[next] {
			continue
		}
		seen[next] = true
		sitemaps, found := parseSitemap(get(next))
		queue = append(queue, sitemaps...)
		for _, page := range found {
			if seen[page] {
				continue
			}
			seen[page] = true
			if pages = append(pages, page); len(pages) == limit {
				return pages
			}
		}
	}
	return pages
}

// parseSitemap reads the <loc> entries of a sitemap or a sitemap index. A
// damaged file yields the entries before the damage.
func parseSitemap(raw []byte) (sitemaps, pages []string) {
	type entry struct {
		Loc string `xml:"loc"`
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return sitemaps, pages
		}
		start, ok := tok.(xml.StartElement)
		if !ok || (start.Name.Local != "url" && start.Name.Local != "sitemap") {
			continue
		}
		var e entry
		if err := d.DecodeElement(&e, &start); err != nil {
			return sitemaps, pages
		}
		if loc := strings.TrimSpace(e.Loc); loc == "" {
			continue
		} else if start.Name.Local == "sitemap" {
			sitemaps = append(sitemaps, loc)
		} else {
			pages = append(pages, loc)
		}
	}
}
