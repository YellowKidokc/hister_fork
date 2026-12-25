// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/indexer"
	"github.com/asciimoo/nogon/server/model"
	"github.com/asciimoo/nogon/server/testutil"
)

type collectFixture struct {
	*researchFixture
	idx  *indexer.Indexer
	stop func()
}

func newCollectFixture(t *testing.T) *collectFixture {
	t.Helper()
	cfg := testutil.InitModel(t)
	cfg.App.AccessToken = "secret"
	sessionStore = newSessionStore([]byte(strings.Repeat("x", 32)), cfg.BaseURL(""), sessionMaxAge)
	idx := newServerTestIndexer(t, cfg)
	f := &collectFixture{researchFixture: &researchFixture{t: t, handler: registerEndpoints(cfg, idx)}, idx: idx}
	// start is repeated to stand for a server restart.
	f.start(func(ctx context.Context) { runCollections(ctx, cfg, idx) })
	t.Cleanup(func() { f.stop() })
	return f
}

func (f *collectFixture) start(run func(context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); run(ctx) }()
	stopped := false
	f.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
}

func (f *collectFixture) call(method, path string, form url.Values, want int) []byte {
	f.t.Helper()
	h := f.headers(nil)
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
		h["Content-Type"] = "application/x-www-form-urlencoded"
	}
	r := testutil.ServeHTTP(f.t, f.handler, method, path, body, h)
	if r.Code != want {
		f.t.Fatalf("%s %s: got %d %s, want %d", method, path, r.Code, r.Body, want)
	}
	return r.Body.Bytes()
}

func (f *collectFixture) collect(form url.Values) []collectionSummary {
	f.t.Helper()
	var out struct{ Collections []collectionSummary }
	if err := json.Unmarshal(f.call(http.MethodPost, "/api/collect", form, http.StatusAccepted), &out); err != nil {
		f.t.Fatal(err)
	}
	return out.Collections
}

