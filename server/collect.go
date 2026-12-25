// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/crawler"
	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/extractor"
	"github.com/asciimoo/nogon/server/indexer"
	"github.com/asciimoo/nogon/server/model"

	"github.com/rs/zerolog/log"
)

// Collections fetch whole websites or lists of links in the background. They
// are stored crawl jobs: a restart or a settings change interrupts them, and
// they continue with the next unfetched page afterwards.

const (
	collectMaxLinks     = 50000
	collectMaxSites     = 200
	collectDefaultPages = 5000
	collectMaxPages     = 100000
	collectParallel     = 4 // collections fetched at the same time
	collectPageTimeout  = 90 * time.Second
	collectShownErrors  = 100
)

// collectBackoff is how long a crawl waits when a site refuses requests.
var collectBackoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

// collectAssets matches links to files that are never web pages.
const collectAssets = `(?i)^[^?#]*\.(jpe?g|png|gif|webp|svg|ico|avif|bmp|css|js|mjs|json|xml|rss|atom|woff2?|ttf|eot|mp3|mp4|m4a|m4v|webm|ogg|wav|avi|mov|zip|gz|tgz|rar|7z|dmg|exe|iso)([?#]|$)`

type runningCollection struct {
	cancel context.CancelFunc
	pause  bool
	done   chan struct{}
}

// collections holds the crawls running in this process. The queue is in the database.
var collections = struct {
	sync.Mutex
	running map[string]*runningCollection
	wake    chan struct{}
}{running: map[string]*runningCollection{}, wake: make(chan struct{}, 1)}

type collectionSummary struct {
	*model.CrawlJob
	MaxPages int              `json:"max_pages,omitempty"`
	Pending  int64            `json:"pending"`
	Done     int64            `json:"done"`
	Failed   int64            `json:"failed"`
	Skipped  int64            `json:"skipped"`
	Errors   []collectionFail `json:"errors,omitempty"`
}

type collectionFail struct {
	URL   string `json:"url"`
	Error string `json:"error"`
}

func init() {
	Endpoints = append(Endpoints,
		&Endpoint{
			Name:         "Start collection",
			Path:         "/api/collect",
			Method:       POST,
			CSRFRequired: true,
			BodyLimit:    func(*config.Config) int64 { return linkImportMaxBytes + 1<<20 },
			Handler:      serveStartCollection,
			Description:  "Fetch and index whole websites or a list of links in the background. Form fields: 'urls' (text), 'file' (.txt, .csv, .tsv or .xlsx), 'mode' ('site' follows links within each site, 'links' fetches only the given pages), optional 'label' and 'max_pages' (per site).",
		},
		&Endpoint{
			Name:        "List collections",
			Path:        "/api/collect",
			Method:      GET,
			NoStore:     true,
			Handler:     serveCollections,
			Description: "List the caller's collections with progress counts",
		},
		&Endpoint{
			Name:        "Get collection",
			Path:        "/api/collect/{id}",
			Method:      GET,
			NoStore:     true,
			Handler:     serveCollection,
			Description: "Progress of one collection and its first failed pages",
		},
		&Endpoint{
			Name:        "Export collection",
			Path:        "/api/collect/{id}/export",
			Method:      GET,
			NoStore:     true,
			Handler:     serveCollectionExport,
			Description: "Download the collected pages as Markdown: a ZIP with one file per page, or one file with format=single",
			Args: []*EndpointArg{
				{Name: "format", Type: "string", Description: "'zip' (default) or 'single'"},
			},
		},
		&Endpoint{
			Name:         "Pause collection",
			Path:         "/api/collect/{id}/pause",
			Method:       POST,
			CSRFRequired: true,
			Handler:      servePauseCollection,
			Description:  "Stop a collection; resuming continues with the next page",
		},
		&Endpoint{
			Name:         "Resume collection",
			Path:         "/api/collect/{id}/resume",
			Method:       POST,
			CSRFRequired: true,
			Handler:      serveResumeCollection,
			Description:  "Continue a stopped collection and retry its failed pages. A collection that reached its page limit gets the same number of pages again.",
		},
		&Endpoint{
			Name:         "Delete collection",
			Path:         "/api/collect/{id}/delete",
			Method:       POST,
			CSRFRequired: true,
			Handler:      serveDeleteCollection,
			Description:  "Stop a collection and remove it from the list. Indexed pages stay in the index.",
		},
	)
}

