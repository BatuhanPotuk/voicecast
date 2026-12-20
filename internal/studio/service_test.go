package studio

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestTakeFiltersFitIsClamped(t *testing.T) {
	// 6 s of speech on a 2 s line would need 3x; it must stop at 1.35.
	got := takeFilters(Edits{FitLine: true}, 6, 2, 0)
	if !strings.Contains(got, "atempo=1.3500") {
		t.Fatalf("fit not clamped: %s", got)
	}
	// Linear normalization must never use single-pass dynamic loudnorm.
	norm := takeFilters(Edits{Normalize: true}, 2, 2, 4.5)
	if strings.Contains(norm, "loudnorm") || !strings.Contains(norm, "volume=4.5000dB") {
		t.Fatalf("unexpected normalize filter: %s", norm)
	}
}

func TestMixDubPreservesMonoTakeVolume(t *testing.T) {
	ffmpegOrSkip(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "takes"), 0o755)
	// Silent background and vocals so the mixed output contains only the dubbed take.
	if err := ffmpeg("-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "2", filepath.Join(dir, "background.wav")); err != nil {
		t.Fatal(err)
	}
	if err := ffmpeg("-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "2", filepath.Join(dir, "vocals.wav")); err != nil {
		t.Fatal(err)
	}
	// Mono 440 Hz sine (lavfi sine defaults to ~ -23 dB mean; boost to ~ -18 dB).
	takePath := filepath.Join(dir, "takes", "t1.mix.wav")
	if err := ffmpeg("-f", "lavfi", "-i", "sine=frequency=440:duration=2.0", "-af", "volume=6dB", "-ar", "48000", "-ac", "1", takePath); err != nil {
		t.Fatal(err)
	}
	before := measureLinearNorm(takePath, "anull")
	p := &Project{
		ID: "p1", Duration: 2,
		Characters: []Character{{ID: "c1"}},
		Lines:      []Line{{ID: "l1", CharacterID: "c1", Start: 0, End: 2, TakeID: "t1"}},
		Takes:      []Take{{ID: "t1", LineID: "l1", Rendered: "takes/t1.mix.wav", Duration: 2}},
	}
	out := filepath.Join(dir, "mix.wav")
	if err := mixDub(dir, p, true, out); err != nil {
		t.Fatal(err)
	}
	// Check that pan=stereo kept the mono take within 0.2 dB of its input level (not -3.0 dB!).
	after := measureLinearNorm(out, "anull")
	if math.Abs(after-before) > 0.2 {
		t.Fatalf("mono take level shifted in mixDub: before=%.2f dB, after=%.2f dB (diff %+.2f dB)", before, after, after-before)
	}
}

func TestSettingsSurviveBadValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if got := loadSettings(path); !reflect.DeepEqual(got, defaultSettings()) {
		t.Fatalf("missing file: %+v", got)
	}
	os.WriteFile(path, []byte(`{"transcribeModel":"medium"}`), 0o644)
	if got := loadSettings(path); got.TranscribeModel != "Systran/faster-whisper-medium" || got.VAD || got.Threshold != 0.7 || got.Device != "auto" {
		t.Fatalf("partial file must keep other defaults: %+v", got)
	}
	got, err := saveSettings(path, Settings{BeamSize: 99, Threshold: 5, Device: "tpu"})
	if err != nil || got.ModelFolders == nil || got.BeamSize != 5 || got.Threshold != 1.2 || got.Device != "auto" {
		t.Fatalf("bad values: %+v %v", got, err)
	}
	for _, dev := range []string{"mps", "cpu", "cuda", "auto"} {
		if saved, err := saveSettings(path, Settings{Device: dev}); err != nil || saved.Device != dev {
			t.Fatalf("device %s: got %q, %v", dev, saved.Device, err)
		}
	}
}

