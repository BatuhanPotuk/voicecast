package studio

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fastRetries(t *testing.T) {
	t.Helper()
	prev := retryBaseDelay
	retryBaseDelay = time.Millisecond
	t.Cleanup(func() { retryBaseDelay = prev })
}

func newTestTranslateService(t *testing.T, h http.Handler) (*Service, string) {
	t.Helper()
	fastRetries(t)
	var s Service
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	s.httpClient = &http.Client{Transport: handlerTransport{h: h}}

	id := "p-tr"
	dir, err := s.store.dir(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := &Project{
		ID:         id,
		Name:       "scene",
		Analyzed:   true,
		Language:   "en",
		Duration:   10,
		Characters: []Character{{ID: "c1", Name: "Alice"}, {ID: "c2", Name: "Bob"}},
		Lines: []Line{
			{ID: "l1", CharacterID: "c1", Start: 0, End: 2, Text: "Hello world"},
			{ID: "l2", CharacterID: "c2", Start: 2, End: 4, Text: "How are you?"},
			{ID: "l3", CharacterID: "c1", Start: 4, End: 5, Text: "   "},
		},
		Takes: []Take{},
	}
	if err := s.store.save(p); err != nil {
		t.Fatal(err)
	}
	return &s, id
}

func TestTranslateLinesGoogleBackupRetranslateAndRestore(t *testing.T) {
	var seenQueries []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		tl := r.URL.Query().Get("tl")
		seenQueries = append(seenQueries, tl+":"+q)
		_ = json.NewEncoder(w).Encode([]any{
			[]any{[]any{strings.ToUpper(tl) + ":" + q, q}},
		})
	})

	s, id := newTestTranslateService(t, handler)

	// 1) Translate all lines into Turkish.
	p, err := s.TranslateLines(id, nil, "tr", "google")
	if err != nil {
		t.Fatalf("TranslateLines failed: %v", err)
	}
	if got := p.line("l1"); got.Text != "TR:Hello world" || got.OriginalText != "Hello world" {
		t.Fatalf("l1 mismatch: %+v", got)
	}
	if got := p.line("l2"); got.Text != "TR:How are you?" || got.OriginalText != "How are you?" {
		t.Fatalf("l2 mismatch: %+v", got)
	}
	if got := p.line("l3"); got.OriginalText != "" {
		t.Fatalf("blank line must be skipped: %+v", got)
	}

	// 2) Re-translating l1 into German must read from OriginalText, not Turkish.
	p, err = s.TranslateLines(id, []string{"l1"}, "de", "google")
	if err != nil {
		t.Fatalf("re-translate failed: %v", err)
	}
	if got := p.line("l1"); got.Text != "DE:Hello world" || got.OriginalText != "Hello world" {
		t.Fatalf("l1 after re-translate: %+v", got)
	}
	if got := p.line("l2"); got.Text != "TR:How are you?" {
		t.Fatalf("l2 must stay untouched: %+v", got)
	}
	if len(seenQueries) != 3 || seenQueries[2] != "de:Hello world" {
		t.Fatalf("expected re-translation to read from OriginalText, got queries: %v", seenQueries)
	}

	// 3) SaveLine must preserve OriginalText when editing timing or text.
	edited := *p.line("l1")
	edited.Text = "Hallo Welt!"
	p, err = s.SaveLine(id, edited)
	if err != nil {
		t.Fatalf("SaveLine failed: %v", err)
	}
	if got := p.line("l1"); got.Text != "Hallo Welt!" || got.OriginalText != "Hello world" {
		t.Fatalf("SaveLine lost OriginalText: %+v", got)
	}

	// 4) Restore single line, then restore remaining.
	p, err = s.RestoreOriginalLines(id, []string{"l1"})
	if err != nil {
		t.Fatalf("RestoreOriginalLines l1 failed: %v", err)
	}
	if got := p.line("l1"); got.Text != "Hello world" || got.OriginalText != "" {
		t.Fatalf("l1 not restored: %+v", got)
	}
	if got := p.line("l2"); got.Text != "TR:How are you?" {
		t.Fatalf("l2 should still be translated: %+v", got)
	}

	p, err = s.RestoreOriginalLines(id, nil)
	if err != nil {
		t.Fatalf("RestoreOriginalLines all failed: %v", err)
	}
	if got := p.line("l2"); got.Text != "How are you?" || got.OriginalText != "" {
		t.Fatalf("l2 not restored: %+v", got)
	}
}