var bareSite = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}(?::\d+)?(?:/\S*)?$`)

// withSchemes lets people type example.com on a line of its own.
func withSchemes(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line = strings.TrimSpace(line); bareSite.MatchString(line) {
			lines[i] = "https://" + line
		}
	}
	return strings.Join(lines, "\n")
}

// siteDomain is the domain a site crawl stays on, with its subdomains.
func siteDomain(u *url.URL) string {
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

func serveStartCollection(c *webContext) {
	if !canWrite(c) {
		serve403(c)
		return
	}
	reject := func(message string) { http.Error(c.Response, message, http.StatusBadRequest) }
	if err := c.Request.ParseMultipartForm(linkImportMaxBytes); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		reject("invalid upload: " + err.Error())
		return
	}
	mode := c.Request.FormValue("mode")
	if mode != model.CollectionSites && mode != model.CollectionLinks {
		reject("mode must be 'site' or 'links'")
		return
	}
	c.Request.Form.Set("urls", withSchemes(c.Request.FormValue("urls")))
	links, err := collectImportLinks(c.Request, collectMaxLinks)
	if err != nil {
		reject(err.Error())
		return
	}
	label := strings.TrimSpace(c.Request.FormValue("label"))
	if len(label) > linkImportMaxLabel {
		reject("label exceeds 200 characters")
		return
	}
	pages := collectDefaultPages
	if v := c.Request.FormValue("max_pages"); v != "" {
		if pages, err = strconv.Atoi(v); err != nil || pages < 1 || pages > collectMaxPages {
			reject(fmt.Sprintf("max_pages must be between 1 and %d", collectMaxPages))
			return
		}
	}

	type group struct {
		domain string
		urls   []string
	}
	var groups []*group
	if mode == model.CollectionLinks {
		groups = []*group{{urls: links}}
	} else {
		byDomain := map[string]*group{}
		for _, link := range links {
			u, err := url.Parse(link)
			if err != nil {
				continue
			}
			u.Fragment, u.Host = "", strings.ToLower(u.Host)
			if u.Path == "" {
				u.Path = "/"
			}
			domain := siteDomain(u)
			if byDomain[domain] == nil {
				byDomain[domain] = &group{domain: domain}
				groups = append(groups, byDomain[domain])
			}
			byDomain[domain].urls = append(byDomain[domain].urls, u.String())
		}
		if len(groups) > collectMaxSites {
			reject(fmt.Sprintf("too many sites: %d (limit %d at a time)", len(groups), collectMaxSites))
			return
		}
	}

	userID := submittedDocumentUserID(c)
	existing, err := model.ListCollections(userID)
	if err != nil {
		serveCollectError(c, err)
		return
	}
	out := []collectionSummary{}
	for _, g := range groups {
		job := activeSiteCollection(existing, g.domain)
		if job != nil {
			// The site is already being collected; only add the new addresses.
			err = model.BulkInsertCrawlURLs(job.ID, g.urls, 0)
		} else {
			rules := collectLinkRules()
			if mode == model.CollectionSites {
				rules = &crawler.ValidatorRules{MaxLinks: pages, AllowedDomains: []string{g.domain}, ExcludePatterns: []string{collectAssets}}
			}
			job, err = newCollection(mode, label, userID, rules, g.urls)
		}
		if err != nil {
			serveCollectError(c, err)
			return
		}
		out = append(out, summarizeCollection(job))
	}
	wakeCollections()
	c.JSONStatus(http.StatusAccepted, map[string]any{"collections": out})
}

func collectLinkRules() *crawler.ValidatorRules { return &crawler.ValidatorRules{NoDepth: true} }

func newCollection(kind, label string, userID uint, rules *crawler.ValidatorRules, urls []string) (*model.CrawlJob, error) {
	id, err := model.GenerateCrawlJobID()
	if err != nil {
		return nil, err
	}
	encoded, err := crawler.MarshalValidatorRules(rules)
	if err != nil {
		return nil, err
	}
	job := &model.CrawlJob{
		ID: id, StartURL: urls[0], ValidatorRules: encoded, Label: label,
		Status: model.CrawlJobQueued, Kind: kind, UserID: userID,
	}
	return job, model.CreateCollection(job, urls)
}

func activeSiteCollection(jobs []*model.CrawlJob, domain string) *model.CrawlJob {
	for _, j := range jobs {
		if j.Kind != model.CollectionSites || (j.Status != model.CrawlJobQueued && j.Status != model.CrawlJobRunning) {
			continue
		}
		if u, err := url.Parse(j.StartURL); err == nil && siteDomain(u) == domain {
			return j
		}
	}
	return nil
}

func serveCollectError(c *webContext, err error) {
	log.Error().Err(err).Msg("collection request failed")
	serve500(c)
}

func summarizeCollection(job *model.CrawlJob) collectionSummary {
	s := collectionSummary{CrawlJob: job}
	if stats, err := model.GetCrawlJobStats(job.ID); err == nil {
		s.Pending, s.Done = stats.Pending+stats.InProgress, stats.Done
		s.Failed, s.Skipped = stats.Failed, stats.Skipped
	}
	if rules, err := crawler.UnmarshalValidatorRules(job.ValidatorRules); err == nil {
		s.MaxPages = rules.MaxLinks
	}
	return s
}

// collectionForCaller answers the request itself when it returns nil.
func collectionForCaller(c *webContext) *model.CrawlJob {
	if !canWrite(c) {
		serve403(c)
		return nil
	}
	job, err := model.GetCollection(c.Request.PathValue("id"), submittedDocumentUserID(c))
	if err != nil {
		serveCollectError(c, err)
		return nil
	}
	if job == nil {
		http.Error(c.Response, "collection not found", http.StatusNotFound)
	}
	return job
}

func serveCollections(c *webContext) {
	if !canWrite(c) {
		serve403(c)
		return
	}
	jobs, err := model.ListCollections(submittedDocumentUserID(c))
	if err != nil {
		serveCollectError(c, err)
		return
	}
	out := make([]collectionSummary, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, summarizeCollection(j))
	}
	c.JSON(map[string]any{"collections": out})
}

func serveCollection(c *webContext) {
	job := collectionForCaller(c)
	if job == nil {
		return
	}
	s := summarizeCollection(job)
	failed, err := model.ListCrawlURLs(job.ID, model.CrawlURLFailed, collectShownErrors)
	if err != nil {
		serveCollectError(c, err)
		return
	}
	for _, f := range failed {
		s.Errors = append(s.Errors, collectionFail{URL: f.URL, Error: f.Error})
	}
	c.JSON(s)
}

func servePauseCollection(c *webContext) {
	job := collectionForCaller(c)
	if job == nil {
		return
	}
	if err := stopCollection(c.Request.Context(), job.ID); err != nil {
		serveCollectError(c, err)
		return
	}
	serveCollectionState(c, job)
}

func serveResumeCollection(c *webContext) {
	job := collectionForCaller(c)
	if job == nil {
		return
	}
	collections.Lock()
	err := func() error {
		// Read the state again: the crawl may have ended since the first read.
		fresh, err := model.GetCrawlJob(job.ID)
		if err != nil || fresh == nil || collections.running[job.ID] != nil || fresh.Status == model.CrawlJobQueued {
			return err
		}
		if fresh.Status == model.CrawlJobLimit {
			rules, err := crawler.UnmarshalValidatorRules(fresh.ValidatorRules)
			if err != nil {
				return err
			}
			rules.MaxLinks += collectDefaultPages
			encoded, err := crawler.MarshalValidatorRules(rules)
			if err != nil {
				return err
			}
			if err := model.SetCollectionRules(job.ID, encoded); err != nil {
				return err
			}
		}
		if err := model.RetryFailedCrawlURLs(job.ID); err != nil {
			return err
		}
		return model.SetCollectionStatus(job.ID, model.CrawlJobQueued, "")
	}()
	collections.Unlock()
	if err != nil {
		serveCollectError(c, err)
		return
	}
	wakeCollections()
	serveCollectionState(c, job)
}

func serveDeleteCollection(c *webContext) {
	job := collectionForCaller(c)
	if job == nil {
		return
	}
	err := stopCollection(c.Request.Context(), job.ID)
	if err == nil {
		err = model.DeleteCrawlJob(job.ID)
	}
	if err != nil {
		serveCollectError(c, err)
		return
	}
	c.JSON(map[string]bool{"deleted": true})
}

func serveCollectionState(c *webContext, job *model.CrawlJob) {
	fresh, err := model.GetCrawlJob(job.ID)
	if err != nil || fresh == nil {
		serveCollectError(c, errors.Join(err, errors.New("collection is gone")))
		return
	}
	c.JSON(summarizeCollection(fresh))
}

// stopCollection pauses an unfinished collection and waits for its crawl to end.
func stopCollection(ctx context.Context, id string) error {
	collections.Lock()
	run := collections.running[id]
	if run == nil {
		defer collections.Unlock()
		job, err := model.GetCrawlJob(id)
		if err != nil || job == nil || job.Status != model.CrawlJobQueued {
			return err
		}
		return model.SetCollectionStatus(id, model.CrawlJobPaused, "")
	}
	run.pause = true
	run.cancel()
	collections.Unlock()
	select {
	case <-run.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wakeCollections() {
	select {
	case collections.wake <- struct{}{}:
	default:
	}
}

// runCollections works through the queue until ctx ends, which happens when
// the server stops or reloads its settings.
func runCollections(ctx context.Context, cfg *config.Config, idx *indexer.Indexer) {
	var crawls sync.WaitGroup
	defer crawls.Wait()
	if err := model.RequeueUnfinishedCollections(); err != nil {
		log.Error().Err(err).Msg("failed to resume collections")
	}
	for {
		for startNextCollection(ctx, cfg, idx, &crawls) {
		}
		select {
		case <-ctx.Done():
			return
		case <-collections.wake:
		case <-time.After(time.Minute):
		}
	}
}

func startNextCollection(parent context.Context, cfg *config.Config, idx *indexer.Indexer, crawls *sync.WaitGroup) bool {
	collections.Lock()
	defer collections.Unlock()
	if parent.Err() != nil || len(collections.running) >= collectParallel {
		return false
	}
	job, err := model.NextQueuedCollection()
	if err != nil || job == nil {
		if err != nil {
			log.Error().Err(err).Msg("failed to read the collection queue")
		}
		return false
	}
	if err := model.SetCollectionStatus(job.ID, model.CrawlJobRunning, ""); err != nil {
		log.Error().Err(err).Str("collection", job.ID).Msg("failed to start collection")
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	run := &runningCollection{cancel: cancel, done: make(chan struct{})}
	collections.running[job.ID] = run
	crawls.Go(func() {
		err := crawlCollection(ctx, cfg, idx, job)
		finishCollection(job.ID, run, err, ctx.Err() != nil)
		cancel()
		close(run.done)
		wakeCollections()
	})
	return true
}

func finishCollection(id string, run *runningCollection, err error, stopped bool) {
	collections.Lock()
	defer collections.Unlock()
	delete(collections.running, id)
	job, loadErr := model.GetCrawlJob(id)
	if loadErr != nil || job == nil {
		log.Error().Err(loadErr).Str("collection", id).Msg("failed to record the end of a collection")
		return
	}
	status, message := model.CrawlJobCompleted, ""
	switch {
	case job.Status == model.CrawlJobCompleted:
	case run.pause:
		status = model.CrawlJobPaused
	case stopped:
		status = model.CrawlJobQueued
	case errors.Is(err, crawler.ErrRateLimited):
		status, message = model.CrawlJobBlocked, err.Error()
	case err != nil:
		status, message = model.CrawlJobError, err.Error()
	default: // The crawler stopped by itself with pages left.
		status = model.CrawlJobLimit
	}
	if err := model.SetCollectionStatus(id, status, message); err != nil {
		log.Error().Err(err).Str("collection", id).Msg("failed to record the end of a collection")
	}
	log.Info().Str("collection", id).Str("status", status).Msg("collection stopped")
}

func collectionRules(cfg *config.Config, userID uint) (*config.Rules, error) {
	if cfg.App.UserHandling && userID > 0 {
		return model.GetUserRules(userID)
	}
	return cfg.Rules, nil
}

func crawlCollection(ctx context.Context, cfg *config.Config, idx *indexer.Indexer, job *model.CrawlJob) error {
	limits, err := crawler.UnmarshalValidatorRules(job.ValidatorRules)
	if err != nil {
		return err
	}
	validator, err := crawler.NewValidator(limits)
	if err != nil {
		return err
	}
	rules, err := collectionRules(cfg, job.UserID)
	if err != nil {
		return fmt.Errorf("read rules: %w", err)
	}
	stats, err := model.GetCrawlJobStats(job.ID)
	if err != nil {
		return err
	}
	validator.SetVisited(int(stats.Done + stats.Failed))

	crawlCfg := cfg.Crawler
	crawlCfg.Delay = max(crawlCfg.Delay, 1) // Never hit a site without a pause.
	var robots *crawler.RobotsCache
	if !crawlCfg.NoRobots {
		if robots, err = crawler.NewRobotsCacheWithProxy(crawlCfg.UserAgent, crawlCfg.Proxy); err != nil {
			return err
		}
	}
	cr, err := crawler.NewPersistent(&crawlCfg, job.ID, robots,
		crawler.WithBackoff(collectBackoff...),
		crawler.WithSkipURLChecker(func(u string) (bool, error) {
			return cfg.IsSameHost(u) || rules.IsSkip(u), nil
		}))
	if err != nil {
		return fmt.Errorf("crawler unavailable: %w", err)
	}
	defer func() {
		if err := cr.Close(); err != nil {
			log.Warn().Err(err).Msg("collection: crawler close error")
		}
	}()
	if job.Kind == model.CollectionSites && stats.Done == 0 {
		if err := queueSitemap(ctx, &crawlCfg, job, limits); err != nil {
			return err
		}
	}
	return cr.Crawl(ctx, job.StartURL, validator, func(d *document.Document) error {
		return indexCollectedPage(ctx, cfg, idx, rules, limits, job, d)
	})
}

// queueSitemap adds the pages the site lists itself. The start address keeps
// its place at the front of the queue.
func queueSitemap(ctx context.Context, cfg *config.CrawlerConfig, job *model.CrawlJob, limits *crawler.ValidatorRules) error {
	start, err := url.Parse(job.StartURL)
	if err != nil {
		return err
	}
	var pages []string
	for _, page := range crawler.SitemapURLs(ctx, cfg, start.Scheme+"://"+start.Host, limits.MaxLinks) {
		if u, err := url.Parse(page); err == nil && onSite(u, limits) {
			u.Fragment = ""
			if u.Path == "" {
				u.Path = "/"
			}
			pages = append(pages, u.String())
		}
	}
	return model.BulkInsertCrawlURLs(job.ID, pages, 1)
}

func onSite(u *url.URL, limits *crawler.ValidatorRules) bool {
	host := strings.ToLower(u.Hostname())
	for _, d := range limits.AllowedDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return len(limits.AllowedDomains) == 0
}

func indexCollectedPage(parent context.Context, cfg *config.Config, idx *indexer.Indexer, rules *config.Rules, limits *crawler.ValidatorRules, job *model.CrawlJob, d *document.Document) error {
	u, err := url.Parse(d.URL)
	if err != nil {
		return err
	}
	if !onSite(u, limits) {
		return fmt.Errorf("redirected to another site: %s", u.Hostname())
	}
	if cfg.IsSameHost(d.URL) || rules.IsSkip(d.URL) {
		return errors.New("redirected to a page blocked by your skip rules")
	}
	ctx, cancel := context.WithTimeout(parent, collectPageTimeout)
	defer cancel()
	if err := d.ProcessContext(ctx, nil, extractor.ExtractContext); err != nil {
		return fmt.Errorf("could not read page: %w", err)
	}
	// Keep the copy that is already saved. It may come from the browser
	// extension, which can see more of a page than the server can.
	if idx.GetByURLAndUser(d.URL, job.UserID) != nil {
		return nil
	}
	d.Label = job.Label
	d.UserID = job.UserID
	if err := idx.AddContext(ctx, d, indexer.WithRules(rules)); err != nil {
		return fmt.Errorf("indexing failed: %w", err)
	}
	return nil
}
