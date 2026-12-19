package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultGoogleTranslateURL = "https://translate.googleapis.com/translate_a/single"
	defaultMyMemoryURL        = "https://api.mymemory.translated.net/get"
	defaultDeepLFreeURL       = "https://api-free.deepl.com/v2/translate"
	defaultDeepLProURL        = "https://api.deepl.com/v2/translate"
	defaultLibreTranslateURL  = "https://libretranslate.com"
	defaultOpenAIBaseURL      = "https://api.openai.com/v1"
	defaultOpenAIModel        = "gpt-4o-mini"

	translateKeysFile     = "translate-keys.json"
	maxGoogleEncodedQuery = 1500
	maxTranslateRetries   = 2
)

// retryBaseDelay is the initial backoff for transient HTTP errors (overridden in tests).
var retryBaseDelay = 500 * time.Millisecond

// TranslateKeyStatus reports which providers have a saved API key without
// exposing raw secrets to the frontend.
type TranslateKeyStatus struct {
	DeepL          bool `json:"deepl"`
	LibreTranslate bool `json:"libretranslate"`
	OpenAI         bool `json:"openai"`
}

type lineTranslator interface {
	batchSize() int
	translate(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error)
}

func (s *Service) translateHTTPClient() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: 45 * time.Second}
}

func (s *Service) translateKeysPath() string {
	dir := s.dataDir
	if dir == "" && s.settings != "" {
		dir = filepath.Dir(s.settings)
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, translateKeysFile)
}

func (s *Service) loadTranslateKeysLocked() map[string]string {
	keys := map[string]string{}
	path := s.translateKeysPath()
	if path == "" {
		return keys
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return keys
	}
	var raw map[string]string
	if json.Unmarshal(data, &raw) != nil {
		return keys
	}
	for k, v := range raw {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			keys[strings.ToLower(strings.TrimSpace(k))] = trimmed
		}
	}
	return keys
}

func (s *Service) translateAPIKey(provider string) string {
	s.translateMu.Lock()
	defer s.translateMu.Unlock()
	return s.loadTranslateKeysLocked()[provider]
}

func keyStatusFromMap(keys map[string]string) TranslateKeyStatus {
	return TranslateKeyStatus{
		DeepL:          keys["deepl"] != "",
		LibreTranslate: keys["libretranslate"] != "",
		OpenAI:         keys["openai"] != "",
	}
}

// TranslateKeyStatus reports which translation providers currently have an API
// key saved in the 0600 secrets file. Raw keys are never sent to the frontend.
func (s *Service) TranslateKeyStatus() TranslateKeyStatus {
	s.translateMu.Lock()
	defer s.translateMu.Unlock()
	return keyStatusFromMap(s.loadTranslateKeysLocked())
}

// SetTranslateAPIKey stores or clears a provider's API key in a separate 0600
// file inside the app data folder (never in settings.json). Passing an empty
// key removes the stored key for that provider.
func (s *Service) SetTranslateAPIKey(provider, key string) (TranslateKeyStatus, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	switch provider {
	case "deepl", "libretranslate", "openai":
	default:
		return TranslateKeyStatus{}, fmt.Errorf(msg("this provider does not use an API key: %s", "bu sağlayıcı API anahtarı kullanmaz: %s"), provider)
	}
	path := s.translateKeysPath()
	if path == "" {
		return TranslateKeyStatus{}, errors.New(msg("application data directory is not initialized", "uygulama veri klasörü hazır değil"))
	}

	s.translateMu.Lock()
	defer s.translateMu.Unlock()

	keys := s.loadTranslateKeysLocked()
	if trimmed := strings.TrimSpace(key); trimmed == "" {
		delete(keys, provider)
	} else {
		keys[provider] = trimmed
	}

	if len(keys) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return keyStatusFromMap(keys), err
		}
		return TranslateKeyStatus{}, nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return keyStatusFromMap(keys), err
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return keyStatusFromMap(keys), err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return keyStatusFromMap(keys), errors.New(msg("API key could not be saved: ", "API anahtarı kaydedilemedi: ") + err.Error())
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return keyStatusFromMap(keys), errors.New(msg("API key could not be saved: ", "API anahtarı kaydedilemedi: ") + err.Error())
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return keyStatusFromMap(keys), errors.New(msg("API key could not be saved: ", "API anahtarı kaydedilemedi: ") + err.Error())
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return keyStatusFromMap(keys), errors.New(msg("API key could not be saved: ", "API anahtarı kaydedilemedi: ") + err.Error())
	}
	_ = os.Chmod(path, 0o600)
	return keyStatusFromMap(keys), nil
}