func TestTranslateProvidersDeepLLibreMyMemoryOpenAI(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Host == "api-free.deepl.com":
			if r.Header.Get("Authorization") != "DeepL-Auth-Key secret:fx" {
				http.Error(w, "bad key", http.StatusForbidden)
				return
			}
			var body struct {
				Text       []string `json:"text"`
				TargetLang string   `json:"target_lang"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			resp := struct {
				Translations []struct {
					Text string `json:"text"`
				} `json:"translations"`
			}{}
			for _, item := range body.Text {
				resp.Translations = append(resp.Translations, struct {
					Text string `json:"text"`
				}{Text: "DEEPL[" + body.TargetLang + "]:" + item})
			}
			_ = json.NewEncoder(w).Encode(resp)

		case r.URL.Host == "api.mymemory.translated.net":
			q := r.URL.Query().Get("q")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"responseStatus": 200,
				"responseData":   map[string]string{"translatedText": "MM:" + q},
			})

		case r.URL.Host == "localhost:5000" && r.URL.Path == "/translate":
			var body struct {
				Q string `json:"q"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]string{"translatedText": "LT:" + body.Q})

		case r.URL.Host == "localhost:11434" && r.URL.Path == "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]string{
							"content": "```json\n{\"translations\": [\"AI:Merhaba\", \"AI:Nasilsin?\"]}\n```",
						},
					},
				},
			})

		default:
			http.NotFound(w, r)
		}
	})

	s, id := newTestTranslateService(t, handler)

	// DeepL (auto-selects api-free.deepl.com for :fx key stored in 0600 file).
	if _, err := s.SetTranslateAPIKey("deepl", "secret:fx"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSettings(Settings{
		TranslateProvider:    "deepl",
		TranslateLibreURL:    "http://localhost:5000",
		TranslateOpenAIURL:   "http://localhost:11434/v1",
		TranslateOpenAIModel: "llama3.2",
	}); err != nil {
		t.Fatal(err)
	}
	p, err := s.TranslateLines(id, nil, "tr", "")
	if err != nil {
		t.Fatalf("deepl failed: %v", err)
	}
	if p.line("l1").Text != "DEEPL[TR]:Hello world" || p.line("l2").Text != "DEEPL[TR]:How are you?" {
		t.Fatalf("deepl mismatch: %+v", p.Lines)
	}

	// MyMemory (keyless).
	p, err = s.TranslateLines(id, []string{"l1"}, "tr", "mymemory")
	if err != nil {
		t.Fatalf("mymemory failed: %v", err)
	}
	if p.line("l1").Text != "MM:Hello world" {
		t.Fatalf("mymemory mismatch: %+v", p.line("l1"))
	}

	// LibreTranslate (self-hosted localhost URL preserved independently of provider).
	p, err = s.TranslateLines(id, []string{"l1"}, "tr", "libretranslate")
	if err != nil {
		t.Fatalf("libretranslate failed: %v", err)
	}
	if p.line("l1").Text != "LT:Hello world" {
		t.Fatalf("libretranslate mismatch: %+v", p.line("l1"))
	}

	// OpenAI-compatible local server (Ollama — no API key needed on localhost).
	p, err = s.TranslateLines(id, nil, "tr", "openai")
	if err != nil {
		t.Fatalf("openai failed: %v", err)
	}
	if p.line("l1").Text != "AI:Merhaba" || p.line("l2").Text != "AI:Nasilsin?" {
		t.Fatalf("openai mismatch: %+v", p.Lines)
	}
}

func TestTranslateGoogleLongLineChunking(t *testing.T) {
	var reqCount int
	var maxURLLen int
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		if n := len(r.URL.String()); n > maxURLLen {
			maxURLLen = n
		}
		q := r.URL.Query().Get("q")
		_ = json.NewEncoder(w).Encode([]any{
			[]any{[]any{strings.ToUpper(q), q}},
		})
	})

	s, id := newTestTranslateService(t, handler)
	// Long multi-sentence line with Turkish/Unicode characters (~2400 chars, much longer percent-encoded).
	longText := strings.Repeat("Bu çok uzun bir dublaj repliğidir ve URL sınırını aşmamalıdır. ", 40)
	if _, err := s.store.update(id, func(p *Project) error {
		p.line("l1").Text = longText
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	p, err := s.TranslateLines(id, []string{"l1"}, "en", "google")
	if err != nil {
		t.Fatalf("long line translate failed: %v", err)
	}
	if reqCount < 2 {
		t.Fatalf("expected long line to be split into multiple requests, got %d", reqCount)
	}
	if maxURLLen >= 2048 {
		t.Fatalf("request URL exceeded safe limit: %d bytes", maxURLLen)
	}
	if !strings.Contains(p.line("l1").Text, "DUBLAJ") || len(p.line("l1").Text) < 1000 {
		t.Fatalf("reconstructed chunked translation looks truncated: len=%d", len(p.line("l1").Text))
	}
}

func TestTranslateMyMemoryUnescapesHTML(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"responseStatus": 200,
			"responseData": map[string]string{
				"translatedText": "Don&#39;t &amp; &quot;merhaba&quot;",
			},
		})
	})
	s, id := newTestTranslateService(t, handler)
	p, err := s.TranslateLines(id, []string{"l1"}, "tr", "mymemory")
	if err != nil {
		t.Fatal(err)
	}
	want := `Don't & "merhaba"`
	if p.line("l1").Text != want {
		t.Fatalf("got %q, want %q", p.line("l1").Text, want)
	}
}