func TestModelsFoundByTheirFiles(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		full := filepath.Join(root, path)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(content), 0o644)
	}
	write("speech/model.bin", "x")
	write("speech/vocabulary.txt", "x")
	write("speech/config.json", `{"alignment_heads":[]}`)
	write("hf-whisper/config.json", `{"model_type":"whisper"}`)
	write("hf-whisper/model.safetensors", "x")
	write("hf-bert/config.json", `{"model_type":"bert"}`)
	write("hf-bert/model.safetensors", "x")
	write("translator/model.bin", "x") // CTranslate2, but not Whisper
	write("translator/vocabulary.txt", "x")
	write("translator/config.json", `{}`)
	write("splitter/config.yaml", "pipeline:\n  name: pyannote.audio.pipelines.SpeakerDiarization\n")
	write("sepformer/hyperparams.yaml", "MaskNet: !new:speechbrain.lobes.models.dual_path.Dual_Path_Model\n")
	write("sepformer/encoder.ckpt", "x")
	write("sepformer/decoder.ckpt", "x")
	write("sepformer/masknet.ckpt", "x")
	write("ecapa/hyperparams.yaml", "embedding_model: !new:speechbrain.lobes.models.ECAPA_TDNN.ECAPA_TDNN\n")
	write("ecapa/embedding_model.ckpt", "x")
	write("wespeaker-onnx/wespeaker_resnet34.onnx", "x")
	write("vad-onnx/silero_vad.onnx", "x")
	write("broken/pytorch_model.bin", "not a zip")
	checkpoint := func(path, names string) {
		var data bytes.Buffer
		archive := zip.NewWriter(&data)
		file, _ := archive.Create("model/data.pkl")
		file.Write([]byte(names))
		archive.Close()
		write(path, data.String())
	}
	checkpoint("voices/last_best_checkpoint.pt", "enc.conv1d.weight mask_net.mdl.intra_mdl.mossformerM")
	checkpoint("denoiser/last_best_checkpoint.pt", "mossformer.conv1d.weight") // another network

	got := map[string]string{}
	for _, m := range folderModels(root) {
		got[m.Name] = m.Kind
	}
	want := map[string]string{
		"speech":         kindTranscribe,
		"hf-whisper":     kindTranscribe,
		"splitter":       kindPipeline,
		"voices":         kindSeparator,
		"sepformer":      kindSeparator,
		"ecapa":          kindVoiceprint,
		"wespeaker-onnx": kindVoiceprint,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDefaultThreshold(t *testing.T) {
	if got := defaultThreshold("pyannote/embedding"); got != 0.80 {
		t.Fatalf("pyannote/embedding: got %v, want 0.80", got)
	}
	for _, id := range []string{"pyannote/wespeaker-voxceleb-resnet34-LM", "speechbrain/spkrec-ecapa-voxceleb", "/models/eres2net.onnx"} {
		if got := defaultThreshold(id); got != 0.70 {
			t.Fatalf("%s: got %v, want 0.70", id, got)
		}
	}
}

// TestModelsOnThisMachine lists what is really on disk (skipped on CI).
func TestModelsOnThisMachine(t *testing.T) {
	if os.Getenv("VOICECAST_SAMPLE") == "" {
		t.Skip("local only")
	}
	for _, m := range localModels(findHome(), huggingFaceCache(), nil) {
		t.Logf("%-10s %-45s %5d MB", m.Kind, m.ID, m.Size>>20)
	}
}

func TestStillSpokenKeepsTheOtherVoices(t *testing.T) {
	dubbed := Line{ID: "l1", CharacterID: "c1", Start: 1, End: 3, TakeID: "t"}
	p := &Project{Lines: []Line{
		dubbed,
		{ID: "l2", CharacterID: "c2", Start: 2, End: 4},   // spoken at the same time
		{ID: "l3", CharacterID: "c1", Start: 2.5, End: 5}, // same voice as the dubbed line
		{ID: "l4", CharacterID: "c3", Start: 3.2, End: 4}, // the take runs into it
		{ID: "l5", CharacterID: "c2", Start: 9, End: 10},  // far away
	}}
	got := stillSpoken(p, []placedTake{{lineFrom: 1, lineTo: 3.8, line: dubbed}})
	want := map[string][]span{
		"c1": {{3, 3.8}}, // only outside the dubbed line itself
		"c2": {{2, 3.8}},
		"c3": {{3.2, 3.8}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestRecordingGain(t *testing.T) {
	if _, silent := recordingGain(false, -3, -10); !silent {
		t.Error("a recording without speech must count as silent")
	}
	if _, silent := recordingGain(true, -40, -62); !silent {
		t.Error("barely audible noise must count as silent")
	}
	if gain, silent := recordingGain(true, -36, -56); silent || gain != 30 {
		t.Errorf("quiet speech above -60 dB must be kept: gain %v silent %v, want 30 false", gain, silent)
	}
	if gain, silent := recordingGain(true, -21, -43); silent || gain != 18 {
		t.Errorf("quiet speech: gain %v silent %v, want 18 false", gain, silent)
	}
	if gain, _ := recordingGain(true, -3, -16); gain != 0 {
		t.Errorf("healthy level must be left alone, got %v", gain)
	}
}

func TestAddTakeFromFileReplacesOnlyTargetLine(t *testing.T) {
	if findTool("ffmpeg") == "" || findTool("ffprobe") == "" {
		t.Skip("ffmpeg required")
	}
	var s Service
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	id := "p1"
	dir := filepath.Join(s.store.root, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := &Project{
		ID: id, Name: "test", Duration: 5,
		Characters: []Character{{ID: "c1", Name: "Karakter 1"}},
		Lines: []Line{
			{ID: "l1", CharacterID: "c1", Start: 0.5, End: 2.0, Text: "Bir"},
			{ID: "l2", CharacterID: "c1", Start: 2.5, End: 4.0, Text: "İki"},
		},
		Takes: []Take{},
	}
	if err := s.store.save(p); err != nil {
		t.Fatal(err)
	}

	ext := filepath.Join(t.TempDir(), "clip.wav")
	if err := ffmpeg("-f", "lavfi", "-i", "sine=frequency=440:duration=1.0", "-ar", "44100", "-ac", "1", ext); err != nil {
		t.Fatal(err)
	}

	updated, err := s.AddTakeFromFile(id, "l1", "", ext, false, "knnvc")
	if err != nil {
		t.Fatalf("AddTakeFromFile failed: %v", err)
	}
	if len(updated.Takes) != 1 {
		t.Fatalf("takes: got %d, want 1", len(updated.Takes))
	}
	take := updated.Takes[0]
	if take.Converted != "" || take.Edits.TrimStart != 0 || take.Edits.TrimEnd != 0 {
		t.Fatalf("external file should be placed verbatim without conversion or auto-trim: %+v", take)
	}
	if updated.line("l1").TakeID != take.ID || updated.line("l2").TakeID != "" {
		t.Fatalf("only l1 must be replaced: l1=%q l2=%q", updated.line("l1").TakeID, updated.line("l2").TakeID)
	}

	// Verify mixDub (Preview with keepOriginal=true) builds a valid full-length mix
	// replacing only l1 while keeping l2's original voice intact.
	if err := ffmpeg("-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "5", filepath.Join(dir, "background.wav")); err != nil {
		t.Fatal(err)
	}
	if err := ffmpeg("-f", "lavfi", "-i", "sine=frequency=880:duration=5", "-ar", "44100", "-ac", "2", filepath.Join(dir, "vocals.wav")); err != nil {
		t.Fatal(err)
	}
	previewFile, err := s.Preview(id, true)
	if err != nil {
		t.Fatalf("Preview failed: %v", err)
	}
	previewInfo, err := probe(filepath.Join(dir, previewFile))
	if err != nil || previewInfo.Duration < 4.5 {
		t.Fatalf("preview duration invalid: %+v %v", previewInfo, err)
	}
}

func TestMediaHandlerStaysInsideRoot(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644)
	handler := mediaHandler(root, "tok")
	for path, want := range map[string]int{
		"/tok/ok.txt":           http.StatusOK,
		"/wrong/ok.txt":         http.StatusNotFound,
		"/tok/../../etc/passwd": http.StatusNotFound,
	} {
		w := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.URL.Path = path
		handler.ServeHTTP(w, request)
		if w.Code != want {
			t.Errorf("%s: got %d, want %d", path, w.Code, want)
		}
	}
}

// TestPipeline runs the whole flow with the real engine. It is slow and needs
// the Python environment, so it only runs when a sample file is given:
//
//	VOICECAST_SAMPLE=/path/video.mp4 VOICECAST_RECORDING=/path/me.wav go test ./internal/studio -run Pipeline -v
func TestPipeline(t *testing.T) {
	sample, recording := os.Getenv("VOICECAST_SAMPLE"), os.Getenv("VOICECAST_RECORDING")
	if sample == "" || recording == "" {
		t.Skip("set VOICECAST_SAMPLE and VOICECAST_RECORDING")
	}
	s := &Service{}
	if err := s.init(t.TempDir(), findHome()); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	p, err := s.ImportMedia(sample)
	if err != nil {
		t.Fatal(err)
	}
	if p, err = s.Analyze(p.ID, 0, "", "small", 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d characters, %d lines, video=%q", len(p.Characters), len(p.Lines), p.Video)

	data, err := os.ReadFile(recording)
	if err != nil {
		t.Fatal(err)
	}
	if p, err = s.SaveRecording(p.ID, p.Lines[0].ID, "", data, true, "knnvc"); err != nil {
		t.Fatal(err)
	}
	take := p.Takes[0]
	if take.Warning != "" || take.Converted == "" {
		t.Fatalf("conversion failed: %q", take.Warning)
	}
	t.Logf("matches %+v, duration %.2f, line %.2f", take.Matches, take.Duration, p.Lines[0].End-p.Lines[0].Start)

	edits := take.Edits
	edits.Pitch, edits.Echo, edits.Denoise, edits.Compress, edits.GainDB = 2, 0.4, true, true, 3
	if p, err = s.UpdateTake(p.ID, take.ID, edits); err != nil {
		t.Fatal(err)
	}
	if p, err = s.FindCharacters(p.ID, 0); err != nil {
		t.Fatal(err)
	}
	t.Logf("found again: %d characters by %s, takes kept %d", len(p.Characters), p.Method, len(p.Takes))
	if p, err = s.SetLineCharacter(p.ID, p.Lines[1].ID, ""); err != nil {
		t.Fatal(err)
	}
	added := p.Lines[1].CharacterID
	if p, err = s.MoveLines(p.ID, added, p.Lines[0].CharacterID); err != nil {
		t.Fatal(err)
	}

	// Lines entered by hand: add, move, delete.
	count, characters := len(p.Lines), len(p.Characters)
	if p, err = s.SaveLine(p.ID, Line{Start: 0.05, End: 0.6, Text: " elle "}); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(p.Lines, func(l Line) bool { return l.Text == "elle" })
	if i < 0 || len(p.Lines) != count+1 || len(p.Characters) != characters+1 {
		t.Fatalf("line not added: %d lines, %d characters", len(p.Lines), len(p.Characters))
	}
	if !slices.IsSortedFunc(p.Lines, func(a, b Line) int { return cmp.Compare(a.Start, b.Start) }) {
		t.Fatal("lines out of order")
	}
	manual := p.Lines[i]
	if c := p.character(manual.CharacterID); c == nil || c.Reference == "" {
		t.Fatalf("new character has no voice: %+v", c)
	}
	if _, err = s.SaveLine(p.ID, Line{ID: manual.ID, CharacterID: manual.CharacterID, Start: 2, End: 2.05}); err == nil {
		t.Fatal("too short a range must be refused")
	}
	dubbed := p.line(take.LineID)
	moved := *dubbed
	moved.End += 0.8
	before := p.take(take.ID).Revision
	if p, err = s.SaveLine(p.ID, moved); err != nil {
		t.Fatal(err)
	}
	if after := p.take(take.ID); after.Revision <= before || p.line(moved.ID).TakeID != take.ID {
		t.Fatalf("take not fitted to the new range: %+v", after)
	}
	if p, err = s.DeleteLine(p.ID, manual.ID); err != nil {
		t.Fatal(err)
	}
	if len(p.Lines) != count || len(p.Characters) != characters {
		t.Fatalf("delete left %d lines, %d characters", len(p.Lines), len(p.Characters))
	}
	if p, err = s.DeleteLine(p.ID, moved.ID); err != nil {
		t.Fatal(err)
	}
	if free := p.take(take.ID); free == nil || free.LineID != "" || free.Edits.FitLine {
		t.Fatalf("recording of a deleted line must stay as a free take: %+v", free)
	}

	// Two people at once: each gets a channel of their own.
	first := p.Lines[0]
	if p, err = s.SaveLine(p.ID, Line{Start: first.Start, End: first.End, Text: "aynı anda"}); err != nil {
		t.Fatal(err)
	}
	if p.Notice != "" || !p.Channels {
		t.Fatalf("overlap not separated: %q", p.Notice)
	}
	dir0, _ := s.store.dir(p.ID)
	for _, c := range p.Characters {
		if info, err := probe(filepath.Join(dir0, c.Track)); err != nil || !info.HasAudio {
			t.Fatalf("no channel for %s: %v", c.ID, err)
		}
	}
	if cached, _ := filepath.Glob(filepath.Join(dir0, "tracks", "cache", "*.npy")); len(cached) == 0 {
		t.Fatal("separation did not run")
	}
	channel := func() []byte {
		data, err := os.ReadFile(filepath.Join(dir0, p.character(p.line(first.ID).CharacterID).Track))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before2 := channel()
	if p, err = s.SwapVoices(p.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before2, channel()) {
		t.Fatal("swapping did not change the channel")
	}
	if p, err = s.SwapVoices(p.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before2, channel()) {
		t.Fatal("swapping twice must restore the channel")
	}
	if _, err := s.LineClip(p.ID, first.ID); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "dub.mp4")
	for _, keep := range []bool{true, false} {
		if err := s.exportDub(p.ID, keep, out); err != nil {
			t.Fatal(err)
		}
	}
	info, err := probe(out)
	if err != nil || !info.HasAudio {
		t.Fatalf("bad export: %+v %v", info, err)
	}
	clipOut := filepath.Join(t.TempDir(), "dub-range.wav")
	if err := s.exportDubRange(p.ID, true, 0.4, 1.4, clipOut); err != nil {
		t.Fatal(err)
	}
	clipInfo, err := probe(clipOut)
	if err != nil || !clipInfo.HasAudio || math.Abs(clipInfo.Duration-1.0) > 0.2 {
		t.Fatalf("bad range export: %+v %v", clipInfo, err)
	}
	if err := s.exportDubRange(p.ID, true, 1.5, 1.52, clipOut); err == nil {
		t.Fatal("expected error for too-short export range")
	}
	dir, _ := s.store.dir(p.ID)
	assets := t.TempDir()
	if err := exportAssets(dir, p, assets, nil, true); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(assets)
	for _, f := range files {
		t.Log("exported", f.Name())
	}
}

func TestTranscriptText(t *testing.T) {
	p := &Project{
		Name:       "sahne",
		Characters: []Character{{ID: "c1", Name: "Ali"}, {ID: "c2", Name: "Ayşe"}},
		Lines: []Line{
			{ID: "l2", CharacterID: "c2", Start: 3.5, End: 4.25, Text: "Evet.\n  Tamam."},
			{ID: "l1", CharacterID: "c1", Start: 0, End: 1.5, Text: "Merhaba"},
			{ID: "l3", CharacterID: "c1", Start: 3725.5, End: 3727, Text: ""},
		},
	}
	all := "sahne\n\n" +
		"[00:00.00 - 00:01.50] Ali: Merhaba\n" +
		"[00:03.50 - 00:04.25] Ayşe: Evet. Tamam.\n" +
		"[1:02:05.50 - 1:02:07.00] Ali: (no text)\n"
	if got := transcriptText(p, nil); got != all {
		t.Fatalf("all lines:\n%s\nwant:\n%s", got, all)
	}
	one := "sahne\nAyşe\n\n[00:03.50 - 00:04.25] Evet. Tamam.\n"
	if got := transcriptText(p, []string{"c2"}); got != one {
		t.Fatalf("one character:\n%s\nwant:\n%s", got, one)
	}
	if got := transcriptText(p, []string{"c1", "c2"}); got != all {
		t.Fatalf("every character picked by hand:\n%s\nwant:\n%s", got, all)
	}
	p.Characters = append(p.Characters, Character{ID: "c3", Name: "Can"})
	p.Lines = append(p.Lines, Line{ID: "l4", CharacterID: "c3", Start: 5, End: 6, Text: "Hey"})
	two := "sahne\nAli, Ayşe\n\n" +
		"[00:00.00 - 00:01.50] Ali: Merhaba\n" +
		"[00:03.50 - 00:04.25] Ayşe: Evet. Tamam.\n" +
		"[1:02:05.50 - 1:02:07.00] Ali: (no text)\n"
	if got := transcriptText(p, []string{"c1", "c2"}); got != two {
		t.Fatalf("two characters:\n%s\nwant:\n%s", got, two)
	}
	p.Characters = p.Characters[:2]
	p.Lines = p.Lines[:3]
	if p.Lines[0].ID != "l2" {
		t.Fatal("the project's own lines were reordered")
	}

	folder := filepath.Join(t.TempDir(), "metinler")
	if err := writeTranscripts(p, []string{"c1", "c2"}, folder); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"c1_Ali.txt", "c2_Ayşe.txt"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
}

func TestExportAssetsChosenCharacters(t *testing.T) {
	if findTool("ffmpeg") == "" {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"vocals.wav", "background.wav"} {
		if err := ffmpeg("-f", "lavfi", "-i", "anullsrc=r=16000:cl=mono", "-t", "2", filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	p := &Project{
		Name:       "sahne",
		Characters: []Character{{ID: "c1", Name: "Ali"}, {ID: "c2", Name: "Ayşe"}, {ID: "c3", Name: "Can"}},
		Lines: []Line{
			{ID: "l1", CharacterID: "c1", Start: 0, End: 1},
			{ID: "l2", CharacterID: "c2", Start: 1, End: 2},
			{ID: "l3", CharacterID: "c3", Start: 1, End: 2},
		},
	}
	list := func(folder string) []string {
		var names []string
		files, _ := os.ReadDir(folder)
		for _, f := range files {
			names = append(names, f.Name())
		}
		return names
	}

	picked := t.TempDir()
	if err := exportAssets(dir, p, picked, []string{"c1", "c3"}, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(list(picked), ","); got != "c1_Ali.wav,c3_Can.wav" {
		t.Fatalf("chosen characters only, got %s", got)
	}

	every := t.TempDir()
	if err := exportAssets(dir, p, every, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(list(every), ","); got != "background.wav,c1_Ali.wav,c2_Ayşe.wav,c3_Can.wav,vocals.wav" {
		t.Fatalf("everything, got %s", got)
	}
}

// ffmpegOrSkip skips a test when the tools it needs are missing.
func ffmpegOrSkip(t *testing.T) {
	t.Helper()
	if findTool("ffmpeg") == "" || findTool("ffprobe") == "" {
		t.Skip("ffmpeg not installed")
	}
}

func testAudio(t *testing.T, path string, seconds float64) {
	t.Helper()
	err := ffmpeg("-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:duration=%v", seconds),
		"-ac", "2", "-ar", "44100", path)
	if err != nil {
		t.Fatal(err)
	}
}

func testVideo(t *testing.T, path string, seconds float64) {
	t.Helper()
	err := ffmpeg(
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=320x240:rate=25:duration=%v", seconds),
		"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=660:duration=%v", seconds),
		"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", path)
	if err != nil {
		t.Fatal(err)
	}
}

func length(t *testing.T, path string) float64 {
	t.Helper()
	info, err := probe(path)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	return info.Duration
}

// TestCutRangeCutsTheChosenPart covers a project imported with the range
// picker: the whole file stays available and only the chosen part is used.
func TestCutRangeCutsTheChosenPart(t *testing.T) {
	ffmpegOrSkip(t)
	dir := t.TempDir()
	testAudio(t, filepath.Join(dir, fullAudio), 10)
	testVideo(t, filepath.Join(dir, "preview.mp4"), 10)
	p := &Project{ID: "p", Duration: 10, SourceDuration: 10, Preview: "preview.mp4", RangeEnd: 10}
	s := &Service{}

	part, err := s.cutRange(dir, p, 3, 6.5)
	if err != nil {
		t.Fatal(err)
	}
	if part.start != 3 || part.end != 6.5 || part.total != 10 {
		t.Fatalf("range %+v", part)
	}
	if part.video != "video.mp4" {
		t.Fatalf("video %q", part.video)
	}
	for name, want := range map[string]float64{"audio.wav": 3.5, "video.mp4": 3.5} {
		if got := length(t, filepath.Join(dir, name)); math.Abs(got-want) > 0.25 {
			t.Fatalf("%s is %.2f s, want %.2f", name, got, want)
		}
	}
	// The whole file is kept, so another part can be chosen later.
	if length(t, filepath.Join(dir, "preview.mp4")) < 9.9 {
		t.Fatal("the whole video was overwritten by the cut")
	}

	// No range at all means the whole file, without cutting anything.
	part, err = s.cutRange(dir, p, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if part.start != 0 || part.end != 10 || part.video == "" {
		t.Fatalf("whole file %+v", part)
	}
	for _, name := range []string{"audio.wav", "video.mp4"} {
		if got := length(t, filepath.Join(dir, name)); got < 9.9 {
			t.Fatalf("%s is %.2f s, want the whole file", name, got)
		}
	}
}

// TestCutRangeUpgradesPastProjects covers a project made before the picker: it
// holds the whole file under the names the engine and the window use.
func TestCutRangeUpgradesPastProjects(t *testing.T) {
	ffmpegOrSkip(t)
	dir := t.TempDir()
	testAudio(t, filepath.Join(dir, "audio.wav"), 8)
	testVideo(t, filepath.Join(dir, "video.mp4"), 8)
	p := &Project{ID: "p", Duration: 8, Video: "video.mp4"}
	s := &Service{}

	part, err := s.cutRange(dir, p, 2, 5)
	if err != nil {
		t.Fatal(err)
	}
	if part.total != 8 || part.preview != "preview.mp4" {
		t.Fatalf("cut %+v", part)
	}
	if _, err := os.Stat(filepath.Join(dir, fullAudio)); err != nil {
		t.Fatalf("the whole soundtrack was not kept: %v", err)
	}
	for name, want := range map[string]float64{"audio.wav": 3, "video.mp4": 3, "preview.mp4": 8} {
		if got := length(t, filepath.Join(dir, name)); math.Abs(got-want) > 0.25 {
			t.Fatalf("%s is %.2f s, want %.2f", name, got, want)
		}
	}

	// Choosing the whole file again must work as well.
	p = &Project{ID: "p", Duration: 3, SourceDuration: 8, Preview: "preview.mp4", Video: "video.mp4", RangeStart: 2, RangeEnd: 5}
	part, err = s.cutRange(dir, p, 0, 8)
	if err != nil {
		t.Fatal(err)
	}
	if got := length(t, filepath.Join(dir, "video.mp4")); got < 7.9 {
		t.Fatalf("video is %.2f s, want the whole file", got)
	}
	if part.length < 7.9 {
		t.Fatalf("length %.2f", part.length)
	}
}

// TestCutRangeWithoutVideo covers an audio file and the ranges that make no sense.
func TestCutRangeWithoutVideo(t *testing.T) {
	ffmpegOrSkip(t)
	dir := t.TempDir()
	testAudio(t, filepath.Join(dir, fullAudio), 6)
	p := &Project{ID: "p", Duration: 6, SourceDuration: 6, RangeEnd: 6}
	s := &Service{}

	part, err := s.cutRange(dir, p, 1, 4)
	if err != nil {
		t.Fatal(err)
	}
	if part.video != "" || part.length < 2.9 {
		t.Fatalf("audio only: %+v", part)
	}
	for _, bad := range [][2]float64{{1, 1.2}, {4, 1}, {99, 120}} {
		if _, err := s.cutRange(dir, p, bad[0], bad[1]); err == nil {
			t.Fatalf("range %v must be refused", bad)
		}
	}
}

func TestProjectWholeFile(t *testing.T) {
	// Projects saved before the picker existed only know their own length.
	if got := (&Project{Duration: 12}).wholeFile(); got != 12 {
		t.Fatalf("old project: %v", got)
	}
	if got := (&Project{Duration: 5, SourceDuration: 12, RangeStart: 3, RangeEnd: 8}).wholeFile(); got != 12 {
		t.Fatalf("part of a file: %v", got)
	}
}

func TestMoveLinesTakesRecordingsAlong(t *testing.T) {
	p := &Project{
		Characters: []Character{{ID: "c1"}, {ID: "c2"}, {ID: "c3"}},
		Lines: []Line{
			{ID: "l1", CharacterID: "c2", Swapped: true},
			{ID: "l2", CharacterID: "c1"},
			{ID: "l3", CharacterID: "c2", Swapped: true},
		},
		Takes: []Take{{ID: "t1", TargetID: "c2"}, {ID: "t2", TargetID: "c1"}},
	}
	if err := p.moveLines("c2", "c1"); err != nil {
		t.Fatal(err)
	}
	for _, l := range p.Lines {
		// The voices were separated for the old pairing, so the swap goes.
		if l.CharacterID != "c1" || l.Swapped {
			t.Fatalf("line %+v", l)
		}
	}
	if p.Takes[0].TargetID != "c1" || p.Takes[1].TargetID != "c1" {
		t.Fatalf("recordings must follow: %+v", p.Takes)
	}
	for _, bad := range [][2]string{{"c1", "c1"}, {"c1", "c9"}, {"c9", "c1"}} {
		if err := p.moveLines(bad[0], bad[1]); err == nil {
			t.Fatalf("%v must be refused", bad)
		}
	}
}

func TestAddedCharacterWaitsForLines(t *testing.T) {
	p := &Project{
		Characters: []Character{{ID: "c1", Name: "Karakter 1", Reference: "characters/c1.wav", Track: "tracks/c1.flac"}},
		Lines:      []Line{{ID: "l1", CharacterID: "c1"}},
	}
	if id := p.addedCharacter(); id != "c2" {
		t.Fatalf("added %q", id)
	}
	added := p.character("c2")
	if added == nil || !added.Added || added.Name != "Character 2" || added.Color == "" {
		t.Fatalf("added character: %+v", added)
	}

	// The engine only knows characters that speak, so the new one must survive
	// on its own; a character that lost its lines must not.
	p.Characters = append(p.Characters, Character{ID: "c3", Name: "Karakter 3"})
	p.applyReferences([]Character{{ID: "c1", Seconds: 4.2, Reference: "characters/c1.wav", Track: "tracks/c1.flac"}})
	if c := p.character("c1"); c == nil || c.Seconds != 4.2 || c.Track == "" {
		t.Fatalf("samples not written: %+v", c)
	}
	if c := p.character("c2"); c == nil || !c.Added || c.Reference != "" || c.Track != "" {
		t.Fatalf("the new character must wait with empty samples: %+v", c)
	}
	if p.character("c3") != nil {
		t.Fatal("a character left without lines must leave the list")
	}
}

func TestRemoveCharacter(t *testing.T) {
	p := &Project{
		Characters: []Character{{ID: "c1"}, {ID: "c2", Added: true}},
		Lines:      []Line{{ID: "l1", CharacterID: "c1"}},
		Takes:      []Take{{ID: "t1", TargetID: "c2"}},
	}
	if err := p.removeCharacter("c1"); err == nil {
		t.Fatal("a character with lines must not be removed")
	}
	if err := p.removeCharacter("c9"); err == nil {
		t.Fatal("an unknown character must be refused")
	}
	if err := p.removeCharacter("c2"); err != nil {
		t.Fatal(err)
	}
	if p.character("c2") != nil || len(p.Characters) != 1 {
		t.Fatalf("not removed: %+v", p.Characters)
	}
	if p.Takes[0].TargetID != "" {
		t.Fatalf("a recording still points at it: %+v", p.Takes[0])
	}
}

func TestRenameProject(t *testing.T) {
	var s Service
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	dir, _ := s.store.dir("p1")
	os.MkdirAll(dir, 0o755)
	if err := s.store.save(&Project{ID: "p1", Name: "orijinal-dosya"}); err != nil {
		t.Fatal(err)
	}

	got, err := s.RenameProject("p1", "  Yeni Dublaj Sahnesi  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Yeni Dublaj Sahnesi" {
		t.Fatalf("got %q, want %q", got.Name, "Yeni Dublaj Sahnesi")
	}
	// Blank rename keeps existing name.
	got, err = s.RenameProject("p1", "   ")
	if err != nil || got.Name != "Yeni Dublaj Sahnesi" {
		t.Fatalf("blank rename altered name: %+v %v", got, err)
	}
}

func TestMoveSelectedLines(t *testing.T) {
	p := &Project{
		Characters: []Character{{ID: "c1", Name: "Karakter 1"}, {ID: "c2", Name: "Karakter 2"}},
		Lines: []Line{
			{ID: "l1", CharacterID: "c1", Swapped: true},
			{ID: "l2", CharacterID: "c1"},
			{ID: "l3", CharacterID: "c1"},
			{ID: "l4", CharacterID: "c2"},
		},
		Takes: []Take{
			{ID: "t1", LineID: "l1", TargetID: "c1"},
			{ID: "t2", LineID: "l2", TargetID: "c2"},
		},
	}
	if err := p.moveSelectedLines([]string{"l1", "l2"}, "c2"); err != nil {
		t.Fatal(err)
	}
	if p.line("l1").CharacterID != "c2" || p.line("l2").CharacterID != "c2" || p.line("l3").CharacterID != "c1" {
		t.Fatalf("lines: %+v", p.Lines)
	}
	if p.line("l1").Swapped {
		t.Fatal("a moved line must lose the voice exchange of the old pairing")
	}
	// The recording of a moved line follows it, one that pointed elsewhere stays.
	if p.Takes[0].TargetID != "c2" || p.Takes[1].TargetID != "c2" {
		t.Fatalf("recordings: %+v", p.Takes)
	}
	if err := p.moveSelectedLines(nil, "c2"); err == nil {
		t.Fatal("an empty choice must be refused")
	}
	if err := p.moveSelectedLines([]string{"l3"}, "c9"); err == nil {
		t.Fatal("an unknown character must be refused")
	}
	if err := p.moveSelectedLines([]string{"l9"}, "c2"); err == nil {
		t.Fatal("an unknown line must be refused")
	}
}

func TestExportSourceRange(t *testing.T) {
	ffmpegOrSkip(t)

	var s Service
	if err := s.init(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	defer s.ServiceShutdown()

	dir, err := s.store.dir("p1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcWav := filepath.Join(dir, fullAudio)
	if err := ffmpeg("-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-ac", "2", "-ar", "44100", srcWav); err != nil {
		t.Fatal(err)
	}
	p := &Project{ID: "p1", Name: "clip", Duration: 4, SourceDuration: 4, RangeEnd: 4}
	if err := s.store.save(p); err != nil {
		t.Fatal(err)
	}

	// Trimmed range produces a file matching the requested span.
	trimmedOut := filepath.Join(t.TempDir(), "trimmed.wav")
	if err := s.exportSourceRange(context.Background(), "p1", 1, 2.5, trimmedOut); err != nil {
		t.Fatal(err)
	}
	info, err := probe(trimmedOut)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(info.Duration-1.5) > 0.15 {
		t.Fatalf("trimmed duration = %.2f, want ~1.5s", info.Duration)
	}

	// Whole range copies directly without losing duration.
	wholeOut := filepath.Join(t.TempDir(), "whole.wav")
	if err := s.exportSourceRange(context.Background(), "p1", 0, 4, wholeOut); err != nil {
		t.Fatal(err)
	}
	wholeInfo, err := probe(wholeOut)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(wholeInfo.Duration-4) > 0.15 {
		t.Fatalf("whole duration = %.2f, want ~4.0s", wholeInfo.Duration)
	}

	// Range shorter than 0.1s is rejected.
	if err := s.exportSourceRange(context.Background(), "p1", 1, 1.05, filepath.Join(t.TempDir(), "tiny.wav")); err == nil {
		t.Fatal("expected error for too-short range")
	}

	// Cancelled context stops cleanly and leaves no partial file.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledOut := filepath.Join(t.TempDir(), "cancelled.wav")
	if err := s.exportSourceRange(ctx, "p1", 0.5, 2, cancelledOut); err == nil {
		t.Fatal("expected error for cancelled export")
	}
	if _, err := os.Stat(cancelledOut); !os.IsNotExist(err) {
		t.Fatalf("cancelled export left partial file behind: %v", err)
	}
}