func (s *Service) beginTranslation() (context.Context, func()) {
	s.translateMu.Lock()
	if s.cancelTranslate != nil {
		s.cancelTranslate()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelTranslate = cancel
	s.translateMu.Unlock()
	return ctx, func() {
		s.translateMu.Lock()
		s.cancelTranslate = nil
		s.translateMu.Unlock()
		cancel()
	}
}

func (s *Service) cancelTranslation() {
	s.translateMu.Lock()
	cancel := s.cancelTranslate
	s.cancelTranslate = nil
	s.translateMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// TranslateLines translates the chosen lines (all when lineIDs is empty) into
// targetLang using the requested provider (or the saved default when empty).
// The original text of each line is backed up in OriginalText on first
// translation, and re-translating always reads from OriginalText so quality
// does not degrade across languages.
func (s *Service) TranslateLines(id string, lineIDs []string, targetLang, provider string) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	if len(p.Lines) == 0 {
		return nil, errors.New(msg("there are no lines to translate", "çevrilecek replik yok"))
	}

	settings := s.Settings()
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		provider = settings.TranslateProvider
	}
	targetLang = strings.ToLower(strings.TrimSpace(targetLang))
	if targetLang == "" {
		targetLang = settings.TranslateTarget
	}
	if targetLang == "" {
		return nil, errors.New(msg("choose a target language", "hedef dil seçin"))
	}

	apiKey := s.translateAPIKey(provider)
	tr, err := newTranslator(provider, settings, apiKey, s.translateHTTPClient())
	if err != nil {
		return nil, err
	}

	type workItem struct {
		id   string
		text string
	}
	var items []workItem
	for _, l := range p.Lines {
		if len(lineIDs) > 0 && !slices.Contains(lineIDs, l.ID) {
			continue
		}
		src := strings.TrimSpace(l.OriginalText)
		if src == "" {
			src = strings.TrimSpace(l.Text)
		}
		if src == "" {
			continue
		}
		items = append(items, workItem{id: l.ID, text: src})
	}
	if len(items) == 0 {
		return nil, errors.New(msg("there is no text to translate", "çevrilecek metin yok"))
	}

	sourceLang := strings.ToLower(strings.TrimSpace(p.Language))
	if sourceLang == targetLang {
		// Let the API auto-detect when project language matches target (e.g. edited lines).
		sourceLang = ""
	}

	ctx, done := s.beginTranslation()
	defer done()

	s.report(msg("Translating lines", "Replikler çevriliyor"), 0.05)

	translated := make(map[string]string, len(items))
	step := max(1, tr.batchSize())
	for start := 0; start < len(items); start += step {
		if ctx.Err() != nil {
			return nil, errors.New(msg("translation cancelled", "çeviri iptal edildi"))
		}
		end := min(start+step, len(items))
		batch := make([]string, end-start)
		for i, item := range items[start:end] {
			batch[i] = item.text
		}
		out, err := tr.translate(ctx, batch, sourceLang, targetLang)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return nil, errors.New(msg("translation cancelled", "çeviri iptal edildi"))
			}
			return nil, err
		}
		if len(out) != len(batch) {
			return nil, fmt.Errorf(
				msg("translation API returned %d lines instead of %d", "çeviri API'si %d satır döndürdü (beklenen: %d)"),
				len(out), len(batch),
			)
		}
		for i, item := range items[start:end] {
			if text := strings.TrimSpace(out[i]); text != "" {
				translated[item.id] = text
			}
		}
		s.report(msg("Translating lines", "Replikler çevriliyor"), 0.05+0.90*float64(end)/float64(len(items)))
	}

	return s.store.update(id, func(p *Project) error {
		for i := range p.Lines {
			l := &p.Lines[i]
			next, ok := translated[l.ID]
			if !ok {
				continue
			}
			if l.OriginalText == "" {
				l.OriginalText = l.Text
			}
			l.Text = next
		}
		return nil
	})
}