func (f *collectFixture) wait(id string, ok func(collectionSummary) bool) collectionSummary {
	f.t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for {
		var s collectionSummary
		if err := json.Unmarshal(f.call(http.MethodGet, "/api/collect/"+id, nil, http.StatusOK), &s); err != nil {
			f.t.Fatal(err)
		}
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("collection did not reach the expected state: %+v %+v", s.CrawlJob, s)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func hasStatus(status string) func(collectionSummary) bool {
	return func(s collectionSummary) bool { return s.Status == status }
}

func collectSite(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if to, ok := strings.CutPrefix(body, "redirect:"); ok {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		if strings.HasPrefix(body, "<html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		_, _ = io.WriteString(w, strings.ReplaceAll(body, "ORIGIN", "http://"+r.Host))
	}))
	t.Cleanup(site.Close)
	return site
}

func collectPage(title, body string) string {
	return "<html><head><title>" + title + "</title></head><body><article><h2>Section</h2><p>" + strings.Repeat("Coherence and grace in physics. ", 12) + body + "</p></article></body></html>"
}

func gzipped(s string) string {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, _ = io.WriteString(z, s)
	_ = z.Close()
	return b.String()
}

func TestCollectWholeSiteAndExportMarkdown(t *testing.T) {
	f := newCollectFixture(t)
	elsewhere := collectSite(t, map[string]string{"/x": collectPage("Elsewhere", "")})
	outside := strings.Replace(elsewhere.URL, "127.0.0.1", "localhost", 1) + "/x"
	site := collectSite(t, map[string]string{
		"/":           collectPage("Home", `<a href="/">Home</a> <a href="ORIGIN">Home</a> <a href="/a?utm_source=x#top">A</a> <a href="/pic.JPG">P</a> <a href="/gone">G</a> <a href="`+outside+`">E</a> <a href="/moved">M</a> <a href="/away">W</a>`),
		"/a":          collectPage("Λόγος & a/b?", `<strong>bold</strong> <a href="/b">next</a>`),
		"/b":          collectPage("Λόγος & a/b?", "second"),
		"/moved":      "redirect:/b",
		"/away":       "redirect:" + outside,
		"/robots.txt": "User-agent: *\nDisallow:\nSitemap: ORIGIN/index.xml\n",
		"/index.xml":  `<sitemapindex><sitemap><loc>ORIGIN/map.gz</loc></sitemap></sitemapindex>`,
		"/hidden":     collectPage("Only in the sitemap", ""),
		"/pic.JPG":    "not a page",
	})
	// ORIGIN cannot be replaced inside gzip data, so build that file afterwards.
	mapFile := gzipped("<urlset><url><loc>" + site.URL + "/hidden</loc></url><url><loc>" + outside + "</loc></url></urlset>")
	inner := site.Config.Handler
	site.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/map.gz" {
			_, _ = io.WriteString(w, mapFile)
			return
		}
		inner.ServeHTTP(w, r)
	})

	jobs := f.collect(url.Values{"urls": {site.URL}, "mode": {"site"}, "label": {"Logos"}})
	if len(jobs) != 1 {
		t.Fatalf("got %d collections, want 1", len(jobs))
	}
	id := jobs[0].ID
	// Asking again while it runs joins the same collection.
	if again := f.collect(url.Values{"urls": {site.URL + "/a"}, "mode": {"site"}}); again[0].ID != id {
		t.Fatalf("a second request started another crawl")
	}
	s := f.wait(id, hasStatus(model.CrawlJobCompleted))
	if s.Pending != 0 || s.Failed != 2 {
		t.Fatalf("unexpected counts: %+v", s)
	}
	for _, e := range s.Errors {
		if !strings.Contains(e.Error, "404") && !strings.Contains(e.Error, "another site") {
			t.Fatalf("unexpected failure %+v", e)
		}
	}
	if f.idx.GetByURLAndUser(outside, 0) != nil {
		t.Fatal("the crawl left the site")
	}
	if d := f.idx.GetByURLAndUser(site.URL+"/hidden", 0); d == nil || d.Label != "Logos" {
		t.Fatalf("sitemap page was not collected: %+v", d)
	}

	raw := f.call(http.MethodGet, "/api/collect/"+id+"/export", nil, http.StatusOK)
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(r)
		files[file.Name] = string(text)
	}
	if len(files) != 5 {
		t.Fatalf("got %d files, want 4 pages and the contents: %v", len(files), files)
	}
	page := files["Λόγος & a b.md"]
	for _, want := range []string{"---\ntitle: \"Λόγος & a/b?\"\nsource: \"" + site.URL + "/a\"", "label: \"Logos\"", "## Section", "**bold**", "](" + site.URL + "/b)"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q:\n%s", want, page)
		}
	}
	if files["Λόγος & a b 2.md"] == "" || !strings.Contains(files["_Contents.md"], "- [[Λόγος & a b 2]]") {
		t.Fatalf("pages with the same title are not kept apart: %v", files)
	}
	single := string(f.call(http.MethodGet, "/api/collect/"+id+"/export?format=single", nil, http.StatusOK))
	if strings.Count(single, "\nSource: <") != 4 {
		t.Fatalf("single file export is incomplete:\n%s", single)
	}

	f.call(http.MethodPost, "/api/collect/"+id+"/delete", nil, http.StatusOK)
	f.call(http.MethodGet, "/api/collect/"+id, nil, http.StatusNotFound)
	if f.idx.GetByURLAndUser(site.URL+"/hidden", 0) == nil {
		t.Fatal("deleting the collection removed its pages from the index")
	}
}

func TestCollectSurvivesRestartPauseAndLimit(t *testing.T) {
	f := newCollectFixture(t)
	pages := map[string]string{}
	for i := range 8 {
		pages[fmt.Sprintf("/%d", i)] = collectPage(fmt.Sprintf("Page %d", i), fmt.Sprintf(`<a href="/%d">next</a>`, i+1))
	}
	delete(pages, "/7")
	site := collectSite(t, pages)
	id := f.collect(url.Values{"urls": {site.URL + "/0"}, "mode": {"site"}, "max_pages": {"5"}})[0].ID

	f.wait(id, func(s collectionSummary) bool { return s.Done >= 1 })
	var paused collectionSummary
	if err := json.Unmarshal(f.call(http.MethodPost, "/api/collect/"+id+"/pause", nil, http.StatusOK), &paused); err != nil {
		t.Fatal(err)
	}
	if paused.Status != model.CrawlJobPaused || paused.Pending == 0 {
		t.Fatalf("not paused: %+v", paused)
	}
	f.call(http.MethodPost, "/api/collect/"+id+"/resume", nil, http.StatusOK)
	f.wait(id, func(s collectionSummary) bool { return s.Status == model.CrawlJobRunning && s.Done > paused.Done })

	f.stop()
	job, err := model.GetCrawlJob(id)
	if err != nil || job.Status != model.CrawlJobQueued {
		t.Fatalf("a stopped server must leave the collection queued: %+v %v", job, err)
	}
	cfg := testutil.Config(t)
	f.start(func(ctx context.Context) { runCollections(ctx, cfg, f.idx) })
	if s := f.wait(id, hasStatus(model.CrawlJobLimit)); s.Done != 5 || s.Pending != 1 {
		t.Fatalf("page limit: %+v", s)
	}
	f.call(http.MethodPost, "/api/collect/"+id+"/resume", nil, http.StatusOK)
	if s := f.wait(id, hasStatus(model.CrawlJobCompleted)); s.Done != 7 || s.Failed != 1 {
		t.Fatalf("after continuing: %+v", s)
	}
}

