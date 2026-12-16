package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// youtubeAPIBase can be overridden in tests.
var youtubeAPIBase = "https://www.googleapis.com/youtube/v3"

var (
	ytIDRe       = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	isoDurRe     = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)
)

// YouTubeVideo is one video returned by Google's YouTube Data API v3.
type YouTubeVideo struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Channel     string  `json:"channel"`
	Thumbnail   string  `json:"thumbnail"`
	Duration    float64 `json:"duration"`
	URL         string  `json:"url"`
	PublishedAt string  `json:"publishedAt"`
}

// HasYouTubeAPIKey reports whether a Google YouTube Data API v3 key is configured
// in Settings or the YOUTUBE_API_KEY environment variable.
func (s *Service) HasYouTubeAPIKey() bool {
	return s.Settings().youtubeKey() != ""
}

// YouTubeLookup resolves a YouTube link or searches YouTube videos via the
// official Google YouTube Data API v3 using the configured API key.
func (s *Service) YouTubeLookup(queryOrURL string) ([]YouTubeVideo, error) {
	queryOrURL = strings.TrimSpace(queryOrURL)
	if queryOrURL == "" {
		return nil, errors.New(msg("enter a YouTube link or search query", "bir YouTube linki veya arama kelimesi girin"))
	}
	key := s.Settings().youtubeKey()
	if key == "" {
		return nil, errors.New(msg(
			"YouTube Data API v3 key is required. Add your API key in Settings.",
			"YouTube Data API v3 anahtarı gerekli. Ayarlar'dan API anahtarınızı ekleyin.",
		))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if id := extractYouTubeID(queryOrURL); id != "" {
		videos, err := youtubeFetchByIDs(ctx, key, []string{id})
		if err != nil {
			return nil, err
		}
		if len(videos) == 0 {
			return nil, errors.New(msg("YouTube video not found or unavailable", "YouTube videosu bulunamadı veya erişilemiyor"))
		}
		return videos, nil
	}

	return youtubeSearch(ctx, key, queryOrURL, 6)
}

// extractYouTubeID returns the 11-character video ID if raw is a YouTube URL.
func extractYouTubeID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") && (strings.Contains(strings.ToLower(raw), "youtube.com/") || strings.Contains(strings.ToLower(raw), "youtu.be/")) {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")

	var id string
	switch host {
	case "youtu.be":
		if len(parts) > 0 {
			id = parts[0]
		}
	case "youtube.com", "m.youtube.com", "music.youtube.com", "youtube-nocookie.com":
		if v := u.Query().Get("v"); v != "" {
			id = v
		} else if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live" || parts[0] == "v") {
			id = parts[1]
		}
	default:
		return ""
	}
	if ytIDRe.MatchString(id) {
		return id
	}
	return ""
}

func parseISO8601Duration(raw string) float64 {
	m := isoDurRe.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return 0
	}
	toSec := func(s string) float64 {
		if s == "" {
			return 0
		}
		v, _ := strconv.Atoi(s)
		return float64(v)
	}
	return toSec(m[1])*86400 + toSec(m[2])*3600 + toSec(m[3])*60 + toSec(m[4])
}

func youtubeAPIError(status int, body []byte) error {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
			Errors  []struct {
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"errors"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		for _, e := range parsed.Error.Errors {
			switch e.Reason {
			case "keyInvalid":
				return errors.New(msg("YouTube API key is invalid. Check your key in Settings.", "YouTube API anahtarı geçersiz. Ayarlar'daki anahtarınızı kontrol edin."))
			case "quotaExceeded", "dailyLimitExceeded":
				return errors.New(msg("YouTube API daily quota exceeded.", "YouTube API günlük kotası doldu."))
			case "accessNotConfigured":
				return errors.New(msg("YouTube Data API v3 is not enabled for this Google Cloud key.", "Bu Google Cloud anahtarı için YouTube Data API v3 etkinleştirilmemiş."))
			}
		}
		if m := strings.TrimSpace(parsed.Error.Message); m != "" {
			return fmt.Errorf(msg("YouTube API error: %s", "YouTube API hatası: %s"), html.UnescapeString(m))
		}
	}
	return fmt.Errorf(msg("YouTube API returned status %d", "YouTube API %d durum kodu döndürdü"), status)
}

func youtubeGetJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := mediaHTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf(msg("YouTube API could not be reached: %w", "YouTube API'sine ulaşılamadı: %w"), err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return youtubeAPIError(resp.StatusCode, body)
	}
	return json.Unmarshal(body, out)
}

func youtubeFetchByIDs(ctx context.Context, apiKey string, ids []string) ([]YouTubeVideo, error) {
	if len(ids) == 0 {
		return []YouTubeVideo{}, nil
	}
	q := url.Values{}
	q.Set("part", "snippet,contentDetails")
	q.Set("id", strings.Join(ids, ","))
	q.Set("key", apiKey)

	var resp struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				Title        string `json:"title"`
				ChannelTitle string `json:"channelTitle"`
				PublishedAt  string `json:"publishedAt"`
				Thumbnails   struct {
					Medium  struct{ URL string `json:"url"` } `json:"medium"`
					High    struct{ URL string `json:"url"` } `json:"high"`
					Default struct{ URL string `json:"url"` } `json:"default"`
				} `json:"thumbnails"`
			} `json:"snippet"`
			ContentDetails struct {
				Duration string `json:"duration"`
			} `json:"contentDetails"`
		} `json:"items"`
	}
	if err := youtubeGetJSON(ctx, youtubeAPIBase+"/videos?"+q.Encode(), &resp); err != nil {
		return nil, err
	}

	byID := make(map[string]YouTubeVideo, len(resp.Items))
	for _, item := range resp.Items {
		thumb := item.Snippet.Thumbnails.Medium.URL
		if thumb == "" {
			thumb = item.Snippet.Thumbnails.High.URL
		}
		if thumb == "" {
			thumb = item.Snippet.Thumbnails.Default.URL
		}
		byID[item.ID] = YouTubeVideo{
			ID:          item.ID,
			Title:       html.UnescapeString(strings.TrimSpace(item.Snippet.Title)),
			Channel:     html.UnescapeString(strings.TrimSpace(item.Snippet.ChannelTitle)),
			Thumbnail:   thumb,
			Duration:    parseISO8601Duration(item.ContentDetails.Duration),
			URL:         "https://www.youtube.com/watch?v=" + item.ID,
			PublishedAt: item.Snippet.PublishedAt,
		}
	}

	out := make([]YouTubeVideo, 0, len(byID))
	for _, id := range ids {
		if v, ok := byID[id]; ok {
			out = append(out, v)
		}
	}
	return out, nil
}

func youtubeSearch(ctx context.Context, apiKey, query string, maxResults int) ([]YouTubeVideo, error) {
	q := url.Values{}
	q.Set("part", "snippet")
	q.Set("type", "video")
	q.Set("maxResults", strconv.Itoa(maxResults))
	q.Set("q", query)
	q.Set("key", apiKey)

	var resp struct {
		Items []struct {
			ID struct {
				VideoID string `json:"videoId"`
			} `json:"id"`
		} `json:"items"`
	}
	if err := youtubeGetJSON(ctx, youtubeAPIBase+"/search?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	var ids []string
	for _, item := range resp.Items {
		if ytIDRe.MatchString(item.ID.VideoID) {
			ids = append(ids, item.ID.VideoID)
		}
	}
	return youtubeFetchByIDs(ctx, apiKey, ids)
}
