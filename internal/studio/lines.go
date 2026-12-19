package studio

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// A shorter stretch holds too little sound to belong to anyone.
const minLineSeconds = 0.2

func (p *Project) addCharacter() string {
	n := 1
	for p.character("c"+strconv.Itoa(n)) != nil {
		n++
	}
	id := "c" + strconv.Itoa(n)
	p.Characters = append(p.Characters, Character{
		ID: id, Name: fmt.Sprintf(msg("Character %d", "Karakter %d"), n),
		Color: characterColors[(n-1)%len(characterColors)],
	})
	return id
}

func (p *Project) nextLineID() string {
	last := 0
	for _, l := range p.Lines {
		if n, err := strconv.Atoi(strings.TrimPrefix(l.ID, "l")); err == nil {
			last = max(last, n)
		}
	}
	return "l" + strconv.Itoa(last+1)
}

// SaveLine writes a line entered by hand. An empty ID adds a line and an empty
// CharacterID creates a new character for it. The take of a line is kept.
func (s *Service) SaveLine(id string, line Line) (*Project, error) {
	voicesChanged := false // reference clips and voice prints are out of date
	var refit []string     // takes stretched to a length that changed
	p, err := s.store.update(id, func(p *Project) error {
		if !p.Analyzed {
			return errors.New(msg("analyze the file first", "önce dosyayı analiz edin"))
		}
		line.Start, line.End = max(0, line.Start), min(line.End, p.Duration)
		if line.End-line.Start < minLineSeconds {
			return errors.New(msg("the end must be at least 0.2 seconds after the start and inside the file", "bitiş, başlangıçtan en az 0,2 saniye sonra ve dosyanın içinde olmalı"))
		}
		if line.CharacterID == "" {
			line.CharacterID = p.addCharacter()
		} else if p.character(line.CharacterID) == nil {
			return errors.New(msg("character not found", "karakter bulunamadı"))
		}
		line.Text = strings.TrimSpace(line.Text)

		if line.ID == "" {
			line.ID, line.TakeID = p.nextLineID(), ""
			p.Lines = append(p.Lines, line)
			voicesChanged = true
		} else {
			old := p.line(line.ID)
			if old == nil {
				return errors.New(msg("line not found", "satır bulunamadı"))
			}
			voicesChanged = old.Start != line.Start || old.End != line.End || old.CharacterID != line.CharacterID
			if math.Abs((old.End-old.Start)-(line.End-line.Start)) > 0.001 {
				for _, t := range p.Takes {
					if t.LineID == line.ID && t.Edits.FitLine {
						refit = append(refit, t.ID)
					}
				}
			}
			line.TakeID, line.Swapped, line.OriginalText = old.TakeID, old.Swapped, old.OriginalText
			*old = line
		}
		slices.SortStableFunc(p.Lines, func(a, b Line) int { return cmp.Compare(a.Start, b.Start) })
		return nil
	})
	if err != nil || !voicesChanged {
		return p, err
	}
	if err := s.renderAgain(id, refit); err != nil {
		return nil, err
	}
	return s.rebuildCharacters(id)
}

// DeleteLine removes a line. Its recordings are kept as free takes.
func (s *Service) DeleteLine(id, lineID string) (*Project, error) {
	var refit []string
	_, err := s.store.update(id, func(p *Project) error {
		if p.line(lineID) == nil {
			return errors.New(msg("line not found", "satır bulunamadı"))
		}
		p.Lines = slices.DeleteFunc(p.Lines, func(l Line) bool { return l.ID == lineID })
		for i := range p.Takes {
			t := &p.Takes[i]
			if t.LineID != lineID {
				continue
			}
			t.LineID = ""
			if t.Edits.FitLine {
				t.Edits.FitLine = false
				refit = append(refit, t.ID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.renderAgain(id, refit); err != nil {
		return nil, err
	}
	return s.rebuildCharacters(id)
}

// simultaneous reports whether two characters speak at once on these lines.
func simultaneous(a, b Line) bool {
	return a.ID != b.ID && a.CharacterID != b.CharacterID && a.Start < b.End && b.Start < a.End
}

// SwapVoices exchanges the two separated voices where a line is spoken at the
// same time as another, for when each went to the wrong character.
func (s *Service) SwapVoices(id, lineID string) (*Project, error) {
	_, err := s.store.update(id, func(p *Project) error {
		l := p.line(lineID)
		if l == nil {
			return errors.New(msg("line not found", "satır bulunamadı"))
		}
		swapped, found := l.Swapped, false
		for i := range p.Lines {
			if simultaneous(*l, p.Lines[i]) {
				found = true
				swapped = swapped || p.Lines[i].Swapped
				p.Lines[i].Swapped = false
			}
		}
		if !found {
			return errors.New(msg("this line does not overlap another character", "bu replik başka bir karakterle aynı anda değil"))
		}
		l.Swapped = !swapped
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.rebuildCharacters(id)
}

// renderAgain renders takes whose line changed under them.
func (s *Service) renderAgain(id string, takeIDs []string) error {
	dir, err := s.store.dir(id)
	if err != nil {
		return err
	}
	for _, takeID := range takeIDs {
		p, err := s.store.load(id)
		if err != nil {
			return err
		}
		found := p.take(takeID)
		if found == nil {
			continue
		}
		t := *found
		if err := renderTake(dir, &t, lineLength(p, t.LineID)); err != nil {
			return err
		}
		_, err = s.store.update(id, func(p *Project) error {
			if current := p.take(takeID); current != nil {
				*current = t
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
