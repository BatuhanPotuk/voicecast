// Package studio is the dubbing backend: projects on disk, the Python audio
// engine and the ffmpeg work behind the VoiceCast window.
package studio

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Character is a voice found in the source file.
type Character struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Color     string  `json:"color"`
	Seconds   float64 `json:"seconds"`
	Reference string  `json:"reference"`
	Track     string  `json:"track"` // its own audio channel, timed like the source
	Added     bool    `json:"added"` // added by hand, still waiting for lines
}

// Line is one spoken sentence of the script.
type Line struct {
	ID           string  `json:"id"`
	CharacterID  string  `json:"characterId"`
	Start        float64 `json:"start"`
	End          float64 `json:"end"`
	Text         string  `json:"text"`
	OriginalText string  `json:"originalText,omitempty"` // backed up before automatic translation
	TakeID       string  `json:"takeId"`
	Swapped      bool    `json:"swapped"` // the separated voices are exchanged here
}

// Edits are the non destructive changes applied to a take.
type Edits struct {
	UseConverted bool    `json:"useConverted"`
	TrimStart    float64 `json:"trimStart"`
	TrimEnd      float64 `json:"trimEnd"`
	Offset       float64 `json:"offset"`
	GainDB       float64 `json:"gainDb"`
	Pitch        float64 `json:"pitch"`
	Speed        float64 `json:"speed"`
	FitLine      bool    `json:"fitLine"`
	Denoise      bool    `json:"denoise"`
	Compress     bool    `json:"compress"`
	Normalize    bool    `json:"normalize"`
	Echo         float64 `json:"echo"`
}

// Match is the similarity between a recording and a character, from 0 to 1.
type Match struct {
	CharacterID string  `json:"characterId"`
	Score       float64 `json:"score"`
}

// Take is one recording by the user. Paths are relative to the project folder.
type Take struct {
	ID        string  `json:"id"`
	LineID    string  `json:"lineId"`
	TargetID  string  `json:"targetId"`
	Raw       string  `json:"raw"`
	Converted string  `json:"converted"`
	Rendered  string  `json:"rendered"`
	Engine    string  `json:"engine"`
	RawLength float64 `json:"rawLength"`
	Duration  float64 `json:"duration"`
	Edits     Edits   `json:"edits"`
	Matches   []Match `json:"matches"`
	Warning   string  `json:"warning"`
	Revision  int     `json:"revision"`
}

// ProjectModels records which models built the project's transcript, characters and voice tracks.
type ProjectModels struct {
	Transcribe string `json:"transcribe,omitempty"`
	Embedding  string `json:"embedding,omitempty"`
	Separator  string `json:"separator,omitempty"`
	Pipeline   string `json:"pipeline,omitempty"`
}

// Project is everything known about one imported video or audio file.
type Project struct {
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	CreatedAt      string        `json:"createdAt"`
	Duration       float64       `json:"duration"` // length of the analyzed part
	Video          string        `json:"video"`    // playable video of the analyzed part
	Source         string        `json:"source"`   // the imported file; it may have moved since
	Preview        string        `json:"preview"`  // playable copy of the whole file, for choosing the part
	SourceDuration float64       `json:"sourceDuration"`
	RangeStart     float64       `json:"rangeStart"` // where the analyzed part begins in the file
	RangeEnd       float64       `json:"rangeEnd"`
	Language       string        `json:"language"`
	Method         string        `json:"method"`
	Models         ProjectModels `json:"models,omitempty"`
	Analyzed       bool          `json:"analyzed"`
	Characters     []Character   `json:"characters"`
	Lines          []Line        `json:"lines"`
	Takes          []Take        `json:"takes"`
	Channels       bool          `json:"channels"`         // character channels match the lines
	Notice         string        `json:"notice,omitempty"` // told to the user once, not saved
}

// wholeFile is the length of the imported file; projects saved before the range
// picker existed only know their own length.
func (p *Project) wholeFile() float64 {
	if p.SourceDuration > 0 {
		return p.SourceDuration
	}
	return p.Duration + p.RangeStart
}

