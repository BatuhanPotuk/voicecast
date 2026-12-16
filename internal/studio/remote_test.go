package studio

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestImportURLRejectsInvalidScheme(t *testing.T) {
	s := &Service{}
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	for _, bad := range []string{"", "not a url", "file:///etc/passwd", "ftp://example.com/a.mp4"} {
		if _, err := s.ImportURL(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestParseAPIResponseFormats(t *testing.T) {
	// Standard JSON response (also Cobalt-compatible).
	u, title, headers, apiErr := parseAPIResponse([]byte(`{
		"status": "tunnel",
		"url": "https://cdn.example.com/video.mp4",
		"filename": "Sample Scene.mp4",
		"headers": {"X-Token": "abc"}
	}`))
	if apiErr != "" || u != "https://cdn.example.com/video.mp4" || title != "Sample Scene" || headers["X-Token"] != "abc" {
		t.Fatalf("unexpected parse: url=%q title=%q headers=%v err=%q", u, title, headers, apiErr)
	}

	// Nested data response.
	u, title, _, apiErr = parseAPIResponse([]byte(`{"data":{"downloadUrl":"https://cdn.example.com/clip.mp4","title":"Clip 1"}}`))
	if apiErr != "" || u != "https://cdn.example.com/clip.mp4" || title != "Clip 1" {
		t.Fatalf("unexpected nested parse: url=%q title=%q err=%q", u, title, apiErr)
	}

	// Error response.
	_, _, _, apiErr = parseAPIResponse([]byte(`{"status":"error","error":{"code":"error.api.link.invalid"}}`))
	if apiErr != "error.api.link.invalid" {
		t.Fatalf("expected error code, got %q", apiErr)
	}
}

func TestDownloadViaAPIJSONAndStream(t *testing.T) {
	payload := []byte("fake-mp4-bytes-for-download-check")
	var gotAuth, gotAPIKey, gotTarget string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/json":
			gotAuth = r.Header.Get("Authorization")
			gotAPIKey = r.Header.Get("X-API-Key")
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotTarget = req.URL
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"url":   srv.URL + "/file/video.mp4",
				"title": "Test Video",
			})
		case "/api/stream":
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Disposition", `attachment; filename="Direct Stream.mp4"`)
			w.Write(payload)
		case "/api/fail":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"unsupported link"}`))
		case "/file/video.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// JSON endpoint
	dir1 := t.TempDir()
	path1, title1, err := downloadViaAPI(t.Context(), srv.URL+"/api/json", "my-key", "https://youtube.com/watch?v=123", dir1, nil)
	if err != nil {
		t.Fatalf("json api failed: %v", err)
	}
	if gotAuth != "Bearer my-key" || gotAPIKey != "my-key" || gotTarget != "https://youtube.com/watch?v=123" {
		t.Fatalf("bad request to api: auth=%q key=%q target=%q", gotAuth, gotAPIKey, gotTarget)
	}
	if title1 != "Test Video" || filepath.Ext(path1) != ".mp4" {
		t.Fatalf("unexpected json result: path=%q title=%q", path1, title1)
	}
	if got, _ := os.ReadFile(path1); string(got) != string(payload) {
		t.Fatalf("downloaded bytes mismatch")
	}

	// Direct stream endpoint
	dir2 := t.TempDir()
	path2, title2, err := downloadViaAPI(t.Context(), srv.URL+"/api/stream", "Api-Key custom", "https://youtu.be/123", dir2, nil)
	if err != nil {
		t.Fatalf("stream api failed: %v", err)
	}
	if title2 != "Direct Stream" || filepath.Ext(path2) != ".mp4" {
		t.Fatalf("unexpected stream result: path=%q title=%q", path2, title2)
	}

	// Error endpoint
	if _, _, err := downloadViaAPI(t.Context(), srv.URL+"/api/fail", "", "https://youtu.be/bad", t.TempDir(), nil); err == nil {
		t.Fatalf("expected error from failing api")
	}
}

func TestImportURLViaExternalAPIJSONAndDirectStream(t *testing.T) {
	ffmpegOrSkip(t)

	// Build a small real audio file using ffmpeg so ImportURL runs end-to-end.
	samplePath := filepath.Join(t.TempDir(), "sample.wav")
	if err := ffmpeg("-f", "lavfi", "-i", "sine=frequency=440:duration=1.0", "-ar", "44100", "-ac", "2", samplePath); err != nil {
		t.Fatal(err)
	}
	sampleBytes, err := os.ReadFile(samplePath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. JSON API returning a download URL + title.
	var gotAuth, gotAPIKey, gotTarget string
	var mediaServer *httptest.Server
	mediaServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/resolve":
			gotAuth = r.Header.Get("Authorization")
			gotAPIKey = r.Header.Get("X-API-Key")
			var req struct {
				URL string `json:"url"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			gotTarget = req.URL
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"url":   mediaServer.URL + "/media/clip.wav",
				"title": "My YouTube Scene",
			})
		case "/api/stream":
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Disposition", `attachment; filename="Streamed Scene.wav"`)
			w.Write(sampleBytes)
		case "/media/clip.wav":
			w.Header().Set("Content-Type", "audio/wav")
			w.Write(sampleBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	s := &Service{}
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	settings := s.Settings()
	settings.MediaAPIURL = mediaServer.URL + "/api/resolve"
	settings.MediaAPIKey = "secret-token"
	if _, err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}

	proj, err := s.ImportURL("https://www.youtube.com/watch?v=dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("ImportURL via JSON API failed: %v", err)
	}
	if gotAuth != "Bearer secret-token" || gotAPIKey != "secret-token" {
		t.Fatalf("unexpected auth headers: auth=%q x-api-key=%q", gotAuth, gotAPIKey)
	}
	if gotTarget != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("unexpected target sent to API: %q", gotTarget)
	}
	if proj.Name != "My YouTube Scene" || proj.Duration < 0.8 {
		t.Fatalf("unexpected project: %+v", proj)
	}

	// 2. Direct binary stream response from the external API.
	settings.MediaAPIURL = mediaServer.URL + "/api/stream"
	if _, err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	proj2, err := s.ImportURL("https://youtu.be/abc123")
	if err != nil {
		t.Fatalf("ImportURL via direct stream API failed: %v", err)
	}
	if proj2.Name != "Streamed Scene" || proj2.Duration < 0.8 {
		t.Fatalf("unexpected streamed project: %+v", proj2)
	}

	// 3. Direct media URL without any API configured.
	settings.MediaAPIURL = ""
	settings.MediaAPIKey = ""
	if _, err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	proj3, err := s.ImportURL(mediaServer.URL + "/media/clip.wav")
	if err != nil {
		t.Fatalf("ImportURL direct media URL failed: %v", err)
	}
	if proj3.Name != "clip" || proj3.Duration < 0.8 {
		t.Fatalf("unexpected direct project: %+v", proj3)
	}
}