func TestCollectBacksOffAndResumesWhenSiteRefuses(t *testing.T) {
	previous := collectBackoff
	collectBackoff = []time.Duration{10 * time.Millisecond}
	f := newCollectFixture(t)
	t.Cleanup(func() { f.stop(); collectBackoff = previous })
	var open atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !open.Load() {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, collectPage("Open", ""))
	}))
	defer site.Close()
	id := f.collect(url.Values{"urls": {site.URL + "/p"}, "mode": {"links"}})[0].ID
	if s := f.wait(id, hasStatus(model.CrawlJobBlocked)); s.Pending != 1 || s.Error == "" {
		t.Fatalf("refused page must stay queued: %+v", s)
	}
	f.call(http.MethodGet, "/api/collect/"+id+"/export", nil, http.StatusNotFound)
	open.Store(true)
	f.call(http.MethodPost, "/api/collect/"+id+"/resume", nil, http.StatusOK)
	if s := f.wait(id, hasStatus(model.CrawlJobCompleted)); s.Done != 1 {
		t.Fatalf("after resuming: %+v", s)
	}
}

func TestCollectKeepsSavedCopyAndDoesNotFollowListedLinks(t *testing.T) {
	f := newCollectFixture(t)
	site := collectSite(t, map[string]string{
		"/saved": collectPage("Server copy", ""),
		"/new":   collectPage("New", `<a href="/other">other</a>`),
		"/other": collectPage("Other", ""),
	})
	saved := &document.Document{URL: site.URL + "/saved", Title: "Browser copy", Text: "subscriber text"}
	if err := f.idx.Add(saved); err != nil {
		t.Fatal(err)
	}
	id := f.collect(url.Values{"urls": {site.URL + "/saved\n" + site.URL + "/new"}, "mode": {"links"}})[0].ID
	if s := f.wait(id, hasStatus(model.CrawlJobCompleted)); s.Done != 2 {
		t.Fatalf("%+v", s)
	}
	if d := f.idx.GetByURLAndUser(site.URL+"/saved", 0); d == nil || d.Title != "Browser copy" {
		t.Fatalf("the saved copy was replaced: %+v", d)
	}
	if f.idx.GetByURLAndUser(site.URL+"/other", 0) != nil {
		t.Fatal("a list of links must not be followed further")
	}
}

func TestCollectInput(t *testing.T) {
	if got := withSchemes("example.com\nhttps://a.example/x\n www.plato.stanford.edu/entries \nnot a link\nend."); got !=
		"https://example.com\nhttps://a.example/x\nhttps://www.plato.stanford.edu/entries\nnot a link\nend." {
		t.Fatalf("got %q", got)
	}
	f := newCollectFixture(t)
	f.stop() // Only the queue matters here; nothing may be fetched.
	jobs := f.collect(url.Values{"urls": {"https://WWW.One.example/a https://one.example/b\nhttps://two.example"}, "mode": {"site"}})
	if len(jobs) != 2 || jobs[0].Pending != 2 {
		t.Fatalf("links must be grouped by site: %+v", jobs)
	}
	f.call(http.MethodPost, "/api/collect", url.Values{"urls": {"nothing"}, "mode": {"site"}}, http.StatusBadRequest)
	f.call(http.MethodPost, "/api/collect", url.Values{"urls": {"https://a.example"}}, http.StatusBadRequest)
	f.call(http.MethodPost, "/api/collect", url.Values{"urls": {"https://a.example"}, "mode": {"site"}, "max_pages": {"0"}}, http.StatusBadRequest)
	r := testutil.ServeHTTP(t, f.handler, http.MethodGet, "/api/collect", nil, nil)
	if r.Code == http.StatusOK {
		t.Fatal("collections must need the access token")
	}
	other, err := newCollection(model.CollectionLinks, "", 7, collectLinkRules(), []string{"https://private.example"})
	if err != nil {
		t.Fatal(err)
	}
	f.call(http.MethodGet, "/api/collect/"+other.ID, nil, http.StatusNotFound)
}
