package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/asciimoo/nogon/config"
)

func TestSourceInboxReviewSendsOnlyMetadata(t *testing.T) {
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var payload struct {
			Model    string        `json:"model"`
			Messages []chatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if payload.Model != "test-model" || len(payload.Messages) != 2 || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request: %+v", payload)
			return
		}
		var input sourceInboxInput
		if err := json.Unmarshal([]byte(payload.Messages[1].Content), &input); err != nil ||
			input.URL != "https://example.invalid/post" || input.Title != "Mind and matter" || input.Note != "Read later" {
			t.Errorf("unexpected metadata: %+v, %v", input, err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"content": `{"suggestions":[{"tag":"Philosophy of Mind","reason":"The title compares mind and matter."}]}`},
		}}})
	}))
	defer provider.Close()
	t.Setenv("TP_AI_BASE_URL", provider.URL+"/v1")
	t.Setenv("TP_AI_MODEL", "test-model")
	for _, tc := range []struct {
		name, url string
		public    bool
		status    int
	}{
		{"valid", "https://example.invalid/post?secret=123#anchor", false, 200},
		{"invalid", "file:///private", false, 400},
		{"public denied", "https://example.invalid/post", true, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.App.Public = tc.public
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/source-inbox/suggest",
				strings.NewReader(`{"url":"`+tc.url+`","title":"Mind and matter","note":"Read later"}`))
			req.Header.Set("Origin", chromeExtensionOrigin)
			if !browserExtensionRequest(req) {
				t.Fatal("extension origin not recognized for source inbox")
			}
			serveSourceInboxSuggestions(&webContext{Request: req, Response: rec, Config: cfg})
			if rec.Code != tc.status {
				t.Fatalf("status %d, expected %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.status == 200 && !strings.Contains(rec.Body.String(), "Philosophy of Mind") {
				t.Fatalf("missing tag in %s", rec.Body.String())
			}
		})
	}
	if calls != 1 {
		t.Fatalf("provider received %d calls, expected one", calls)
	}
}

func TestParseSourceInboxSuggestions(t *testing.T) {
	for _, value := range []string{
		`{"suggestions":null}`,
		`{"suggestions":[{"tag":"x,y","reason":"invalid delimiter"}]}`,
		`{"suggestions":[{"tag":"Mind","reason":"one"},{"tag":"mind","reason":"two"}]}`,
		`{"suggestions":[{"tag":"x","reason":""}]}`,
	} {
		if _, ok := parseSourceInboxSuggestions(value); ok {
			t.Errorf("accepted invalid suggestions: %s", value)
		}
	}
	if tags, ok := parseSourceInboxSuggestions(`{"suggestions":[]}`); !ok || tags == nil || len(tags) != 0 {
		t.Fatalf("empty suggestions should be valid: %#v, %v", tags, ok)
	}
}