// RestoreOriginalLines reverts translated lines back to their backed-up
// original text. An empty lineIDs restores every translated line in the project.
func (s *Service) RestoreOriginalLines(id string, lineIDs []string) (*Project, error) {
	return s.store.update(id, func(p *Project) error {
		for i := range p.Lines {
			l := &p.Lines[i]
			if l.OriginalText == "" {
				continue
			}
			if len(lineIDs) > 0 && !slices.Contains(lineIDs, l.ID) {
				continue
			}
			l.Text = l.OriginalText
			l.OriginalText = ""
		}
		return nil
	})
}

func newTranslator(provider string, settings Settings, apiKey string, client *http.Client) (lineTranslator, error) {
	apiKey = strings.TrimSpace(apiKey)
	switch provider {
	case "google":
		return &googleTranslator{client: client, endpoint: defaultGoogleTranslateURL}, nil
	case "mymemory":
		return &myMemoryTranslator{client: client, endpoint: defaultMyMemoryURL}, nil
	case "deepl":
		if apiKey == "" {
			return nil, errors.New(msg("enter a DeepL API key in Settings", "Ayarlar'dan bir DeepL API anahtarı girin"))
		}
		endpoint := defaultDeepLProURL
		if strings.HasSuffix(apiKey, ":fx") {
			endpoint = defaultDeepLFreeURL
		}
		if custom := strings.TrimSpace(settings.TranslateDeepLURL); custom != "" {
			var err error
			endpoint, err = normalizeEndpoint(custom, "/v2/translate", "/translate")
			if err != nil {
				return nil, err
			}
		}
		return &deepLTranslator{client: client, endpoint: endpoint, apiKey: apiKey}, nil
	case "libretranslate":
		base := strings.TrimSpace(settings.TranslateLibreURL)
		if base == "" {
			base = defaultLibreTranslateURL
		}
		endpoint, err := normalizeEndpoint(base, "/translate", "/translate")
		if err != nil {
			return nil, err
		}
		return &libreTranslator{client: client, endpoint: endpoint, apiKey: apiKey}, nil
	case "openai":
		base := strings.TrimSpace(settings.TranslateOpenAIURL)
		if base == "" {
			base = defaultOpenAIBaseURL
		}
		endpoint, err := normalizeEndpoint(base, "/chat/completions", "/chat/completions")
		if err != nil {
			return nil, err
		}
		if apiKey == "" && !isLocalURL(endpoint) {
			return nil, errors.New(msg("enter an API key in Settings (or use a local OpenAI-compatible server)", "Ayarlar'dan bir API anahtarı girin (veya yerel OpenAI-uyumlu bir sunucu kullanın)"))
		}
		model := strings.TrimSpace(settings.TranslateOpenAIModel)
		if model == "" {
			model = defaultOpenAIModel
		}
		return &openAITranslator{client: client, endpoint: endpoint, apiKey: apiKey, model: model}, nil
	default:
		return nil, fmt.Errorf(msg("unknown translation provider: %s", "bilinmeyen çeviri sağlayıcısı: %s"), provider)
	}
}

