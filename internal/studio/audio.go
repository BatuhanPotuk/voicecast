package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const mixRate = 48000

// managedBin is the app's own tools folder (ffmpeg installed with the engine).
// It is empty when the app runs from a project checkout.
var managedBin string

// findTool looks on PATH first; apps started from Finder get a bare PATH, so
// the usual install folders are tried as well.
func findTool(name string) string {
	if managedBin != "" {
		path := filepath.Join(managedBin, exeName(name))
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"}
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func ffmpeg(args ...string) error {
	return ffmpegContext(context.Background(), args...)
}

func ffmpegContext(ctx context.Context, args ...string) error {
	tool := findTool("ffmpeg")
	if tool == "" {
		return errors.New(msg("ffmpeg not found; run the installation from Settings", "ffmpeg bulunamadı; Ayarlar'dan kurulumu çalıştırın"))
	}
	cmd := exec.CommandContext(ctx, tool, append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return errors.New(msg("cancelled", "iptal edildi"))
		}
		return fmt.Errorf("ffmpeg: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

type mediaInfo struct {
	Duration   float64
	HasAudio   bool
	VideoCodec string // empty when there is no real video stream
}

func probe(path string) (mediaInfo, error) {
	var info mediaInfo
	tool := findTool("ffprobe")
	if tool == "" {
		return info, errors.New(msg("ffprobe not found; run the installation from Settings", "ffprobe bulunamadı; Ayarlar'dan kurulumu çalıştırın"))
	}
	out, err := exec.Command(tool, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", path).Output()
	if err != nil {
		return info, fmt.Errorf(msg("file could not be read: %s", "dosya okunamadı: %s"), filepath.Base(path))
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Type        string `json:"codec_type"`
			Codec       string `json:"codec_name"`
			Disposition struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return info, err
	}
	info.Duration, _ = strconv.ParseFloat(parsed.Format.Duration, 64)
	for _, s := range parsed.Streams {
		switch {
		case s.Type == "audio":
			info.HasAudio = true
		case s.Type == "video" && s.Disposition.AttachedPic == 0 && info.VideoCodec == "":
			info.VideoCodec = s.Codec
		}
	}
	return info, nil
}

// prepareVideo copies the whole video into the project as a file the webview
// can play, converting it only when the format needs it. name is the base name
// inside the project, without the extension.
func prepareVideo(source, dir, codec, name string) (string, error) {
	ext := strings.ToLower(filepath.Ext(source))
	playable := (codec == "h264" || codec == "hevc") && (ext == ".mp4" || ext == ".mov" || ext == ".m4v")
	if playable {
		file := name + ext
		return file, copyFile(source, filepath.Join(dir, file))
	}
	return name + ".mp4", ffmpeg("-i", source, "-map", "0:v:0", "-map", "0:a:0",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "22", "-pix_fmt", "yuv420p",
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:a", "aac", filepath.Join(dir, name+".mp4"))
}

// trimAudio writes the part between start and end of a file as the stereo
// soundtrack the engine reads.
func trimAudio(from, to string, start, end float64) error {
	return ffmpeg("-ss", num(start), "-i", from, "-t", num(end-start), "-vn",
		"-ac", "2", "-ar", "44100", to)
}

// trimVideo writes the part between start and end of a playable video as
// another playable video.
func trimVideo(from, to string, start, end float64) error {
	return ffmpeg("-ss", num(start), "-i", from, "-t", num(end-start),
		"-map", "0:v:0", "-map", "0:a:0?",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "22", "-pix_fmt", "yuv420p",
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:a", "aac", to)
}

// shareFile gives a file a second name without copying its bytes, so a whole
// file project costs no extra space. Filesystems without links get a real copy.
func shareFile(from, to string) error {
	if filepath.Clean(from) == filepath.Clean(to) {
		return nil
	}
	os.Remove(to)
	if err := os.Link(from, to); err == nil {
		return nil
	}
	return copyFile(from, to)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }

func clamp(v, low, high float64) float64 { return math.Max(low, math.Min(high, v)) }

// recordingGain judges a new recording from its levels in dBFS. silent means
// there is nothing usable in it; otherwise gain is how much to raise a quiet one.
func recordingGain(speech bool, peak, loud float64) (gain float64, silent bool) {
	if !speech || loud < -60 {
		return 0, true
	}
	if peak < -9 {
		gain = math.Min(30, -3-peak)
	}
	return gain, false
}

// takeFilters builds the ffmpeg filter chain for a take. lineLength is zero for
// takes that do not belong to a line. normGainDB is a pre-measured static gain
// applied when Normalize is enabled, avoiding single-pass dynamic loudnorm
// pumping on short dubbing clips.
func takeFilters(e Edits, rawLength, lineLength, normGainDB float64) string {
	start := clamp(e.TrimStart, 0, rawLength)
	end := clamp(rawLength-e.TrimEnd, start+0.05, math.Max(rawLength, start+0.05))
	chain := []string{
		fmt.Sprintf("atrim=start=%s:end=%s", num(start), num(end)),
		"asetpts=PTS-STARTPTS",
		fmt.Sprintf("aresample=%d", mixRate),
	}
	if e.Denoise || e.Normalize {
		chain = append(chain, "highpass=f=60")
	}
	if e.Denoise {
		chain = append(chain, "afftdn=nf=-28")
	}
	if e.Pitch != 0 {
		factor := math.Pow(2, clamp(e.Pitch, -12, 12)/12)
		chain = append(chain,
			fmt.Sprintf("asetrate=%d", int(math.Round(mixRate*factor))),
			fmt.Sprintf("aresample=%d", mixRate),
			"atempo="+num(1/factor))
	}

	speed := e.Speed
	if speed <= 0 {
		speed = 1
	}
	speed = clamp(speed, 0.5, 2)
	if e.FitLine && lineLength > 0 {
		// Stretch toward the line, but never far enough to sound unnatural.
		speed = clamp((end-start)/lineLength, 0.8, 1.35)
	}
	if math.Abs(speed-1) > 0.005 {
		chain = append(chain, "atempo="+num(speed))
	}
	if e.Compress {
		chain = append(chain, "acompressor=threshold=-18dB:ratio=3:attack=8:release=120:makeup=2")
	}
	if e.Echo > 0 {
		chain = append(chain, "aecho=0.8:0.85:45|90:"+num(clamp(e.Echo, 0, 1)*0.5)+"|"+num(clamp(e.Echo, 0, 1)*0.3))
	}
	totalGain := clamp(e.GainDB, -30, 18)
	if e.Normalize {
		totalGain += normGainDB
	}
	if math.Abs(totalGain) > 0.05 {
		chain = append(chain, "volume="+num(totalGain)+"dB")
	}
	if e.Normalize || totalGain > 0 {
		chain = append(chain, "alimiter=limit=0.95:level=false")
	}
	return strings.Join(chain, ",")
}

// measureLinearNorm computes a constant gain (dB) so a take sits near normal
// dialogue loudness (-15 dB mean) without clipping (peak <= -1.5 dBFS) and
// without the dynamic pumping that single-pass loudnorm causes on short clips.
func measureLinearNorm(sourcePath, filterChain string) float64 {
	tool := findTool("ffmpeg")
	if tool == "" {
		return 0
	}
	out, err := exec.Command(tool, "-hide_banner", "-i", sourcePath,
		"-af", filterChain+",volumedetect", "-f", "null", "-").CombinedOutput()
	if err != nil {
		return 0
	}
	var meanVol, maxVol float64
	var hasMean, hasMax bool
	for _, line := range strings.Split(string(out), "\n") {
		if idx := strings.Index(line, "mean_volume:"); idx >= 0 {
			fields := strings.Fields(line[idx+len("mean_volume:"):])
			if len(fields) > 0 {
				if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
					meanVol, hasMean = v, true
				}
			}
		} else if idx := strings.Index(line, "max_volume:"); idx >= 0 {
			fields := strings.Fields(line[idx+len("max_volume:"):])
			if len(fields) > 0 {
				if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
					maxVol, hasMax = v, true
				}
			}
		}
	}
	if !hasMean || !hasMax || meanVol <= -65 {
		return 0
	}
	gain := -15.0 - meanVol
	if maxVol+gain > -1.5 {
		gain = -1.5 - maxVol
	}
	return clamp(gain, -12, 18)
}

// renderTake writes the edited version of a take and returns its length.
func renderTake(dir string, t *Take, lineLength float64) error {
	source := t.Raw
	if t.Edits.UseConverted && t.Converted != "" {
		source = t.Converted
	}
	srcPath := filepath.Join(dir, source)
	var normGain float64
	if t.Edits.Normalize {
		preEdits := t.Edits
		preEdits.Normalize = false
		preEdits.GainDB = 0
		normGain = measureLinearNorm(srcPath, takeFilters(preEdits, t.RawLength, lineLength, 0))
	}
	out := "takes/" + t.ID + ".mix.wav"
	err := ffmpeg("-i", srcPath,
		"-af", takeFilters(t.Edits, t.RawLength, lineLength, normGain),
		"-ar", strconv.Itoa(mixRate), "-ac", "1", filepath.Join(dir, out))
	if err != nil {
		return err
	}
	info, err := probe(filepath.Join(dir, out))
	if err != nil {
		return err
	}
	t.Rendered, t.Duration = out, info.Duration
	t.Revision++
	return nil
}

type placedTake struct {
	path     string
	start    float64
	lineFrom float64
	lineTo   float64
	line     Line
}

func placedTakes(dir string, p *Project) []placedTake {
	var out []placedTake
	for _, line := range p.Lines {
		t := p.take(line.TakeID)
		if t == nil || t.Rendered == "" {
			continue
		}
		start := math.Max(0, line.Start+t.Edits.Offset)
		out = append(out, placedTake{
			path:     filepath.Join(dir, t.Rendered),
			start:    start,
			lineFrom: math.Min(line.Start, start),
			lineTo:   math.Max(line.End, start+t.Duration),
			line:     line,
		})
	}
	return out
}

type span struct{ from, to float64 }

// without cuts the stretch [from, to] out of the spans.
func without(spans []span, from, to float64) []span {
	var out []span
	for _, s := range spans {
		if to <= s.from || from >= s.to {
			out = append(out, s)
			continue
		}
		if from > s.from {
			out = append(out, span{s.from, from})
		}
		if to < s.to {
			out = append(out, span{to, s.to})
		}
	}
	return out
}

// stillSpoken finds, per character, what must be heard again after the dubbed
// lines were silenced: lines without a take that fall inside a silenced
// stretch, whether they are spoken at the same time or a long take runs into them.
func stillSpoken(p *Project, takes []placedTake) map[string][]span {
	dubbed := map[string]bool{}
	for _, t := range takes {
		dubbed[t.line.ID] = true
	}
	out := map[string][]span{}
	for _, l := range p.Lines {
		if dubbed[l.ID] {
			continue
		}
		var parts []span
		for _, t := range takes {
			if from, to := math.Max(l.Start, t.lineFrom), math.Min(l.End, t.lineTo); to > from {
				parts = append(parts, span{from, to})
			}
		}
		// Never bring back the very voice a take replaces.
		for _, t := range takes {
			if t.line.CharacterID == l.CharacterID {
				parts = without(parts, t.line.Start, t.line.End)
			}
		}
		if len(parts) > 0 {
			out[l.CharacterID] = append(out[l.CharacterID], parts...)
		}
	}
	return out
}

func during(spans []span) string {
	terms := make([]string, len(spans))
	for i, s := range spans {
		terms[i] = fmt.Sprintf("between(t,%s,%s)", num(s.from), num(s.to))
	}
	return strings.Join(terms, "+")
}

// mixDub lays every selected take over the background. With keepOriginal the
// original voices stay audible on the lines that have no take yet.
func mixDub(dir string, p *Project, keepOriginal bool, out string) error {
	takes := placedTakes(dir, p)
	format := fmt.Sprintf("aresample=%d,aformat=channel_layouts=stereo", mixRate)
	// Short frames, so that muting starts and stops where it should.
	gated := format + ",asetnsamples=n=480:p=0"

	inputs := []string{"-i", filepath.Join(dir, "background.wav")}
	graph := []string{"[0:a]" + format + "[bg]"}
	labels := "[bg]"
	next := 1
	add := func(path, chain string) {
		label := fmt.Sprintf("[a%d]", next)
		inputs = append(inputs, "-i", path)
		graph = append(graph, fmt.Sprintf("[%d:a]%s%s", next, chain, label))
		labels += label
		next++
	}

	if keepOriginal {
		var muted []span
		for _, t := range takes {
			muted = append(muted, span{t.lineFrom, t.lineTo})
		}
		chain := gated
		if len(muted) > 0 {
			chain += ",volume=0:enable='" + during(muted) + "'"
		}
		add(filepath.Join(dir, "vocals.wav"), chain)

		spoken := stillSpoken(p, takes)
		for _, c := range p.Characters {
			parts := spoken[c.ID]
			if len(parts) == 0 {
				continue
			}
			source := filepath.Join(dir, "vocals.wav")
			if c.Track != "" {
				source = filepath.Join(dir, c.Track)
			}
			add(source, gated+",volume=0:enable='not("+during(parts)+")'")
		}
	}

	// Mono takes must be copied to both stereo channels at 0 dB (not -3 dB from
	// swresample's default channel_layouts upmix) so dub volume matches the booth.
	takeFormat := fmt.Sprintf("aresample=%d,pan=stereo|c0=c0|c1=c0", mixRate)
	for _, t := range takes {
		add(t.path, fmt.Sprintf("%s,adelay=%d:all=1", takeFormat, int(t.start*1000)))
	}

	graph = append(graph, fmt.Sprintf("%samix=inputs=%d:duration=first:normalize=0,alimiter=limit=0.97:level=false[out]", labels, next))

	args := append(inputs, "-filter_complex", strings.Join(graph, ";"), "-map", "[out]", "-ar", strconv.Itoa(mixRate), out)
	return ffmpeg(args...)
}

func srtTime(seconds float64) string {
	ms := int(math.Round(seconds * 1000))
	return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

var unsafeName = strings.NewReplacer("/", "-", "\\", "-", ":", "-", "*", "", "?", "", "\"", "", "<", "", ">", "", "|", "")

// exportAssets writes one audio file for each chosen character (all when the
// list is empty) into folder, at the original timing. With background it adds
// the background and the whole separated voice track.
func exportAssets(dir string, p *Project, folder string, characterIDs []string, background bool) error {
	if background {
		for _, name := range []string{"background.wav", "vocals.wav"} {
			if err := copyFile(filepath.Join(dir, name), filepath.Join(folder, name)); err != nil {
				return err
			}
		}
	}

	for _, c := range p.Characters {
		if len(characterIDs) > 0 && !slices.Contains(characterIDs, c.ID) {
			continue
		}
		name := fmt.Sprintf("%s_%s.wav", c.ID, unsafeName.Replace(c.Name))
		if c.Track != "" {
			if err := ffmpeg("-i", filepath.Join(dir, c.Track), filepath.Join(folder, name)); err != nil {
				return err
			}
			continue
		}
		var spans []string
		for _, l := range p.Lines {
			if l.CharacterID == c.ID {
				spans = append(spans, fmt.Sprintf("between(t,%s,%s)", num(l.Start-0.05), num(l.End+0.1)))
			}
		}
		if len(spans) == 0 {
			continue
		}
		err := ffmpeg("-i", filepath.Join(dir, "vocals.wav"),
			"-af", "volume=0:enable='not("+strings.Join(spans, "+")+")'",
			filepath.Join(folder, name))
		if err != nil {
			return err
		}
	}
	return nil
}
