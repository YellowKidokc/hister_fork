// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/asciimoo/nogon/internal/research"
	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/model"
)

func TestParseLinkTextKeepsWholeURLs(t *testing.T) {
	got := research.LinksInText("\ufeffhttps://en.wikipedia.org/wiki/Grace_(theology)\n" +
		"https://en.wikipedia.org/wiki/Paris,_Texas\n" +
		"(see https://en.wikipedia.org/wiki/Logos_(Christianity)), [x](https://a.example/md)\n" +
		"https://b.example/1,https://b.example/2, https://b.example/3")
	want := []string{
		"https://en.wikipedia.org/wiki/Grace_(theology)",
		"https://en.wikipedia.org/wiki/Paris,_Texas",
		"https://en.wikipedia.org/wiki/Logos_(Christianity)",
		"https://a.example/md",
		"https://b.example/1", "https://b.example/2", "https://b.example/3",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestResearchUploadIndexesHTML(t *testing.T) {
	f := newResearchFixture(t)
	job := f.createJob("HTML")
	_, s := f.upload(job.ID, uploadFile{"a.html", "a.html", "<html><head><title>Saved page</title></head><body><p>Negentropic grace</p><script>hiddenscript()</script></body></html>"})
	if len(s) != 1 || s[0].Status != model.ResearchSourceIndexed {
		t.Fatalf("HTML upload: %+v", s[0])
	}
	hits := f.search(job.ID, "negentropic")
	if len(hits) != 1 || hits[0].Title != "Saved page" || strings.Contains(hits[0].Snippet, "hiddenscript") {
		t.Fatalf("hits %+v", hits)
	}
}

func TestResearchReuploadAfterDeletionIsSearchable(t *testing.T) {
	idx, f := newResearchFixtureWithIndex(t)
	job := f.createJob("Deleted")
	file := uploadFile{"n.txt", "n.txt", "a recoverable negentropic note"}
	f.upload(job.ID, file)
	u := researchIndexURL(sha(file.content), file.name)
	if err := idx.Delete(document.GetDocID(job.UserID, u)); err != nil {
		t.Fatal(err)
	}
	_, s := f.upload(job.ID, file)
	if s[0].Status != model.ResearchSourceIndexed || len(f.search(job.ID, "negentropic")) != 1 {
		t.Fatalf("receipt says %q but the document is not searchable", s[0].Status)
	}
}

func TestTruncateKeepsValidUTF8(t *testing.T) {
	if got := truncate("λόγος", 3); !utf8.ValidString(got) || got != "λ" {
		t.Fatalf("%q", got)
	}
}