func normalizeEndpoint(raw, suffix, alreadyEndsWith string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New(msg("invalid translation API URL in Settings", "Ayarlar'daki çeviri API adresi geçersiz"))
	}
	if u.Scheme == "http" && !isLocalURL(u.String()) {
		return "", errors.New(msg(
			"translation API URL must use HTTPS (HTTP is only allowed for localhost)",
			"çeviri API adresi HTTPS olmalıdır (HTTP yalnızca localhost için geçerlidir)",
		))
	}
	clean := strings.TrimRight(u.String(), "/")
	if strings.HasSuffix(strings.ToLower(u.Path), alreadyEndsWith) {
		return clean, nil
	}
	return clean + suffix, nil
}

func isLocalURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func readBodyLimited(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, 4<<20))
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

func retryWait(attempt int, retryAfter string) time.Duration {
	delay := retryBaseDelay << attempt
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		candidate := time.Duration(secs) * time.Second
		maxWait := 5 * time.Second
		if retryBaseDelay < 50*time.Millisecond {
			maxWait = retryBaseDelay * 4
		}
		delay = min(candidate, maxWait)
	}
	return delay
}

func doRequestWithRetry(ctx context.Context, client *http.Client, makeReq func() (*http.Request, error)) (int, []byte, error) {
	var lastStatus int
	var lastBody []byte
	var lastErr error
	for attempt := 0; attempt <= maxTranslateRetries; attempt++ {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		req, err := makeReq()
		if err != nil {
			return 0, nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return 0, nil, ctx.Err()
			}
			lastErr = err
			if attempt < maxTranslateRetries {
				select {
				case <-ctx.Done():
					return 0, nil, ctx.Err()
				case <-time.After(retryWait(attempt, "")):
				}
				continue
			}
			return 0, nil, lastErr
		}
		body, rerr := readBodyLimited(resp.Body)
		resp.Body.Close()
		if rerr != nil {
			return resp.StatusCode, nil, rerr
		}
		lastStatus, lastBody = resp.StatusCode, body
		if isRetryableStatus(resp.StatusCode) && attempt < maxTranslateRetries {
			select {
			case <-ctx.Done():
				return 0, nil, ctx.Err()
			case <-time.After(retryWait(attempt, resp.Header.Get("Retry-After"))):
			}
			continue
		}
		return lastStatus, lastBody, nil
	}
	return lastStatus, lastBody, lastErr
}

var errAIFormat = errors.New("unexpected AI response format")

func httpError(provider string, status int, body []byte) error {
	detail := strings.TrimSpace(string(body))
	if r := []rune(detail); len(r) > 200 {
		detail = string(r[:200]) + "…"
	}
	if status == http.StatusTooManyRequests {
		return fmt.Errorf(msg("%s rate limit exceeded (HTTP 429). Try again shortly or switch provider.", "%s istek sınırı aşıldı (HTTP 429). Kısa süre sonra tekrar deneyin veya başka sağlayıcı seçin."), provider)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return fmt.Errorf(msg("%s authentication failed (HTTP %d). Check your API key in Settings.", "%s kimlik doğrulaması başarısız (HTTP %d). Ayarlar'daki API anahtarınızı kontrol edin."), provider, status)
	}
	if detail != "" && !strings.HasPrefix(detail, "<") {
		return fmt.Errorf("%s (HTTP %d): %s", provider, status, detail)
	}
	return fmt.Errorf(msg("%s request failed (HTTP %d)", "%s isteği başarısız (HTTP %d)"), provider, status)
}

// --- Google Translate (experimental, unofficial, keyless) ------------------

type googleTranslator struct {
	client   *http.Client
	endpoint string
}

func (g *googleTranslator) batchSize() int { return 1 }

