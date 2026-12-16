package studio

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
)

// Settings choose the models used to analyze a file.
type Settings struct {
	// Transcription (faster-whisper).
	TranscribeModel string `json:"transcribeModel"`
	Language        string `json:"language"` // empty: detect
	BeamSize        int    `json:"beamSize"`
	VAD             bool   `json:"vad"`

	// Finding the characters.
	Pipeline       string  `json:"pipeline"` // a diarization pipeline; empty: compare voice prints
	EmbeddingModel string  `json:"embeddingModel"`
	Threshold      float64 `json:"threshold"`
	MinSeconds     float64 `json:"minSeconds"`
	Speakers       int     `json:"speakers"` // 0: detect

	// Splitting people who speak at the same time.
	SeparatorModel string `json:"separatorModel"`

	// Extra folders searched for models.
	ModelFolders []string `json:"modelFolders"`

	// Compute device: "auto", "cuda", "mps", or "cpu".
	Device string `json:"device"`

	// Google YouTube Data API v3 key for searching and reading YouTube video info.
	YouTubeAPIKey string `json:"youtubeApiKey"`

	// Optional external HTTP API for fetching video/audio from web links (e.g. YouTube).
	MediaAPIURL string `json:"mediaApiUrl"`
	MediaAPIKey string `json:"mediaApiKey"`
}

// defaultThreshold returns the recommended cosine clustering threshold for an embedding model.
func defaultThreshold(embeddingModel string) float64 {
	lower := strings.ToLower(embeddingModel)
	for _, mark := range []string{"wespeaker", "ecapa", "eres2net", "campplus", "speechbrain"} {
		if strings.Contains(lower, mark) {
			return 0.70
		}
	}
	return 0.80
}

func defaultSettings() Settings {
	return Settings{
		TranscribeModel: whisperNames["large-v3-turbo"],
		BeamSize:        5,
		VAD:             false,
		EmbeddingModel:  "pyannote/wespeaker-voxceleb-resnet34-LM",
		Threshold:       0.7,
		MinSeconds:      0.4,
		SeparatorModel:  "alibabasglab/MossFormer2_SS_16K",
		ModelFolders:    []string{},
		Device:          "auto",
	}
}

// Short names that earlier versions stored, and what faster-whisper calls them.
var whisperNames = map[string]string{
	"base":           "Systran/faster-whisper-base",
	"small":          "Systran/faster-whisper-small",
	"medium":         "Systran/faster-whisper-medium",
	"large-v3":       "Systran/faster-whisper-large-v3",
	"large-v3-turbo": "mobiuslabsgmbh/faster-whisper-large-v3-turbo",
}

// clean replaces missing or out of range values.
func (s Settings) clean() Settings {
	d := defaultSettings()
	if s.TranscribeModel = strings.TrimSpace(s.TranscribeModel); s.TranscribeModel == "" {
		s.TranscribeModel = d.TranscribeModel
	}
	if full, ok := whisperNames[s.TranscribeModel]; ok {
		s.TranscribeModel = full
	}
	if s.EmbeddingModel = strings.TrimSpace(s.EmbeddingModel); s.EmbeddingModel == "" {
		s.EmbeddingModel = d.EmbeddingModel
	}
	if s.SeparatorModel = strings.TrimSpace(s.SeparatorModel); s.SeparatorModel == "" {
		s.SeparatorModel = d.SeparatorModel
	}
	if s.ModelFolders == nil {
		s.ModelFolders = []string{}
	}
	if s.BeamSize < 1 || s.BeamSize > 10 {
		s.BeamSize = d.BeamSize
	}
	s.Threshold = clamp(s.Threshold, 0.3, 1.2)
	s.MinSeconds = clamp(s.MinSeconds, 0, 3)
	s.Speakers = int(clamp(float64(s.Speakers), 0, 30))
	s.Device = strings.ToLower(strings.TrimSpace(s.Device))
	switch s.Device {
	case "auto", "cuda", "mps", "cpu":
	default:
		s.Device = "auto"
	}
	s.YouTubeAPIKey = strings.TrimSpace(s.YouTubeAPIKey)
	s.MediaAPIURL = strings.TrimSpace(s.MediaAPIURL)
	s.MediaAPIKey = strings.TrimSpace(s.MediaAPIKey)
	return s
}

func (s Settings) youtubeKey() string {
	if k := strings.TrimSpace(s.YouTubeAPIKey); k != "" {
		return k
	}
	return strings.TrimSpace(os.Getenv("YOUTUBE_API_KEY"))
}

// diarize is the part of the settings the engine needs to find characters.
func (s Settings) diarize() map[string]any {
	return map[string]any{
		"pipeline": s.Pipeline, "embeddingModel": s.EmbeddingModel,
		"threshold": s.Threshold, "minSeconds": s.MinSeconds,
		"separatorModel": s.SeparatorModel, "device": s.Device,
	}
}

func loadSettings(path string) Settings {
	s := defaultSettings()
	if data, err := os.ReadFile(path); err == nil {
		// Keys missing from the file keep their default.
		if json.Unmarshal(data, &s) != nil {
			return defaultSettings()
		}
	}
	return s.clean()
}

func saveSettings(path string, s Settings) (Settings, error) {
	s = s.clean()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return s, err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return s, errors.New(msg("settings could not be saved: ", "ayarlar kaydedilemedi: ") + err.Error())
	}
	return s, nil
}