func TestTranslateRetryBackoffOnTransientErrors(t *testing.T) {
	var attempts atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		if n == 2 {
			http.Error(w, "upstream busy", http.StatusServiceUnavailable)
			return
		}
		q := r.URL.Query().Get("q")
		_ = json.NewEncoder(w).Encode([]any{[]any{[]any{"OK:" + q, q}}})
	})

	s, id := newTestTranslateService(t, handler)
	p, err := s.TranslateLines(id, []string{"l1"}, "tr", "google")
	if err != nil {
		t.Fatalf("expected retry to recover, got error: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	if p.line("l1").Text != "OK:Hello world" {
		t.Fatalf("unexpected translation: %q", p.line("l1").Text)
	}
}

func TestTranslateOpenAIMalformedBatchFallback(t *testing.T) {
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			// Batch call returns malformed non-JSON content.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": "Sorry, here are the lines without JSON"}}},
			})
			return
		}
		// Single-line fallback calls succeed cleanly.
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var user struct {
			Lines []string `json:"lines"`
		}
		_ = json.Unmarshal([]byte(req.Messages[1].Content), &user)
		out, _ := json.Marshal(map[string]any{"translations": []string{"FALLBACK:" + user.Lines[0]}})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": string(out)}}},
		})
	})

	s, id := newTestTranslateService(t, handler)
	if _, err := s.SaveSettings(Settings{
		TranslateProvider:  "openai",
		TranslateOpenAIURL: "http://localhost:11434/v1",
	}); err != nil {
		t.Fatal(err)
	}

	p, err := s.TranslateLines(id, nil, "tr", "openai")
	if err != nil {
		t.Fatalf("malformed batch fallback failed: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 1 failed batch + 2 single-line calls, got %d", calls.Load())
	}
	if p.line("l1").Text != "FALLBACK:Hello world" || p.line("l2").Text != "FALLBACK:How are you?" {
		t.Fatalf("fallback results mismatch: %+v", p.Lines)
	}
}

func TestTranslateCancel(t *testing.T) {
	started := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-r.Context().Done()
	})
	s, id := newTestTranslateService(t, handler)

	done := make(chan error, 1)
	go func() {
		_, err := s.TranslateLines(id, nil, "tr", "google")
		done <- err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("translation request never started")
	}
	s.Cancel()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "cancel") {
			t.Fatalf("expected cancelled error, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("translation did not stop after Cancel()")
	}

	// Project lines must remain untouched after cancel.
	p, err := s.store.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if p.line("l1").Text != "Hello world" || p.line("l1").OriginalText != "" {
		t.Fatalf("cancelled translation modified lines: %+v", p.line("l1"))
	}
}

func TestTranslateEndpointSecurityHTTPS(t *testing.T) {
	// Plain HTTP on non-local hosts must be rejected for every custom-endpoint provider.
	for _, tc := range []struct {
		provider string
		settings Settings
		key      string
	}{
		{"deepl", Settings{TranslateDeepLURL: "http://example.com/v2/translate"}, "k:fx"},
		{"libretranslate", Settings{TranslateLibreURL: "http://libre.example.com"}, "k"},
		{"openai", Settings{TranslateOpenAIURL: "http://api.example.com/v1"}, "k"},
	} {
		if _, err := newTranslator(tc.provider, tc.settings, tc.key, http.DefaultClient); err == nil {
			t.Fatalf("%s accepted plain HTTP on remote host: %+v", tc.provider, tc.settings)
		}
	}

	// HTTPS on remote hosts and HTTP on localhost/loopback must be allowed.
	for _, tc := range []struct {
		provider string
		settings Settings
		key      string
	}{
		{"deepl", Settings{TranslateDeepLURL: "https://api-free.deepl.com/v2/translate"}, "k:fx"},
		{"libretranslate", Settings{TranslateLibreURL: "https://libre.example.com"}, ""},
		{"libretranslate", Settings{TranslateLibreURL: "http://localhost:5000"}, ""},
		{"openai", Settings{TranslateOpenAIURL: "https://api.openai.com/v1"}, "sk-test"},
		{"openai", Settings{TranslateOpenAIURL: "http://127.0.0.1:11434/v1"}, ""},
		{"openai", Settings{TranslateOpenAIURL: "http://[::1]:11434/v1"}, ""},
	} {
		if _, err := newTranslator(tc.provider, tc.settings, tc.key, http.DefaultClient); err != nil {
			t.Fatalf("%s rejected valid endpoint %+v: %v", tc.provider, tc.settings, err)
		}
	}
}