// splitGoogleText splits long lines so each GET request stays safely under
// standard URL length limits even after UTF-8 percent-encoding.
func splitGoogleText(text string, maxEncoded int) []string {
	text = strings.TrimSpace(text)
	if text == "" || len(url.QueryEscape(text)) <= maxEncoded {
		return []string{text}
	}
	var chunks []string
	rest := text
	for rest != "" {
		if len(url.QueryEscape(rest)) <= maxEncoded {
			chunks = append(chunks, rest)
			break
		}
		runes := []rune(rest)
		// Find the longest prefix whose query-escaped length fits maxEncoded.
		limit := 0
		encoded := 0
		for i, r := range runes {
			n := len(url.QueryEscape(string(r)))
			if i > 0 && encoded+n > maxEncoded {
				break
			}
			encoded += n
			limit = i + 1
		}
		cut := limit
		// Prefer a sentence boundary in the second half of the window.
		half := max(1, limit/2)
		for i := limit - 1; i >= half; i-- {
			r := runes[i]
			if r == '\n' || ((r == '.' || r == '!' || r == '?' || r == '…') && i+1 < len(runes) && unicode.IsSpace(runes[i+1])) {
				cut = i + 1
				break
			}
		}
		// Otherwise prefer a whitespace boundary.
		if cut == limit {
			for i := limit - 1; i >= half; i-- {
				if unicode.IsSpace(runes[i]) {
					cut = i
					break
				}
			}
		}
		if cut <= 0 {
			cut = max(1, limit)
		}
		part := strings.TrimSpace(string(runes[:cut]))
		if part != "" {
			chunks = append(chunks, part)
		}
		rest = strings.TrimSpace(string(runes[cut:]))
	}
	return chunks
}

