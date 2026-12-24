package research

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asciimoo/nogon/client"
)

func TestSlowIndexingIsRecordedAndDoesNotBlockQueue(t *testing.T) {
	s := testStore(t)
	j := mustJob(t, s)
	slow := ingest(t, s, j, "slow.txt", "slow document")
	fast := ingest(t, s, j, "fast.txt", "fast document")
	if err := s.Commit(context.Background(), j.ID, []Decision{{DocumentID: slow.DocumentID}, {DocumentID: fast.DocumentID}}); err != nil {
		t.Fatal(err)
	}
	index := func(ctx context.Context, d Document, _ string) error {
		if d.ID == slow.DocumentID {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, err := s.IndexOne(ctx, index)
		cancel()
		if err != nil {
			t.Errorf("attempt outcome was not stored: %v", err)
		}
	}
	var task Task
	if err := s.DB.First(&task, "document_id = ?", slow.DocumentID).Error; err != nil {
		t.Fatal(err)
	}
	if task.Attempts != 1 || task.Status != "retry" || task.Error == "" {
		t.Fatalf("timeout not recorded: %+v", task)
	}
	var doc Document
	if err := s.DB.First(&doc, "id = ?", fast.DocumentID).Error; err != nil || doc.Status != "indexed" {
		t.Fatalf("slow document blocked the queue: %v %q", err, doc.Status)
	}
}

func TestIngestAcceptsTextPostgresCannotStore(t *testing.T) {
	s := testStore(t)
	j := mustJob(t, s)
	r, err := s.Ingest(context.Background(), j.ID, "bad\x00na\xffme.html", "folder/bad\x00\xff.html", "file",
		strings.NewReader("<html><head><title>Grace\x00 and entropy</title></head><body>Body text</body></html>"))
	if err != nil {
		t.Fatal(err)
	}
	var doc Document
	if err := s.DB.First(&doc, "id = ?", r.DocumentID).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(doc.Title, "Grace") || strings.ContainsRune(doc.Title, 0) {
		t.Fatalf("title %q", doc.Title)
	}
}

func TestLegacyEncodingsAreExtracted(t *testing.T) {
	s := testStore(t)
	j := mustJob(t, s)
	for name, raw := range map[string]string{
		"old.html":    "<html><head><meta charset=\"iso-8859-1\"><title>Caf\xe9</title></head><body>Caf\xe9 theology</body></html>",
		"ansi.txt":    "Caf\xe9 \x93theology\x94",
		"utf16.txt":   "\xff\xfeC\x00a\x00f\x00\xe9\x00",
		"plainbom.md": "\ufeffCafé",
	} {
		r := ingest(t, s, j, name, raw)
		var doc Document
		if err := s.DB.First(&doc, "id = ?", r.DocumentID).Error; err != nil {
			t.Fatal(err)
		}
		text, _ := os.ReadFile(doc.TextPath)
		if doc.ExtractionError != "" || !strings.HasPrefix(strings.TrimSpace(string(text)), "Café") {
			t.Errorf("%s: %q %q", name, doc.ExtractionError, text)
		}
		stored, _ := os.ReadFile(doc.Path)
		if string(stored) != raw {
			t.Errorf("%s: original bytes changed", name)
		}
	}
	r := ingest(t, s, j, "image.txt", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff")
	var doc Document
	if err := s.DB.First(&doc, "id = ?", r.DocumentID).Error; err != nil || doc.ExtractionError == "" {
		t.Fatal("binary content was treated as text", err)
	}
}

func TestSpreadsheetURLsSurviveExcelExports(t *testing.T) {
	for name, tc := range map[string]struct{ file, raw string }{
		"utf-8 bom":   {"links.csv", "\ufeffhttps://example.com/one\r\nhttps://example.com/two\r\n"},
		"text list":   {"links.txt", "One https://example.com/one, then\nhttps://example.com/two\n"},
		"stray quote": {"links.csv", "The \"Logos\" paper,https://example.com/one\n5\" note,https://example.com/two\n"},
		"utf-16 tsv":  {"links.tsv", utf16LE("Title\tURL\nA\thttps://example.com/one\nB\thttps://example.com/two\n")},
	} {
		got, err := SpreadsheetURLs(tc.file, []byte(tc.raw))
		if err != nil || !slices.Equal(got, []string{"https://example.com/one", "https://example.com/two"}) {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

func utf16LE(s string) string {
	b := []byte{0xff, 0xfe}
	for _, r := range s {
		b = append(b, byte(r), byte(r>>8))
	}
	return string(b)
}

func TestImportURLUsesContentTypeAndIgnoresFragment(t *testing.T) {
	s := testStore(t)
	job := mustJob(t, s)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pdf/2401.12345":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = fmt.Fprint(w, "%PDF-1.4 broken")
		default:
			w.Header().Set("Content-Type", "Text/HTML; charset=utf-8")
			_, _ = fmt.Fprint(w, "<html><body><p>Section</p></body></html>")
		}
	}))
	defer source.Close()
	c := SourceHTTP([]string{"source.example"})
	c.Transport = sourceTransport{source.URL}
	api := &API{Store: s, Token: strings.Repeat("s", 32), URLHosts: []string{"source.example"}, SourceClient: c}
	server := httptest.NewServer(api.Handler())
	defer server.Close()
	fetch := func(raw string) Document {
		t.Helper()
		req, _ := http.NewRequest("POST", server.URL+"/v1/jobs/"+job.ID+"/url", strings.NewReader(`{"url":"`+raw+`"}`))
		req.Header.Set("Authorization", "Bearer "+api.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 201 {
			t.Fatalf("%s: %d %s", raw, resp.StatusCode, body)
		}
		var r Receipt
		_ = json.Unmarshal(body, &r)
		var doc Document
		if err := s.DB.First(&doc, "id = ?", r.DocumentID).Error; err != nil {
			t.Fatal(err)
		}
		return doc
	}
	if d := fetch("http://source.example/pdf/2401.12345"); !strings.HasSuffix(d.Name, ".pdf") || !strings.Contains(d.ExtractionError, "pdf") {
		t.Errorf("PDF without an extension was not parsed as a PDF: %q %q", d.Name, d.ExtractionError)
	}
	if d := fetch("http://source.example/entries/grace/#section-2"); !strings.HasSuffix(d.Name, ".html") || d.ExtractionError != "" {
		t.Errorf("%q %q", d.Name, d.ExtractionError)
	}
}

func TestClassifierIsOnlyOfferedCategoriesItMayPropose(t *testing.T) {
	s := testStore(t)
	j := mustJob(t, s)
	r := ingest(t, s, j, "a.txt", "some text")
	var system string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string }
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		system = body.Messages[0].Content
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"proposals\":[]}"}}]}`)
	}))
	defer model.Close()
	if err := s.Classify(context.Background(), j.ID, r.DocumentID, &Classifier{BaseURL: model.URL, Model: "m", HTTP: model.Client()}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(system, `"physics"`) {
		t.Fatal("catalog missing")
	}
	for _, id := range []string{"canon", "road", "series", "archive", "inbox", "workbench"} {
		if strings.Contains(system, `"id":"`+id+`"`) {
			t.Errorf("model is offered %q, which is always rejected", id)
		}
	}
}

func TestJobWithoutCategoriesReturnsList(t *testing.T) {
	s := testStore(t)
	j := mustJob(t, s)
	var stored Job
	if err := s.DB.First(&stored, "id = ?", j.ID).Error; err != nil {
		t.Fatal(err)
	}
	for _, job := range []Job{j, stored} {
		if b, _ := json.Marshal(job); !strings.Contains(string(b), `"categories":[]`) {
			t.Fatalf("clients expect a list: %s", b)
		}
	}
}

func TestRecommitRestoresDocumentDeletedFromIndex(t *testing.T) {
	s := testStore(t)
	writes := 0
	index := func(context.Context, Document, string) error { writes++; return nil }
	for range 2 {
		j := mustJob(t, s)
		r := ingest(t, s, j, "same.txt", "same bytes")
		if err := s.Commit(context.Background(), j.ID, []Decision{{DocumentID: r.DocumentID}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.IndexOne(context.Background(), index); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 2 {
		t.Fatalf("index writes = %d, want one per commit", writes)
	}
}

func TestSearchOnlyAsksForResearchDocuments(t *testing.T) {
	s := testStore(t)
	var query string
	nogon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"documents":[]}`)
	}))
	defer nogon.Close()
	api := &API{Store: s, Token: strings.Repeat("s", 32), Hister: client.New(nogon.URL)}
	req := httptest.NewRequest("GET", "/v1/search?q=grace+OR+entropy", nil)
	req.Header.Set("Authorization", "Bearer "+api.Token)
	w := httptest.NewRecorder()
	api.Handler().ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(query, "domain%3Atheophysics") {
		t.Fatalf("%d %q", w.Code, query)
	}
}

func TestReuploadRecoversEarlierExtractionFailure(t *testing.T) {
	s := testStore(t)
	j := mustJob(t, s)
	first := ingest(t, s, j, "old.dat", "Caf\xe9 theology")
	second := ingest(t, s, j, "old.txt", "Caf\xe9 theology")
	var doc Document
	if err := s.DB.First(&doc, "id = ?", first.DocumentID).Error; err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(doc.TextPath)
	if second.DocumentID != first.DocumentID || doc.ExtractionError != "" || string(text) != "Café theology" {
		t.Fatalf("%q %q %v", doc.ExtractionError, text, err)
	}
	if err := s.Commit(context.Background(), j.ID, []Decision{{DocumentID: doc.ID}}); err != nil {
		t.Fatal(err)
	}
}
