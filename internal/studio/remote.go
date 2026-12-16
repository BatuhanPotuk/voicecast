package studio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	directMediaExts = map[string]bool{
		".mp4": true, ".mov": true, ".m4v": true, ".mkv": true, ".avi": true, ".webm": true,
		".wav": true, ".mp3": true, ".m4a": true, ".aac": true, ".flac": true, ".ogg": true,
	}
	ytDlpPctRe = regexp.MustCompile(`\[download\]\s+(\d+(?:\.\d+)?)%`)
)

// ImportURL fetches a video or audio file from a web link (such as a YouTube
// URL or a direct media URL) and imports it into a new project. When MediaAPIURL
// is configured in Settings, the link is resolved through that HTTP API;
// otherwise direct media links are downloaded over HTTP and web video links fall
// back to yt-dlp.
func (s *Service) ImportURL(rawURL string) (*Project, error) {
	rawURL = strings.TrimSpace(rawURL)
	parsed, err := parseHTTPURL(rawURL)
	if err != nil {
		return nil, errors.New(msg("enter a valid http:// or https:// link", "geçerli bir http:// veya https:// linki girin"))
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.setImportCancel(cancel)
	defer func() {
		s.setImportCancel(nil)
		cancel()
	}()

	tmpDir, err := os.MkdirTemp("", "voicecast-url-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	settings := s.Settings()
	var filePath, title, ytTitle string

	// For YouTube links, enrich with official metadata via Google's YouTube Data
	// API v3 when an API key is configured.
	if ytID := extractYouTubeID(rawURL); ytID != "" {
		if ytKey := settings.youtubeKey(); ytKey != "" {
			s.report(msg("Fetching YouTube info", "YouTube bilgileri alınıyor"), 0.04)
			videos, err := youtubeFetchByIDs(ctx, ytKey, []string{ytID})
			if err != nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return nil, errors.New(msg("download cancelled", "indirme iptal edildi"))
				}
				return nil, err
			}
			if len(videos) == 0 {
				return nil, errors.New(msg("YouTube video not found or unavailable", "YouTube videosu bulunamadı veya erişilemiyor"))
			}
			ytTitle = videos[0].Title
		}
	}

	switch {
	case settings.MediaAPIURL != "":
		filePath, title, err = downloadViaAPI(ctx, settings.MediaAPIURL, settings.MediaAPIKey, rawURL, tmpDir, s.report)
	case looksLikeDirectMedia(parsed):
		filePath, title, err = downloadHTTP(ctx, rawURL, nil, tmpDir, "", s.report)
	default:
		filePath, title, err = downloadViaYtDlp(ctx, s.engine.python, rawURL, tmpDir, s.report)
		if errors.Is(err, errNoYtDlp) {
			// If the URL actually points straight to a media stream without a file
			// extension, allow direct HTTP download before reporting missing yt-dlp.
			if directPath, directTitle, directErr := downloadHTTPDirectMedia(ctx, rawURL, tmpDir, s.report); directErr == nil {
				filePath, title, err = directPath, directTitle, nil
			} else {
				err = errors.New(msg(
					"yt-dlp is not installed in .venv and no Media API URL is set in Settings",
					".venv içinde yt-dlp kurulu değil ve Ayarlar'da harici medya API adresi tanımlı değil",
				))
			}
		}
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, errors.New(msg("download cancelled", "indirme iptal edildi"))
		}
		return nil, err
	}
	if ytTitle != "" {
		title = ytTitle
	}
	if title == "" {
		title = fallbackTitleFromURL(parsed)
	}
	return s.importLocalFile(filePath, title, rawURL, 0.78, 0.90)
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("invalid url")
	}
	return u, nil
}

func looksLikeDirectMedia(u *url.URL) bool {
	ext := strings.ToLower(path.Ext(u.Path))
	return directMediaExts[ext]
}

func fallbackTitleFromURL(u *url.URL) string {
	base := path.Base(u.Path)
	if base != "" && base != "/" && base != "." {
		name := strings.TrimSuffix(base, path.Ext(base))
		if name != "" && name != "watch" {
			return name
		}
	}
	if v := u.Query().Get("v"); v != "" {
		return "youtube-" + v
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

func mediaHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 60 * time.Second,
		},
	}
}