// Summary is a project as shown in the project list.
type Summary struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"createdAt"`
	Duration   float64 `json:"duration"`
	Characters int     `json:"characters"`
	HasVideo   bool    `json:"hasVideo"`
}

var characterColors = []string{
	"#5B8DEF", "#E8638C", "#2FB67C", "#D98A1F", "#9B6BE8", "#1FA9C4", "#E4604E", "#7C9A2D",
}

func (p *Project) character(id string) *Character {
	i := slices.IndexFunc(p.Characters, func(c Character) bool { return c.ID == id })
	if i < 0 {
		return nil
	}
	return &p.Characters[i]
}

// lineCount is how many lines a character speaks.
func (p *Project) lineCount(id string) int {
	n := 0
	for _, l := range p.Lines {
		if l.CharacterID == id {
			n++
		}
	}
	return n
}

// addedCharacter creates a character by hand: it has no voice yet, so it is
// kept with empty samples until lines are given to it.
func (p *Project) addedCharacter() string {
	id := p.addCharacter()
	if c := p.character(id); c != nil {
		c.Added = true
	}
	return id
}

// removeCharacter drops a character that has no line left. One that still
// speaks must be emptied first, by moving its lines to another character.
func (p *Project) removeCharacter(id string) error {
	if p.character(id) == nil {
		return errors.New(msg("character not found", "karakter bulunamadı"))
	}
	if p.lineCount(id) > 0 {
		return errors.New(msg("this character still has lines; move them all to another character first", "bu karakterin replikleri var; önce hepsini başka bir karaktere taşıyın"))
	}
	p.Characters = slices.DeleteFunc(p.Characters, func(c Character) bool { return c.ID == id })
	// A recording must not point at a character that is gone.
	for i := range p.Takes {
		if p.Takes[i].TargetID == id {
			p.Takes[i].TargetID = ""
		}
	}
	return nil
}

func (p *Project) line(id string) *Line {
	i := slices.IndexFunc(p.Lines, func(l Line) bool { return l.ID == id })
	if i < 0 {
		return nil
	}
	return &p.Lines[i]
}

func (p *Project) take(id string) *Take {
	i := slices.IndexFunc(p.Takes, func(t Take) bool { return t.ID == id })
	if i < 0 {
		return nil
	}
	return &p.Takes[i]
}

// store keeps one folder per project under root.
type store struct {
	root string
	mu   sync.Mutex
}

var validID = regexp.MustCompile(`^[a-z0-9-]+$`)

func newID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func (s *store) dir(id string) (string, error) {
	if !validID.MatchString(id) {
		return "", errors.New(msg("invalid project id", "geçersiz proje kimliği"))
	}
	return filepath.Join(s.root, id), nil
}

func (s *store) load(id string) (*Project, error) {
	dir, err := s.dir(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "project.json"))
	if err != nil {
		return nil, fmt.Errorf(msg("project could not be read: %w", "proje okunamadı: %w"), err)
	}
	p := &Project{}
	if err := json.Unmarshal(data, p); err != nil {
		return nil, fmt.Errorf(msg("project file is corrupt: %w", "proje dosyası bozuk: %w"), err)
	}
	return p, nil
}

func (s *store) save(p *Project) error {
	dir, err := s.dir(p.ID)
	if err != nil {
		return err
	}
	// The window expects arrays, never null.
	if p.Characters == nil {
		p.Characters = []Character{}
	}
	if p.Lines == nil {
		p.Lines = []Line{}
	}
	if p.Takes == nil {
		p.Takes = []Take{}
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "project.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "project.json"))
}

// update changes a project under the lock, so slow engine calls never
// overwrite edits made while they were running.
func (s *store) update(id string, change func(*Project) error) (*Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if err := change(p); err != nil {
		return nil, err
	}
	return p, s.save(p)
}

func (s *store) list() ([]Summary, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p, err := s.load(e.Name())
		if err != nil {
			continue
		}
		out = append(out, Summary{
			ID: p.ID, Name: p.Name, CreatedAt: p.CreatedAt, Duration: p.Duration,
			Characters: len(p.Characters), HasVideo: p.Video != "" || p.Preview != "",
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}