func (g *googleTranslator) translateChunk(ctx context.Context, text, sl, targetLang string) (string, error) {
	params := url.Values{}
	params.Set("client", "gtx")
	params.Set("sl", sl)
	params.Set("tl", targetLang)
	params.Set("dt", "t")
	params.Set("q", text)
	reqURL := g.endpoint + "?" + params.Encode()

	status, body, err := doRequestWithRetry(ctx, g.client, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "VoiceCast/"+Version)
		return req, nil
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return "", err
		}
		return "", fmt.Errorf(msg("Google Translate could not be reached: %w", "Google Translate'e ulaşılamadı: %w"), err)
	}
	if status != http.StatusOK {
		return "", httpError("Google Translate", status, body)
	}

	var raw []any
	if err := json.Unmarshal(body, &raw); err != nil || len(raw) == 0 {
		return "", errors.New(msg("Google Translate returned an unexpected response", "Google Translate beklenmeyen bir yanıt döndürdü"))
	}
	segments, ok := raw[0].([]any)
	if !ok {
		return "", errors.New(msg("Google Translate returned an unexpected response", "Google Translate beklenmeyen bir yanıt döndürdü"))
	}
	var b strings.Builder
	for _, seg := range segments {
		parts, ok := seg.([]any)
		if !ok || len(parts) == 0 {
			continue
		}
		if s, ok := parts[0].(string); ok {
			b.WriteString(s)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

func (g *googleTranslator) translate(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	sl := sourceLang
	if sl == "" {
		sl = "auto"
	}
	out := make([]string, len(texts))
	for i, text := range texts {
		chunks := splitGoogleText(text, maxGoogleEncodedQuery)
		parts := make([]string, 0, len(chunks))
		for _, chunk := range chunks {
			translated, err := g.translateChunk(ctx, chunk, sl, targetLang)
			if err != nil {
				return nil, err
			}
			if translated != "" {
				parts = append(parts, translated)
			}
		}
		out[i] = strings.Join(parts, " ")
	}
	return out, nil
}

// --- MyMemory (free / keyless) ---------------------------------------------

type myMemoryTranslator struct {
	client   *http.Client
	endpoint string
}

func (m *myMemoryTranslator) batchSize() int { return 1 }

func (m *myMemoryTranslator) translate(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	sl := sourceLang
	if sl == "" {
		sl = "autodetect"
	}
	out := make([]string, len(texts))
	for i, text := range texts {
		params := url.Values{}
		params.Set("q", text)
		params.Set("langpair", sl+"|"+targetLang)
		reqURL := m.endpoint + "?" + params.Encode()

		status, body, err := doRequestWithRetry(ctx, m.client, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("User-Agent", "VoiceCast/"+Version)
			return req, nil
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil, err
			}
			return nil, fmt.Errorf(msg("MyMemory could not be reached: %w", "MyMemory'ye ulaşılamadı: %w"), err)
		}
		if status != http.StatusOK {
			return nil, httpError("MyMemory", status, body)
		}

		var res struct {
			ResponseStatus  any    `json:"responseStatus"`
			ResponseDetails string `json:"responseDetails"`
			ResponseData    struct {
				TranslatedText string `json:"translatedText"`
			} `json:"responseData"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, errors.New(msg("MyMemory returned an unexpected response", "MyMemory beklenmeyen bir yanıt döndürdü"))
		}
		if st := fmt.Sprint(res.ResponseStatus); st != "200" && st != "<nil>" {
			detail := strings.TrimSpace(res.ResponseDetails)
			if detail == "" {
				detail = "status " + st
			}
			return nil, fmt.Errorf("MyMemory: %s", detail)
		}
		out[i] = strings.TrimSpace(html.UnescapeString(res.ResponseData.TranslatedText))
	}
	return out, nil
}

// --- DeepL API (Free & Pro) ------------------------------------------------

type deepLTranslator struct {
	client   *http.Client
	endpoint string
	apiKey   string
}

func (d *deepLTranslator) batchSize() int { return 25 }

func deeplTargetCode(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "en":
		return "EN-US"
	case "pt":
		return "PT-BR"
	default:
		return strings.ToUpper(strings.TrimSpace(lang))
	}
}

func deeplSourceCode(lang string) string {
	lang = strings.TrimSpace(lang)
	if base, _, ok := strings.Cut(lang, "-"); ok {
		lang = base
	}
	return strings.ToUpper(lang)
}

func (d *deepLTranslator) translate(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	payload := map[string]any{
		"text":        texts,
		"target_lang": deeplTargetCode(targetLang),
	}
	if sourceLang != "" {
		payload["source_lang"] = deeplSourceCode(sourceLang)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	status, body, err := doRequestWithRetry(ctx, d.client, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "DeepL-Auth-Key "+d.apiKey)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "VoiceCast/"+Version)
		return req, nil
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, fmt.Errorf(msg("DeepL could not be reached: %w", "DeepL'e ulaşılamadı: %w"), err)
	}
	if status != http.StatusOK {
		return nil, httpError("DeepL", status, body)
	}

	var res struct {
		Translations []struct {
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, errors.New(msg("DeepL returned an unexpected response", "DeepL beklenmeyen bir yanıt döndürdü"))
	}
	out := make([]string, len(res.Translations))
	for i, item := range res.Translations {
		out[i] = strings.TrimSpace(item.Text)
	}
	return out, nil
}

// --- LibreTranslate (self-hosted or hosted) --------------------------------

type libreTranslator struct {
	client   *http.Client
	endpoint string
	apiKey   string
}

func (l *libreTranslator) batchSize() int { return 1 }

func (l *libreTranslator) translate(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	sl := sourceLang
	if sl == "" {
		sl = "auto"
	}
	out := make([]string, len(texts))
	for i, text := range texts {
		payload := map[string]any{
			"q":      text,
			"source": sl,
			"target": targetLang,
			"format": "text",
		}
		if l.apiKey != "" {
			payload["api_key"] = l.apiKey
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		status, body, err := doRequestWithRetry(ctx, l.client, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.endpoint, bytes.NewReader(data))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "VoiceCast/"+Version)
			return req, nil
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil, err
			}
			return nil, fmt.Errorf(msg("LibreTranslate could not be reached: %w", "LibreTranslate'e ulaşılamadı: %w"), err)
		}
		if status != http.StatusOK {
			return nil, httpError("LibreTranslate", status, body)
		}
		var res struct {
			TranslatedText string `json:"translatedText"`
			Error          string `json:"error"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, errors.New(msg("LibreTranslate returned an unexpected response", "LibreTranslate beklenmeyen bir yanıt döndürdü"))
		}
		if res.Error != "" {
			return nil, fmt.Errorf("LibreTranslate: %s", res.Error)
		}
		out[i] = strings.TrimSpace(res.TranslatedText)
	}
	return out, nil
}

// --- OpenAI-compatible Chat Completions (OpenAI, Gemini, Ollama, etc.) -----

type openAITranslator struct {
	client   *http.Client
	endpoint string
	apiKey   string
	model    string
}

func (o *openAITranslator) batchSize() int { return 15 }

func (o *openAITranslator) translate(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	out, err := o.translateBatch(ctx, texts, sourceLang, targetLang)
	if err == nil && len(out) == len(texts) {
		return out, nil
	}
	// Only retry line-by-line on format/length mismatches, never on HTTP/auth/network errors.
	if err != nil && !errors.Is(err, errAIFormat) {
		return nil, err
	}
	if len(texts) <= 1 {
		if err != nil {
			return nil, errors.New(msg("AI translation returned an unexpected JSON format", "Yapay zeka çevirisi beklenmeyen bir JSON biçimi döndürdü"))
		}
		return out, nil
	}
	single := make([]string, len(texts))
	for i, text := range texts {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		res, rerr := o.translateBatch(ctx, []string{text}, sourceLang, targetLang)
		if rerr != nil {
			if errors.Is(rerr, errAIFormat) {
				return nil, errors.New(msg("AI translation returned an unexpected JSON format", "Yapay zeka çevirisi beklenmeyen bir JSON biçimi döndürdü"))
			}
			return nil, rerr
		}
		if len(res) != 1 {
			return nil, errors.New(msg("AI translation returned an unexpected format", "Yapay zeka çevirisi beklenmeyen bir biçim döndürdü"))
		}
		single[i] = res[0]
	}
	return single, nil
}

func (o *openAITranslator) translateBatch(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	sl := sourceLang
	if sl == "" {
		sl = "auto-detect"
	}
	userJSON, err := json.Marshal(map[string]any{
		"sourceLanguage": sl,
		"targetLanguage": targetLang,
		"lines":          texts,
	})
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"model":       o.model,
		"temperature": 0.3,
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": `You are a professional dubbing script translator. Translate each spoken line naturally and concisely into the target language so it matches the speaker's tone and fits dubbing timing. Return ONLY a valid JSON object {"translations": [...]} with the exact same number of strings in the exact same order, with no extra text.`,
			},
			{
				"role":    "user",
				"content": string(userJSON),
			},
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	status, body, err := doRequestWithRetry(ctx, o.client, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "VoiceCast/"+Version)
		if o.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+o.apiKey)
		}
		return req, nil
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, fmt.Errorf(msg("OpenAI-compatible API could not be reached: %w", "OpenAI-uyumlu API'ye ulaşılamadı: %w"), err)
	}
	if status != http.StatusOK {
		return nil, httpError("OpenAI API", status, body)
	}

	var res struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &res); err != nil || len(res.Choices) == 0 {
		return nil, errors.New(msg("AI translation returned an empty response", "Yapay zeka çevirisi boş yanıt döndürdü"))
	}
	return parseAITranslations(res.Choices[0].Message.Content)
}

func parseAITranslations(content string) ([]string, error) {
	cleaned := strings.TrimSpace(content)
	if strings.HasPrefix(cleaned, "```") {
		if nl := strings.IndexByte(cleaned, '\n'); nl >= 0 {
			cleaned = cleaned[nl+1:]
		}
		if end := strings.LastIndex(cleaned, "```"); end >= 0 {
			cleaned = cleaned[:end]
		}
		cleaned = strings.TrimSpace(cleaned)
	}
	var obj struct {
		Translations []string `json:"translations"`
	}
	if err := json.Unmarshal([]byte(cleaned), &obj); err == nil && len(obj.Translations) > 0 {
		return obj.Translations, nil
	}
	var arr []string
	if err := json.Unmarshal([]byte(cleaned), &arr); err == nil && len(arr) > 0 {
		return arr, nil
	}
	return nil, errAIFormat
}