func applyAPIAuth(req *http.Request, key string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "api-key ") || strings.HasPrefix(lower, "basic ") {
		req.Header.Set("Authorization", key)
		return
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-API-Key", key)
}

// downloadViaAPI sends rawURL to an external HTTP API. The API may reply either
// directly with a video/audio stream or with JSON containing a media URL and
// optional title/filename (compatible with custom backends and Cobalt-style APIs).
func downloadViaAPI(ctx context.Context, apiURL, apiKey, targetURL, dir string, report progressFunc) (string, string, error) {
	if _, err := parseHTTPURL(apiURL); err != nil {
		return "", "", errors.New(msg("the Media API URL in Settings is not valid", "Ayarlar'daki Video / Link API adresi geçerli değil"))
	}
	if report != nil {
		report(msg("Requesting video from API", "API'den video isteniyor"), 0.08)
	}

	payload, err := json.Marshal(map[string]string{"url": targetURL})
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, video/*, audio/*, */*")
	applyAPIAuth(req, apiKey)

	client := mediaHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf(msg("Media API could not be reached: %w", "Video API'sine ulaşılamadı: %w"), err)
	}
	defer resp.Body.Close()

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if detail := extractAPIError(body); detail != "" {
			return "", "", fmt.Errorf(msg("Media API error (%d): %s", "Video API hatası (%d): %s"), resp.StatusCode, detail)
		}
		return "", "", fmt.Errorf(msg("Media API returned status %d", "Video API %d durum kodu döndürdü"), resp.StatusCode)
	}

	// Direct media binary stream from the API.
	if isMediaContentType(ct) {
		ext, title := fileHints(resp, targetURL)
		out := filepath.Join(dir, "media"+ext)
		if err := copyWithProgress(ctx, out, resp.Body, resp.ContentLength, 0.15, 0.72, report); err != nil {
			return "", "", err
		}
		return out, title, nil
	}

	// JSON response with a downloadable/playable media URL.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", "", err
	}
	resolvedURL, title, headers, apiErr := parseAPIResponse(body)
	if apiErr != "" {
		return "", "", fmt.Errorf(msg("Media API error: %s", "Video API hatası: %s"), apiErr)
	}
	if _, err := parseHTTPURL(resolvedURL); err != nil {
		return "", "", errors.New(msg("Media API did not return a valid media URL", "Video API geçerli bir medya bağlantısı döndürmedi"))
	}
	return downloadHTTP(ctx, resolvedURL, headers, dir, title, report)
}

func extractAPIError(body []byte) string {
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		if msg := extractErrorFromMap(m); msg != "" {
			return msg
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		text = text[:200] + "..."
	}
	return text
}