func TestTranslateSecretStorageNoLeaks(t *testing.T) {
	const secret = "SUPER-SECRET-DEEPL-KEY-999:fx"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	s, id := newTestTranslateService(t, handler)

	status, err := s.SetTranslateAPIKey("deepl", secret)
	if err != nil {
		t.Fatal(err)
	}
	if !status.DeepL || status.OpenAI || status.LibreTranslate {
		t.Fatalf("unexpected key status: %+v", status)
	}
	if got := s.TranslateKeyStatus(); !got.DeepL {
		t.Fatalf("TranslateKeyStatus did not reflect saved key: %+v", got)
	}

	// 1) Key file must exist with 0600 permissions (checked on Unix).
	keyPath := s.translateKeysPath()
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("keys file missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("keys file mode = %o, want 0600", info.Mode().Perm())
	}

	// 2) Settings JSON on disk and returned by Settings() must never contain the secret.
	saved, err := s.SaveSettings(Settings{TranslateProvider: "deepl", TranslateTarget: "tr"})
	if err != nil {
		t.Fatal(err)
	}
	rawSettingsRPC, _ := json.Marshal(saved)
	if strings.Contains(string(rawSettingsRPC), secret) {
		t.Fatal("Settings() RPC payload leaked raw API key")
	}
	diskSettings, err := os.ReadFile(s.settings)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskSettings), secret) {
		t.Fatal("settings.json leaked raw API key")
	}

	// 3) Error messages and engine.log must never contain the secret.
	if _, err := s.TranslateLines(id, []string{"l1"}, "tr", "deepl"); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("unexpected error or secret leak: %v", err)
	}
	if logData, err := os.ReadFile(s.engine.logTo); err == nil && strings.Contains(string(logData), secret) {
		t.Fatal("engine.log leaked raw API key")
	}

	// 4) Exported project zip must never contain the secret.
	dir, _ := s.store.dir(id)
	for _, name := range []string{"audio.wav", "vocals.wav", "background.wav"} {
		_ = os.WriteFile(filepath.Join(dir, name), []byte("RIFF"), 0o644)
	}
	p, err := s.store.load(id)
	if err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "export.zip")
	if err := writeArchive(dir, p, zipPath); err != nil {
		t.Fatalf("writeArchive failed: %v", err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		if strings.Contains(string(data), secret) {
			t.Fatalf("project archive entry %s leaked API key", f.Name)
		}
	}

	// 5) Clearing the key deletes the keys file cleanly.
	cleared, err := s.SetTranslateAPIKey("deepl", "")
	if err != nil {
		t.Fatal(err)
	}
	if cleared.DeepL {
		t.Fatalf("key must be cleared: %+v", cleared)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("empty keys file must be removed, got err=%v", err)
	}
}

func TestTranslateSettingsValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	got, err := saveSettings(path, Settings{
		TranslateProvider:  "bogus",
		TranslateTarget:    "  TR ",
		TranslateLibreURL:  " http://localhost:5000 ",
		TranslateOpenAIURL: " http://localhost:11434/v1 ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TranslateProvider != "google" || got.TranslateTarget != "tr" ||
		got.TranslateLibreURL != "http://localhost:5000" || got.TranslateOpenAIURL != "http://localhost:11434/v1" {
		t.Fatalf("unexpected cleaned settings: %+v", got)
	}
	if _, err := newTranslator("deepl", Settings{}, "", http.DefaultClient); err == nil {
		t.Fatal("deepl without API key must fail")
	}
	if _, err := newTranslator("openai", Settings{TranslateOpenAIURL: "https://api.openai.com/v1"}, "", http.DefaultClient); err == nil {
		t.Fatal("remote openai without API key must fail")
	}
}
