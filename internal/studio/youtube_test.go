package studio

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtractYouTubeID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "dQw4w9WgXcQ"},
		{"https://youtu.be/dQw4w9WgXcQ?t=42", "dQw4w9WgXcQ"},
		{"https://www.youtube.com/shorts/dQw4w9WgXcQ", "dQw4w9WgXcQ"},
		{"https://m.youtube.com/watch?v=dQw4w9WgXcQ&list=PL123", "dQw4w9WgXcQ"},
		{"youtube.com/embed/dQw4w9WgXcQ", "dQw4w9WgXcQ"},
		{"https://example.com/video.mp4", ""},
		{"matrix lobby scene", ""},
	}
	for _, tc := range cases {
		if got := extractYouTubeID(tc.in); got != tc.want {
			t.Fatalf("extractYouTubeID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseISO8601Duration(t *testing.T) {
	if got := parseISO8601Duration("PT1H2M10S"); got != 3730 {
		t.Fatalf("got %v, want 3730", got)
	}
	if got := parseISO8601Duration("PT4M33S"); got != 273 {
		t.Fatalf("got %v, want 273", got)
	}
	if got := parseISO8601Duration("PT45S"); got != 45 {
		t.Fatalf("got %v, want 45", got)
	}
	if got := parseISO8601Duration("invalid"); got != 0 {
		t.Fatalf("got %v, want 0", got)
	}
}

func TestYouTubeLookupSearchAndURL(t *testing.T) {
	var seenSearchKey, seenVideosKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			seenSearchKey = r.URL.Query().Get("key")
			if r.URL.Query().Get("key") == "bad-key" {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error":{"message":"API key not valid.","errors":[{"reason":"keyInvalid"}]}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"id": map[string]string{"videoId": "dQw4w9WgXcQ"}},
					{"id": map[string]string{"videoId": "9bZkp7q19f0"}},
				},
			})
		case "/videos":
			seenVideosKey = r.URL.Query().Get("key")
			ids := strings.Split(r.URL.Query().Get("id"), ",")
			var items []map[string]any
			for _, id := range ids {
				items = append(items, map[string]any{
					"id": id,
					"snippet": map[string]any{
						"title":        "Title &amp; Scene " + id,
						"channelTitle": "Channel " + id,
						"publishedAt":  "2025-01-01T00:00:00Z",
						"thumbnails": map[string]any{
							"medium": map[string]string{"url": "https://img.example.com/" + id + ".jpg"},
						},
					},
					"contentDetails": map[string]string{"duration": "PT2M15S"},
				})
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prevBase := youtubeAPIBase
	youtubeAPIBase = srv.URL
	defer func() { youtubeAPIBase = prevBase }()

	t.Setenv("YOUTUBE_API_KEY", "")

	s := &Service{}
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	// Missing API key must be rejected.
	if s.HasYouTubeAPIKey() {
		t.Fatalf("expected HasYouTubeAPIKey=false")
	}
	if _, err := s.YouTubeLookup("matrix scene"); err == nil {
		t.Fatalf("expected error without API key")
	}

	// Save API key in Settings.
	settings := s.Settings()
	settings.YouTubeAPIKey = "AIzaTestKey123"
	if _, err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if !s.HasYouTubeAPIKey() {
		t.Fatalf("expected HasYouTubeAPIKey=true")
	}

	// 1. Search by keyword.
	found, err := s.YouTubeLookup("matrix scene")
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if seenSearchKey != "AIzaTestKey123" || seenVideosKey != "AIzaTestKey123" {
		t.Fatalf("unexpected api keys sent: %q %q", seenSearchKey, seenVideosKey)
	}
	if len(found) != 2 || found[0].ID != "dQw4w9WgXcQ" || found[0].Title != "Title & Scene dQw4w9WgXcQ" || found[0].Duration != 135 {
		t.Fatalf("unexpected search results: %+v", found)
	}

	// 2. Lookup by direct YouTube URL.
	byURL, err := s.YouTubeLookup("https://youtu.be/dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("url lookup failed: %v", err)
	}
	if len(byURL) != 1 || byURL[0].URL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("unexpected url lookup: %+v", byURL)
	}

	// 3. Invalid key error is reported cleanly.
	settings.YouTubeAPIKey = "bad-key"
	if _, err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	if _, err := s.YouTubeLookup("matrix"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "invalid") {
		t.Fatalf("expected invalid key error, got %v", err)
	}
}