func extractErrorFromMap(m map[string]any) string {
	if s, ok := m["error"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	if obj, ok := m["error"].(map[string]any); ok {
		for _, k := range []string{"message", "code", "text"} {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	for _, k := range []string{"message", "detail", "text"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func parseAPIResponse(body []byte) (mediaURL, title string, headers map[string]string, apiErr string) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", "", nil, ""
	}
	if status, _ := raw["status"].(string); strings.EqualFold(status, "error") {
		if e := extractErrorFromMap(raw); e != "" {
			return "", "", nil, e
		}
		return "", "", nil, "error"
	}
	if e := extractErrorFromMap(raw); e != "" && pickString(raw, "url", "downloadUrl", "download_url", "streamUrl", "stream_url", "mediaUrl", "media_url") == "" {
		if _, hasData := raw["data"].(map[string]any); !hasData {
			return "", "", nil, e
		}
	}

	read := func(obj map[string]any) {
		if mediaURL == "" {
			mediaURL = pickString(obj, "url", "downloadUrl", "download_url", "streamUrl", "stream_url", "mediaUrl", "media_url")
		}
		if title == "" {
			title = pickString(obj, "title", "name")
		}
		if title == "" {
			if fn := pickString(obj, "filename", "fileName"); fn != "" {
				title = strings.TrimSuffix(filepath.Base(fn), filepath.Ext(fn))
			}
		}
		if headers == nil {
			if h, ok := obj["headers"].(map[string]any); ok {
				headers = make(map[string]string, len(h))
				for k, v := range h {
					if s, ok := v.(string); ok {
						headers[k] = s
					}
				}
			}
		}
	}

	read(raw)
	if data, ok := raw["data"].(map[string]any); ok {
		read(data)
	}
	return mediaURL, title, headers, ""
}

func pickString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isMediaContentType(ct string) bool {
	return strings.HasPrefix(ct, "video/") ||
		strings.HasPrefix(ct, "audio/") ||
		strings.HasPrefix(ct, "application/octet-stream")
}

func downloadHTTPDirectMedia(ctx context.Context, mediaURL, dir string, report progressFunc) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := mediaHTTPClient().Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if !isMediaContentType(strings.ToLower(resp.Header.Get("Content-Type"))) {
		return "", "", errors.New("not direct media")
	}
	ext, title := fileHints(resp, mediaURL)
	out := filepath.Join(dir, "media"+ext)
	if err := copyWithProgress(ctx, out, resp.Body, resp.ContentLength, 0.10, 0.72, report); err != nil {
		return "", "", err
	}
	return out, title, nil
}

func downloadHTTP(ctx context.Context, mediaURL string, headers map[string]string, dir, titleHint string, report progressFunc) (string, string, error) {
	if report != nil {
		report(msg("Downloading video", "Video indiriliyor"), 0.12)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return "", "", err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := mediaHTTPClient().Do(req)
	if err != nil {
		return "", "", fmt.Errorf(msg("download failed: %w", "indirme başarısız: %w"), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf(msg("download failed with status %d", "indirme %d durum koduyla başarısız oldu"), resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "text/html") {
		return "", "", errors.New(msg("the link returned a web page instead of a video or audio file", "link bir video veya ses dosyası yerine web sayfası döndürdü"))
	}

	ext, guessedTitle := fileHints(resp, mediaURL)
	title := strings.TrimSpace(titleHint)
	if title == "" {
		title = guessedTitle
	}
	out := filepath.Join(dir, "media"+ext)
	if err := copyWithProgress(ctx, out, resp.Body, resp.ContentLength, 0.15, 0.72, report); err != nil {
		return "", "", err
	}
	return out, title, nil
}

func fileHints(resp *http.Response, rawURL string) (ext, title string) {
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := strings.TrimSpace(params["filename"]); fn != "" {
				base := filepath.Base(fn)
				ext = strings.ToLower(filepath.Ext(base))
				title = strings.TrimSuffix(base, filepath.Ext(base))
			}
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		if ext == "" {
			if candidate := strings.ToLower(path.Ext(u.Path)); directMediaExts[candidate] {
				ext = candidate
			}
		}
		if title == "" {
			base := path.Base(u.Path)
			if base != "" && base != "/" && base != "." {
				if candidate := strings.TrimSuffix(base, path.Ext(base)); candidate != "" && candidate != "watch" {
					title = candidate
				}
			}
		}
	}
	if ext == "" {
		ct := strings.ToLower(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
		switch strings.TrimSpace(ct) {
		case "video/mp4":
			ext = ".mp4"
		case "video/quicktime":
			ext = ".mov"
		case "video/webm":
			ext = ".webm"
		case "video/x-matroska":
			ext = ".mkv"
		case "audio/mpeg":
			ext = ".mp3"
		case "audio/wav", "audio/x-wav", "audio/wave":
			ext = ".wav"
		case "audio/mp4", "audio/x-m4a":
			ext = ".m4a"
		case "audio/ogg":
			ext = ".ogg"
		case "audio/flac":
			ext = ".flac"
		default:
			ext = ".mp4"
		}
	}
	return ext, title
}

func copyWithProgress(ctx context.Context, dst string, src io.Reader, total int64, pctStart, pctEnd float64, report progressFunc) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(dst)
		}
	}()

	buf := make([]byte, 64*1024)
	var written int64
	lastReport := time.Time{}
	for {
		if ctx.Err() != nil {
			err = ctx.Err()
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				err = wErr
				return err
			}
			written += int64(n)
			if report != nil && total > 0 && time.Since(lastReport) >= 120*time.Millisecond {
				frac := clamp(float64(written)/float64(total), 0, 1)
				report(msg("Downloading video", "Video indiriliyor"), pctStart+(pctEnd-pctStart)*frac)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			err = readErr
			return err
		}
	}
	if written == 0 {
		err = errors.New(msg("downloaded file is empty", "indirilen dosya boş"))
		return err
	}
	err = f.Close()
	return err
}

var errNoYtDlp = errors.New("yt-dlp not available")

func ytDlpCommand(pythonPath string) (bin string, prefix []string, ok bool) {
	if pythonPath != "" {
		venvDir := filepath.Dir(pythonPath)
		for _, name := range []string{"yt-dlp.exe", "yt-dlp"} {
			candidate := filepath.Join(venvDir, name)
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil, true
			}
		}
		if _, err := os.Stat(pythonPath); err == nil {
			if exec.Command(pythonPath, "-c", "import yt_dlp").Run() == nil {
				return pythonPath, []string{"-m", "yt_dlp"}, true
			}
		}
	}
	if tool := findTool("yt-dlp"); tool != "" {
		return tool, nil, true
	}
	return "", nil, false
}

func downloadViaYtDlp(ctx context.Context, pythonPath, targetURL, dir string, report progressFunc) (string, string, error) {
	bin, prefix, ok := ytDlpCommand(pythonPath)
	if !ok {
		return "", "", errNoYtDlp
	}
	if report != nil {
		report(msg("Fetching video info", "Video bilgileri alınıyor"), 0.05)
	}

	args := append([]string{}, prefix...)
	args = append(args,
		"--no-playlist",
		"--newline",
		"--progress",
		"--write-info-json",
		"-f", "bv*[vcodec^=avc1][height<=1080]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b",
		"--merge-output-format", "mp4",
		"-o", filepath.Join(dir, "media.%(ext)s"),
	)
	if ff := findTool("ffmpeg"); ff != "" {
		args = append(args, "--ffmpeg-location", filepath.Dir(ff))
	}
	args = append(args, targetURL)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1")

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		pr.Close()
		return "", "", err
	}

	var tail []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			tail = append(tail, line)
			if len(tail) > 8 {
				tail = tail[1:]
			}
			if report == nil {
				continue
			}
			if m := ytDlpPctRe.FindStringSubmatch(line); m != nil {
				if pct, err := strconv.ParseFloat(m[1], 64); err == nil {
					report(msg("Downloading video", "Video indiriliyor"), 0.10+0.60*clamp(pct/100, 0, 1))
				}
			} else if strings.HasPrefix(line, "[Merger]") || strings.HasPrefix(line, "[Fixup") {
				report(msg("Merging video and audio", "Video ve ses birleştiriliyor"), 0.72)
			}
		}
	}()

	waitErr := cmd.Wait()
	pw.Close()
	<-done
	pr.Close()

	if waitErr != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		detail := ""
		for i := len(tail) - 1; i >= 0; i-- {
			if strings.HasPrefix(tail[i], "ERROR:") {
				detail = strings.TrimSpace(strings.TrimPrefix(tail[i], "ERROR:"))
				break
			}
		}
		if detail == "" && len(tail) > 0 {
			detail = tail[len(tail)-1]
		}
		return "", "", fmt.Errorf(msg("video could not be downloaded: %s", "video indirilemedi: %s"), detail)
	}

	var title string
	if infoBytes, err := os.ReadFile(filepath.Join(dir, "media.info.json")); err == nil {
		var meta struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(infoBytes, &meta) == nil {
			title = strings.TrimSpace(meta.Title)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".part") || strings.HasSuffix(lower, ".ytdl") {
			continue
		}
		return filepath.Join(dir, name), title, nil
	}
	return "", "", errors.New(msg("downloaded video file was not found", "indirilen video dosyası bulunamadı"))
}
