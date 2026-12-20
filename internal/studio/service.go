package studio

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Progress is emitted while the engine works.
type Progress struct {
	Stage string  `json:"stage"`
	Pct   float64 `json:"pct"`
}

// Status tells the window whether the tools it depends on are installed.
type Status struct {
	MediaBase string      `json:"mediaBase"`
	Problems  []string    `json:"problems"`
	Setup     SetupStatus `json:"setup"`
}

// Service is bound to the frontend; each exported method can be called from it.
type Service struct {
	store           store
	engine          engine
	updater         *updater
	boot            *bootstrapper
	settings        string // path of settings.json
	home            string // folder that holds engine/, models/ and .venv/
	legacyHome      string // project folder with the engine, when working from a checkout
	dataDir         string // folder with settings.json, projects/ and the managed runtime
	managed         bool   // the runtime lives in dataDir instead of a project folder
	mediaBase       string
	closeHTTP       func()
	emit            func(Progress)
	emitUpdate      func(UpdateStatus)
	emitSetup       func(SetupStatus)
	httpClient      *http.Client
	translateMu     sync.Mutex
	cancelTranslate context.CancelFunc
	exportMu        sync.Mutex
	cancelExport    context.CancelFunc
}

// findHome locates the folder with the Python engine.
func findHome() string {
	var starts []string
	if env := os.Getenv("VOICECAST_HOME"); env != "" {
		starts = append(starts, env)
	}
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, dir := range starts {
		for {
			if _, err := os.Stat(filepath.Join(dir, "engine", "worker.py")); err == nil {
				return dir
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

// ServiceStartup runs when the application starts.
func (s *Service) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	s.emit = func(p Progress) { application.Get().Event.Emit("progress", p) }
	s.emitUpdate = func(u UpdateStatus) { application.Get().Event.Emit("update", u) }
	s.emitSetup = func(st SetupStatus) { application.Get().Event.Emit("setup", st) }
	return s.init(filepath.Join(config, "voicecast"), findHome())
}

func (s *Service) init(dataDir, home string) error {
	s.dataDir = dataDir
	s.legacyHome = home
	s.store.root = filepath.Join(dataDir, "projects")
	s.settings = filepath.Join(dataDir, "settings.json")
	if err := os.MkdirAll(s.store.root, 0o755); err != nil {
		return err
	}
	s.boot = newBootstrapper(filepath.Join(dataDir, "engine"), dataDir, nil)
	s.useRuntime()
	// The bootstrapper reports every change to the window, and the engine has
	// to pick up the new environment as soon as the installation finishes.
	s.boot.emit = func(st SetupStatus) {
		s.refreshRuntime(st)
		if s.emitSetup != nil {
			s.emitSetup(s.setupStatus())
		}
	}
	s.boot.refresh()
	s.updater = newUpdater(
		filepath.Join(dataDir, "updates"),
		func(st UpdateStatus) {
			if s.emitUpdate != nil {
				s.emitUpdate(st)
			}
		},
		func() {
			if app := application.Get(); app != nil {
				app.Quit()
			}
		},
	)
	var err error
	s.mediaBase, s.closeHTTP, err = startMediaServer(s.store.root)
	return err
}

// useRuntime points the engine at the folder that holds Python today: the
// checkout when the app runs next to one, else the managed runtime.
func (s *Service) useRuntime() {
	legacyPython := ""
	if s.legacyHome != "" {
		legacyPython = venvPythonPath(s.legacyHome)
	}
	if legacyPython != "" && pathExists(legacyPython) {
		s.home, s.managed = s.legacyHome, false
	} else {
		s.home, s.managed = s.boot.rootDir(), true
	}
	python := venvPythonPath(s.home)
	if s.managed {
		python = s.boot.venvPython()
	}
	s.engine = engine{
		python: python,
		script: filepath.Join(s.home, "engine", "worker.py"),
		logTo:  filepath.Join(s.dataDir, "engine.log"),
		env:    s.engineEnv(),
	}
	if s.managed {
		managedBin = s.boot.binDir()
	} else {
		managedBin = ""
	}
}

// venvPythonPath is the interpreter inside a folder's .venv, if it exists.
func venvPythonPath(home string) string {
	python := filepath.Join(home, ".venv", "bin", "python")
	if !pathExists(python) {
		python = filepath.Join(home, ".venv", "Scripts", "python.exe")
	}
	return python
}

// refreshRuntime restarts the engine with the settings a finished install
// brought (ffmpeg path, Hugging Face token).
func (s *Service) refreshRuntime(st SetupStatus) {
	if s.managed && st.State != setupReady {
		return
	}
	env := s.engineEnv()
	if slices.Equal(env, s.engine.env) {
		return
	}
	s.engine.stop()
	s.engine.env = env
}

// engineEnv is what the audio engine process sees.
func (s *Service) engineEnv() []string {
	var env []string
	if s.managed {
		env = append(env, "PATH="+s.boot.binDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if token := s.hfToken(); token != "" {
		env = append(env, "HF_TOKEN="+token)
	}
	return env
}

// ServiceShutdown stops the engine and the media server, and applies any
// staged update so the next launch opens the new version.
func (s *Service) ServiceShutdown() error {
	if s.boot != nil {
		s.boot.Cancel()
	}
	s.engine.stop()
	if s.closeHTTP != nil {
		s.closeHTTP()
	}
	if s.updater != nil {
		s.updater.applyOnShutdown()
	}
	return nil
}

func (s *Service) report(stage string, pct float64) {
	if s.emit != nil {
		s.emit(Progress{Stage: stage, Pct: pct})
	}
}

// Status reports missing dependencies.
func (s *Service) Status() Status {
	status := Status{MediaBase: s.mediaBase, Problems: []string{}, Setup: s.setupStatus()}
	if status.Setup.State != setupReady && s.managed {
		// The start screen installs everything; a list of missing pieces here
		// would only repeat the same thing.
		return status
	}
	if findTool("ffmpeg") == "" || findTool("ffprobe") == "" {
		status.Problems = append(status.Problems, msg("ffmpeg not found. Run the installation again from Settings.", "ffmpeg bulunamadı. Ayarlar'dan kurulumu yeniden çalıştırın."))
	}
	if s.home == "" {
		status.Problems = append(status.Problems, msg("Audio engine folder not found. Set the VOICECAST_HOME variable to the project folder.", "Ses motoru klasörü bulunamadı. VOICECAST_HOME değişkenini proje klasörüne ayarlayın."))
	} else if _, err := os.Stat(s.engine.python); err != nil {
		status.Problems = append(status.Problems, msg("Python environment missing. Run the installation again from Settings.", "Python ortamı yok. Ayarlar'dan kurulumu yeniden çalıştırın."))
	}
	return status
}

// setupStatus is the installation state shown on the start screen.
func (s *Service) setupStatus() SetupStatus {
	if s.boot == nil {
		return SetupStatus{State: setupReady, Managed: false, Home: s.home, Pct: 1}
	}
	st := s.boot.snapshot()
	st.LogPath = s.boot.logPath()
	st.Home = s.home
	st.Managed = s.managed
	st.OverlapAsked = pathExists(filepath.Join(s.dataDir, "overlap-asked"))
	st.LoginCommand, st.DownloadCommand = s.overlapCommands()
	if s.legacyHome != "" && !s.managed {
		// Working from a checkout: the README steps already installed it.
		st.Managed = false
		st.Home = s.legacyHome
		if pathExists(s.engine.python) {
			st.State, st.Step, st.Label, st.Pct, st.Error = setupReady, "", "", 1, ""
		}
	}
	return st
}

// overlapCommands are the two terminal steps that do what the in-app download
// does: sign in to Hugging Face, then fetch the gated model. They are shown
// only when the in-app download fails, so a user who cannot use the app's
// token box still has a way through.
func (s *Service) overlapCommands() (login, download string) {
	if s.engine.python == "" || s.home == "" {
		return "", ""
	}
	hf := filepath.Join(filepath.Dir(s.engine.python), "hf")
	if runtime.GOOS == "windows" {
		hf = filepath.Join(filepath.Dir(s.engine.python), "hf.exe")
	}
	login = fmt.Sprintf(`"%s" auth login`, hf)
	download = fmt.Sprintf(`"%s" "%s" overlap`,
		s.engine.python, filepath.Join(s.home, "engine", "prefetch.py"))
	return login, download
}

// SetupStatus reports the state of the first-run installation.
func (s *Service) SetupStatus() SetupStatus { return s.setupStatus() }

// RunSetup installs or repairs the audio engine in the background. When
// withModels is true the models are downloaded right away instead of during
// the first analysis.
func (s *Service) RunSetup(withModels bool) error {
	if s.boot == nil {
		return errors.New(msg("the installer is not ready", "kurulum hazır değil"))
	}
	if !s.managed {
		return nil
	}
	return s.boot.Run(withModels)
}

// CancelSetup stops a running installation. Finished steps are kept.
func (s *Service) CancelSetup() {
	if s.boot != nil {
		s.boot.Cancel()
	}
}

// SetupLog returns the end of the installation log, for the error screen.
func (s *Service) SetupLog() string {
	if s.boot == nil {
		return ""
	}
	data, err := os.ReadFile(s.boot.logPath())
	if err != nil {
		return ""
	}
	const tail = 8000
	if len(data) > tail {
		data = data[len(data)-tail:]
	}
	return strings.TrimSpace(string(data))
}

// hfToken is the Hugging Face token used for gated models: one the user saved
// in the app, the environment, or a login from the terminal.
func (s *Service) hfToken() string {
	if data, err := os.ReadFile(filepath.Join(s.dataDir, "hf-token")); err == nil {
		if value := strings.TrimSpace(string(data)); value != "" {
			return value
		}
	}
	if value := strings.TrimSpace(os.Getenv("HF_TOKEN")); value != "" {
		return value
	}
	var dirs []string
	if home := os.Getenv("HF_HOME"); home != "" {
		dirs = append(dirs, home)
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".cache", "huggingface"))
	}
	for _, dir := range dirs {
		if data, err := os.ReadFile(filepath.Join(dir, "token")); err == nil {
			if value := strings.TrimSpace(string(data)); value != "" {
				return value
			}
		}
	}
	return ""
}

// InstallOverlapModel downloads the gated pyannote model. The user has to
// accept its terms on the model page first; their token makes it possible.
// The download runs in the background and reports through SetupStatus.
func (s *Service) InstallOverlapModel(token string) error {
	if s.boot == nil {
		return errors.New(msg("the installer is not ready", "kurulum hazır değil"))
	}
	token = strings.TrimSpace(token)
	if token != "" {
		if err := os.WriteFile(filepath.Join(s.dataDir, "hf-token"), []byte(token), 0o600); err != nil {
			return err
		}
	}
	use := token
	if use == "" {
		use = s.hfToken()
	}
	var python, script string
	if !s.managed {
		python = s.engine.python
		script = filepath.Join(s.home, "engine", "prefetch.py")
	}
	return s.boot.InstallOverlap(use, python, script)
}

// DismissOverlapPrompt remembers that the user chose not to set up the
// optional overlap detector now.
func (s *Service) DismissOverlapPrompt() {
	if err := os.MkdirAll(s.dataDir, 0o755); err == nil {
		os.WriteFile(filepath.Join(s.dataDir, "overlap-asked"), []byte("1"), 0o644)
	}
}

// Settings returns the chosen models and their parameters.
func (s *Service) Settings() Settings { return loadSettings(s.settings) }

// SaveSettings stores them and returns the values actually kept.
func (s *Service) SaveSettings(settings Settings) (Settings, error) {
	return saveSettings(s.settings, settings)
}

// DefaultSettings returns the recommended values.
func (s *Service) DefaultSettings() Settings { return defaultSettings() }

// SetAutoUpdate records the user's automatic update choice ("auto", "notify", "off").
func (s *Service) SetAutoUpdate(mode string) (Settings, error) {
	cur := s.Settings()
	cur.AutoUpdate = mode
	return s.SaveSettings(cur)
}

// UpdateStatus returns the current state of the GitHub Releases updater.
func (s *Service) UpdateStatus() UpdateStatus {
	if s.updater == nil {
		return UpdateStatus{State: "idle", Current: Version}
	}
	return s.updater.snapshot()
}

// CheckForUpdate queries GitHub Releases for a newer version. When autoDownload
// is true and a newer release exists, downloading and installation start in the
// background immediately.
func (s *Service) CheckForUpdate(autoDownload bool) (UpdateStatus, error) {
	if s.updater == nil {
		return UpdateStatus{State: "idle", Current: Version}, nil
	}
	return s.updater.check(autoDownload)
}

// InstallUpdate downloads and stages the release previously found by
// CheckForUpdate in the background (without interrupting work or opening a DMG).
func (s *Service) InstallUpdate() error {
	if s.updater == nil {
		return errors.New(msg("updater is not initialized", "güncelleyici hazır değil"))
	}
	return s.updater.startDownload()
}

// RestartToUpdate closes VoiceCast, swaps in the already-staged update in place,
// and immediately relaunches the updated application.
func (s *Service) RestartToUpdate() error {
	if s.updater == nil {
		return errors.New(msg("updater is not initialized", "güncelleyici hazır değil"))
	}
	return s.updater.restartAndApply()
}

// SetUILanguage chooses the language the backend writes its messages in.
func (s *Service) SetUILanguage(language string) { setUILanguage(language) }

// LocalModels lists the models found on this computer.
func (s *Service) LocalModels() []LocalModel {
	return localModels(s.home, s.modelCache(), s.Settings().ModelFolders)
}

// modelCache is the folder the libraries download models into.
func (s *Service) modelCache() string {
	if s.managed && s.boot != nil {
		return s.boot.hfHub()
	}
	return huggingFaceCache()
}

// AddModelFolder asks for a folder with a downloaded model and remembers it. It
// returns the folder, or an empty string when the dialog is cancelled.
func (s *Service) AddModelFolder() (string, error) {
	folder, err := application.Get().Dialog.OpenFile().
		SetTitle(msg("Choose a model folder", "Model klasörünü seçin")).
		CanChooseDirectories(true).CanChooseFiles(false).ShowHiddenFiles(true).
		PromptForSingleSelection()
	if err != nil || folder == "" {
		return "", err
	}
	if len(folderModels(folder)) == 0 {
		return "", errors.New(msg("no usable model in this folder (a faster-whisper, Transformers Whisper, pyannote, SpeechBrain, ONNX voice print or MossFormer2 format is required)", "bu klasörde kullanılabilir bir model yok (faster-whisper, Transformers Whisper, pyannote, SpeechBrain, ONNX ses izi veya MossFormer2 biçimi gerekir)"))
	}
	settings := s.Settings()
	if !slices.Contains(settings.ModelFolders, folder) {
		settings.ModelFolders = append(settings.ModelFolders, folder)
		if _, err := s.SaveSettings(settings); err != nil {
			return "", err
		}
	}
	return folder, nil
}

// Cancel stops the running engine, translation, or range export job.
func (s *Service) Cancel() {
	s.engine.stop()
	s.cancelTranslation()
	s.cancelExportRange()
}

// ListProjects returns saved projects, newest first.
func (s *Service) ListProjects() ([]Summary, error) { return s.store.list() }

// OpenProject loads one project, checks whether the models it used are
// installed on this computer, switches voiceprints to an installed model when
// the original embedding model is missing, and builds missing character channels.
func (s *Service) OpenProject(id string) (*Project, error) {
	return s.prepareOpenedProject(id)
}

// DeleteProject removes a project and all of its recordings.
func (s *Service) DeleteProject(id string) error {
	dir, err := s.store.dir(id)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// PickMedia shows the file dialog. It returns an empty string when cancelled.
func (s *Service) PickMedia() (string, error) {
	return application.Get().Dialog.OpenFile().
		SetTitle(msg("Choose a video or audio file", "Video veya ses dosyası seçin")).
		AddFilter(msg("Video, audio and project package", "Video, ses ve proje paketi"), "*.mp4;*.mov;*.m4v;*.mkv;*.avi;*.webm;*.wav;*.mp3;*.m4a;*.aac;*.flac;*.ogg;*.zip").
		PromptForSingleSelection()
}

// ImportProject opens a project zip made by ExportProject as a new project.
// The whole archive is checked first; a damaged or foreign zip is refused with
// the reason and leaves nothing behind.
func (s *Service) ImportProject(path string) (*Project, error) {
	s.report(msg("Opening project package", "Proje paketi açılıyor"), 0.1)
	s.store.mu.Lock()
	p, err := s.store.importArchive(path)
	s.store.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.prepareOpenedProject(p.ID)
}

func isModelInstalled(id, kind string, installed []LocalModel) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return true
	}
	if full, ok := whisperNames[id]; ok {
		id = full
	}
	if slices.ContainsFunc(installed, func(m LocalModel) bool {
		return (kind == "" || m.Kind == kind) && (m.ID == id || m.Path == id)
	}) {
		return true
	}
	if info, err := os.Stat(id); err == nil && info.IsDir() {
		if k := modelKind(id); k != "" && (kind == "" || k == kind) {
			return true
		}
	}
	return false
}

func fallbackModel(preferred, kind string, installed []LocalModel) string {
	if preferred != "" && isModelInstalled(preferred, kind, installed) {
		if full, ok := whisperNames[preferred]; ok {
			return full
		}
		return preferred
	}
	for _, m := range installed {
		if m.Kind == kind {
			return m.ID
		}
	}
	return ""
}

func formatModelName(id string) string {
	if full, ok := whisperNames[id]; ok {
		id = full
	}
	if strings.HasPrefix(id, "/") || strings.Contains(id, "\\") || (len(id) > 2 && id[1] == ':') {
		clean := strings.TrimRight(strings.ReplaceAll(id, "\\", "/"), "/")
		base := clean
		if idx := strings.LastIndex(clean, "/"); idx >= 0 && idx+1 < len(clean) {
			base = clean[idx+1:]
		}
		return fmt.Sprintf(msg("%s [local folder: %s]", "%s [yerel klasör: %s]"), base, id)
	}
	return id
}

func (s *Service) prepareOpenedProject(id string) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil || !p.Analyzed {
		return p, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}

	models := backfillModels(dir, p)
	settings := s.Settings()
	installed := localModels(s.home, s.modelCache(), settings.ModelFolders)

	checks := []struct {
		label string
		id    string
		kind  string
	}{
		{msg("transcript", "transkript"), models.Transcribe, kindTranscribe},
		{msg("voice print", "ses izi"), models.Embedding, kindVoiceprint},
		{msg("overlap separation", "çakışma ayırma"), models.Separator, kindSeparator},
		{msg("diarization pipeline", "ayırma hattı"), models.Pipeline, kindPipeline},
	}
	var missing []string
	for _, c := range checks {
		if c.id != "" && !isModelInstalled(c.id, c.kind, installed) {
			missing = append(missing, fmt.Sprintf("%s: %s", c.label, formatModelName(c.id)))
		}
	}

	var notices []string
	if len(missing) > 0 {
		notices = append(notices, fmt.Sprintf(msg("A model this project uses is not installed on your computer (%s).", "Bu projede kullanılan model bilgisayarınızda yüklü değil (%s)."), strings.Join(missing, "; ")))
	}

	if models.Embedding != "" && !isModelInstalled(models.Embedding, kindVoiceprint, installed) {
		fallback := fallbackModel(settings.EmbeddingModel, kindVoiceprint, installed)
		hasRefs := slices.ContainsFunc(p.Characters, func(c Character) bool {
			if c.Reference == "" {
				return false
			}
			_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(c.Reference)))
			return err == nil
		})
		switch {
		case fallback == "":
			notices = append(notices, msg("No voice print model is installed on your computer; add a model in Settings for voice similarity.", "Bilgisayarınızda yüklü ses izi modeli bulunamadı; ses benzerliği için Ayarlar'dan model ekleyin."))
		case hasRefs && s.home != "":
			s.report(msg("Adapting voice prints to the installed model", "Ses izleri yüklü modele uyarlanıyor"), 0.6)
			if err := s.engine.request("reprint", map[string]any{"projectDir": dir, "model": fallback}, nil, nil); err != nil {
				notices = append(notices, msg("Voice similarity could not be switched to the installed model: ", "Ses benzerliği yüklü modele geçirilemedi: ")+err.Error())
			} else {
				models.Embedding = fallback
				notices = append(notices, fmt.Sprintf(msg("Switched automatically to the installed %s model for voice similarity.", "Ses benzerliği için yüklü %s modeline otomatik geçildi."), formatModelName(fallback)))
			}
		case !hasRefs:
			models.Embedding = fallback
			notices = append(notices, fmt.Sprintf(msg("Using the installed %s as the voice print model.", "Ses izi modeli olarak yüklü %s seçildi."), formatModelName(fallback)))
		}
	}

	if models != p.Models {
		if updated, err := s.store.update(id, func(proj *Project) error {
			proj.Models = models
			return nil
		}); err == nil {
			p = updated
		}
	}

	if !p.Channels {
		rebuilt, err := s.rebuildCharacters(id)
		if err != nil {
			notices = append(notices, msg("Character voice channels could not be prepared: ", "Karakter ses kanalları hazırlanamadı: ")+err.Error())
		} else {
			if rebuilt.Notice != "" {
				notices = append(notices, rebuilt.Notice)
			}
			p = rebuilt
		}
	}

	p.Notice = strings.Join(notices, " ")
	return p, nil
}

// ExportProject asks where to save and packs the project, with its video,
// sound, recordings and script, into one zip. It returns an empty string when
// the dialog is cancelled.
func (s *Service) ExportProject(id string) (string, error) {
	s.store.mu.Lock()
	p, err := s.store.load(id)
	s.store.mu.Unlock()
	if err != nil {
		return "", err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return "", err
	}
	out, err := application.Get().Dialog.SaveFile().
		SetFilename(unsafeName.Replace(p.Name + ".zip")).PromptForSingleSelection()
	if err != nil || out == "" {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(out), ".zip") {
		out += ".zip"
	}
	s.report(msg("Packing project", "Proje paketleniyor"), 0.1)
	// Held so a recording cannot land halfway through the copy.
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if p, err = s.store.load(id); err != nil {
		return "", err
	}
	return out, writeArchive(dir, p, out)
}

// The whole soundtrack is kept under its own name, so any part of the file can
// be analyzed later without going back to the original file.
const fullAudio = "source.wav"

// shortestRange is the least the engine can work with.
const shortestRange = 0.5

// ImportMedia copies a video or audio file into a new project.
func (s *Service) ImportMedia(path string) (*Project, error) {
	info, err := probe(path)
	if err != nil {
		return nil, err
	}
	if !info.HasAudio {
		return nil, errors.New(msg("this file has no audio channel", "bu dosyada ses kanalı yok"))
	}
	p := &Project{
		ID:             newID(),
		Name:           strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
		CreatedAt:      time.Now().Format(time.RFC3339),
		Duration:       info.Duration,
		Source:         path,
		SourceDuration: info.Duration,
		RangeEnd:       info.Duration,
	}
	dir, err := s.store.dir(p.ID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "takes"), 0o755); err != nil {
		return nil, err
	}
	fail := func(err error) (*Project, error) {
		os.RemoveAll(dir)
		return nil, err
	}

	s.report(msg("Preparing file", "Dosya hazırlanıyor"), 0.1)
	if err := ffmpeg("-i", path, "-vn", "-map", "0:a:0", "-ac", "2", "-ar", "44100", filepath.Join(dir, fullAudio)); err != nil {
		return fail(err)
	}
	if info.VideoCodec != "" {
		// The window plays the whole file to choose the part from; the engine
		// later reads only the chosen part.
		s.report(msg("Preparing video", "Video hazırlanıyor"), 0.4)
		if p.Preview, err = prepareVideo(path, dir, info.VideoCodec, "preview"); err != nil {
			return fail(err)
		}
	}
	if err := s.store.save(p); err != nil {
		return fail(err)
	}
	return p, nil
}

// cut is the part of a file the project works on: the engine reads audio.wav
// and the window plays video, both starting at zero.
type cut struct {
	audio   string // inside the project
	video   string // empty when the file has no picture
	preview string // whole file video, kept for choosing another part later
	start   float64
	end     float64
	total   float64 // length of the whole file
	length  float64 // length of the chosen part
}

// sourceAudio returns the whole soundtrack of the project. Projects from an
// earlier version kept it under the name the engine uses, so it is renamed once;
// when it is gone, the imported file is read again.
func sourceAudio(dir string, p *Project) (string, error) {
	whole := filepath.Join(dir, fullAudio)
	if _, err := os.Stat(whole); err == nil {
		return whole, nil
	}
	old := filepath.Join(dir, "audio.wav")
	if _, err := os.Stat(old); err == nil {
		return whole, os.Rename(old, whole)
	}
	if p.Source != "" {
		if _, err := os.Stat(p.Source); err == nil {
			return whole, ffmpeg("-i", p.Source, "-vn", "-map", "0:a:0", "-ac", "2", "-ar", "44100", whole)
		}
	}
	return "", errors.New(msg("the project's audio file was not found. Import the file again", "projenin ses dosyası bulunamadı. Dosyayı yeniden içe aktarın"))
}

// wholeVideo returns the name of a copy of the entire video, so a new part can
// be cut from it. Empty means the project has no video at all.
func wholeVideo(dir string, p *Project) (string, error) {
	if p.Preview != "" {
		if _, err := os.Stat(filepath.Join(dir, p.Preview)); err == nil {
			return p.Preview, nil
		}
	}
	if p.Source != "" {
		// The copy is gone; it can be made again from the file it came from.
		if info, err := probe(p.Source); err == nil && info.VideoCodec != "" {
			if name, err := prepareVideo(p.Source, dir, info.VideoCodec, "preview"); err == nil {
				return name, nil
			}
		}
	}
	if p.Video == "" {
		if p.Preview != "" {
			return "", errors.New(msg("the whole video was not found. Import the file again", "videonun tamamı bulunamadı. Dosyayı yeniden içe aktarın"))
		}
		return "", nil
	}
	if _, err := os.Stat(filepath.Join(dir, p.Video)); err != nil {
		return "", errors.New(msg("the whole video was not found. Import the file again", "videonun tamamı bulunamadı. Dosyayı yeniden içe aktarın"))
	}
	// Projects from an earlier version kept the whole file as the video.
	name := "preview" + strings.ToLower(filepath.Ext(p.Video))
	if err := os.Rename(filepath.Join(dir, p.Video), filepath.Join(dir, name)); err != nil {
		return "", err
	}
	return name, nil
}

// cutRange cuts the chosen part of the file out, so the engine and the window
// work on that part alone.
func (s *Service) cutRange(dir string, p *Project, start, end float64) (cut, error) {
	out := cut{audio: "audio.wav", total: p.wholeFile()}
	if out.total <= 0 {
		return out, errors.New(msg("the file's length is unknown. Import the file again", "dosyanın uzunluğu bilinmiyor. Dosyayı yeniden içe aktarın"))
	}
	if end <= 0 { // no range given: the whole file
		start, end = 0, out.total
	}
	out.start, out.end = clamp(start, 0, out.total), clamp(end, 0, out.total)
	// Handles dragged to both edges mean the whole file, without a cut.
	whole := out.start < 0.05 && out.end > out.total-0.05
	if whole {
		out.start, out.end = 0, out.total
	}
	if out.end-out.start < shortestRange {
		return out, fmt.Errorf(msg("range too short; the end must be at least %.1f seconds after the start", "aralık çok kısa; bitiş, başlangıçtan en az %.1f saniye sonra olmalı"), shortestRange)
	}

	source, err := sourceAudio(dir, p)
	if err != nil {
		return out, err
	}
	audio := filepath.Join(dir, out.audio)
	if whole {
		err = shareFile(source, audio)
	} else {
		s.report(msg("Preparing the chosen range", "Seçilen aralık hazırlanıyor"), 0.05)
		err = trimAudio(source, audio, out.start, out.end)
	}
	if err != nil {
		return out, err
	}
	out.length = out.end - out.start
	if info, err := probe(audio); err == nil && info.Duration > 0 {
		out.length = info.Duration
	}

	out.preview, err = wholeVideo(dir, p)
	if err != nil {
		return out, err
	}
	switch {
	case out.preview == "" && p.Video == "":
		return out, nil // the file has no picture
	case out.preview == "":
		// Only the video is left, and it is still the whole file.
		out.video = p.Video
		return out, nil
	case whole:
		out.video = "video" + strings.ToLower(filepath.Ext(out.preview))
		return out, shareFile(filepath.Join(dir, out.preview), filepath.Join(dir, out.video))
	}
	s.report(msg("Trimming video", "Video kesiliyor"), 0.15)
	trimmed := filepath.Join(dir, "video.trim.mp4")
	if err := trimVideo(filepath.Join(dir, out.preview), trimmed, out.start, out.end); err != nil {
		return out, err
	}
	if err := os.Remove(filepath.Join(dir, "video.mp4")); err != nil && !os.IsNotExist(err) {
		return out, err
	}
	out.video = "video.mp4"
	return out, os.Rename(trimmed, filepath.Join(dir, out.video))
}

type analysis struct {
	Language   string      `json:"language"`
	Method     string      `json:"method"`
	Lines      []Line      `json:"lines"`
	Characters []Character `json:"characters"`
	Warning    string      `json:"warning"`
}

// Analyze separates the background, transcribes and finds the characters in the
// part of the file between start and end. numSpeakers 0 means detect
// automatically, and a range of the whole file means all of it. Existing takes
// are discarded.
func (s *Service) Analyze(id string, numSpeakers int, language, model string, start, end float64) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	settings := s.Settings()
	if model == "" {
		model = settings.TranscribeModel
	}
	if err := os.RemoveAll(filepath.Join(dir, "tracks")); err != nil {
		return nil, err
	}
	part, err := s.cutRange(dir, p, start, end)
	if err != nil {
		return nil, err
	}
	var result analysis
	err = s.engine.request("analyze", map[string]any{
		"projectDir": dir, "numSpeakers": numSpeakers, "language": language, "model": model,
		"beamSize": settings.BeamSize, "vad": settings.VAD,
		"device": settings.Device, "diarize": settings.diarize(),
	}, &result, s.report)
	if err != nil {
		return nil, err
	}
	return withNotice(result.Warning)(s.store.update(id, func(p *Project) error {
		p.Channels = result.Warning == ""
		nameCharacters(result.Characters)
		p.Language, p.Method = result.Language, result.Method
		p.Models = ProjectModels{
			Transcribe: model,
			Embedding:  settings.EmbeddingModel,
			Separator:  settings.SeparatorModel,
			Pipeline:   settings.Pipeline,
		}
		p.Characters, p.Lines, p.Takes = result.Characters, result.Lines, nil
		p.Duration, p.Video = part.length, part.video
		p.Preview, p.SourceDuration = part.preview, part.total
		p.RangeStart, p.RangeEnd = part.start, part.end
		p.Analyzed = true
		os.RemoveAll(filepath.Join(dir, "takes"))
		return os.MkdirAll(filepath.Join(dir, "takes"), 0o755)
	}))
}

// withNotice attaches a message for the user to a saved project.
func withNotice(notice string) func(*Project, error) (*Project, error) {
	return func(p *Project, err error) (*Project, error) {
		if p != nil {
			p.Notice = notice
		}
		return p, err
	}
}

func nameCharacters(characters []Character) {
	for i := range characters {
		characters[i].Name = fmt.Sprintf(msg("Character %d", "Karakter %d"), i+1)
		characters[i].Color = characterColors[i%len(characterColors)]
	}
}

// FindCharacters assigns the lines to characters again with the current
// settings. The transcript and the takes stay; character names are reset.
func (s *Service) FindCharacters(id string, numSpeakers int) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	settings := s.Settings()
	var result analysis
	err = s.engine.request("recluster", map[string]any{
		"projectDir": dir, "lines": p.Lines, "numSpeakers": numSpeakers, "diarize": settings.diarize(),
	}, &result, s.report)
	if err != nil {
		return nil, err
	}
	return withNotice(result.Warning)(s.store.update(id, func(p *Project) error {
		p.Channels = result.Warning == ""
		nameCharacters(result.Characters)
		p.Method, p.Characters = result.Method, result.Characters
		p.Models.Embedding = settings.EmbeddingModel
		p.Models.Separator = settings.SeparatorModel
		p.Models.Pipeline = settings.Pipeline
		for _, found := range result.Lines {
			if l := p.line(found.ID); l != nil {
				l.CharacterID, l.Swapped = found.CharacterID, false
			}
		}
		// Old character ids and scores no longer mean the same voices.
		for i := range p.Takes {
			t := &p.Takes[i]
			t.Matches = []Match{}
			t.TargetID = ""
			if l := p.line(t.LineID); l != nil {
				t.TargetID = l.CharacterID
			} else if len(p.Characters) > 0 {
				t.TargetID = p.Characters[0].ID
			}
		}
		return nil
	}))
}

// RenameProject changes the display name of a project.
func (s *Service) RenameProject(id, name string) (*Project, error) {
	return s.store.update(id, func(p *Project) error {
		if name = strings.TrimSpace(name); name != "" {
			p.Name = name
		}
		return nil
	})
}

// RenameCharacter changes the display name of a character.
func (s *Service) RenameCharacter(id, characterID, name string) (*Project, error) {
	return s.store.update(id, func(p *Project) error {
		c := p.character(characterID)
		if c == nil {
			return errors.New(msg("character not found", "karakter bulunamadı"))
		}
		if name = strings.TrimSpace(name); name != "" {
			c.Name = name
		}
		return nil
	})
}

// SetLineCharacter moves a line to another character. An empty characterID
// creates a new character for it.
func (s *Service) SetLineCharacter(id, lineID, characterID string) (*Project, error) {
	_, err := s.store.update(id, func(p *Project) error {
		l := p.line(lineID)
		if l == nil {
			return errors.New(msg("line not found", "satır bulunamadı"))
		}
		if characterID == "" {
			characterID = p.addCharacter()
		} else if p.character(characterID) == nil {
			return errors.New(msg("character not found", "karakter bulunamadı"))
		}
		l.CharacterID = characterID
		// A voice exchange made for the old pairing no longer applies.
		l.Swapped = false
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.rebuildCharacters(id)
}

// AddCharacter adds an empty character for a voice the analysis missed or put
// together with another one. Lines are given to it by hand.
func (s *Service) AddCharacter(id string) (*Project, error) {
	return s.store.update(id, func(p *Project) error {
		if !p.Analyzed {
			return errors.New(msg("analyze the file first", "önce dosyayı analiz edin"))
		}
		p.addedCharacter()
		return nil
	})
}

// DeleteCharacter removes a character that has no line left, for one added by
// hand that turned out to be unnecessary.
func (s *Service) DeleteCharacter(id, characterID string) (*Project, error) {
	return s.store.update(id, func(p *Project) error {
		return p.removeCharacter(characterID)
	})
}

// MoveLines gives every line of one character to another, so a voice that was
// found as two characters, or went to the wrong one, can be put right at once.
// Recordings follow their lines and the character left without lines is dropped.
func (s *Service) MoveLines(id, fromID, intoID string) (*Project, error) {
	_, err := s.store.update(id, func(p *Project) error {
		return p.moveLines(fromID, intoID)
	})
	if err != nil {
		return nil, err
	}
	return s.rebuildCharacters(id)
}

// MoveSelectedLines gives the chosen lines to another character, for a
// character that holds two voices and must be split by hand.
func (s *Service) MoveSelectedLines(id, intoID string, lineIDs []string) (*Project, error) {
	_, err := s.store.update(id, func(p *Project) error {
		return p.moveSelectedLines(lineIDs, intoID)
	})
	if err != nil {
		return nil, err
	}
	return s.rebuildCharacters(id)
}

// moveSelectedLines moves the given lines inside a project. Recordings that were
// changed for the old character follow their line.
func (p *Project) moveSelectedLines(lineIDs []string, intoID string) error {
	if p.character(intoID) == nil {
		return errors.New(msg("character not found", "karakter bulunamadı"))
	}
	moved := map[string]string{} // line id → the character it came from
	for _, id := range lineIDs {
		l := p.line(id)
		if l == nil {
			return errors.New(msg("line not found", "satır bulunamadı"))
		}
		if l.CharacterID == intoID {
			continue
		}
		moved[id] = l.CharacterID
		l.CharacterID = intoID
		// The voices were separated for the old pairing, so the swap goes.
		l.Swapped = false
	}
	if len(moved) == 0 {
		return errors.New(msg("no lines chosen to move", "taşınacak replik seçilmedi"))
	}
	for i := range p.Takes {
		t := &p.Takes[i]
		if from, ok := moved[t.LineID]; ok && t.TargetID == from {
			t.TargetID = intoID
		}
	}
	return nil
}

// moveLines moves the lines of one character to another inside a project.
func (p *Project) moveLines(fromID, intoID string) error {
	if fromID == intoID || p.character(fromID) == nil || p.character(intoID) == nil {
		return errors.New(msg("choose two different characters to move lines", "taşımak için iki farklı karakter seçin"))
	}
	for i := range p.Lines {
		if p.Lines[i].CharacterID == fromID {
			p.Lines[i].CharacterID = intoID
			// The voices separated for the old pairing no longer describe these
			// lines, so a swap kept from then must not be applied.
			p.Lines[i].Swapped = false
		}
	}
	for i := range p.Takes {
		if p.Takes[i].TargetID == fromID {
			p.Takes[i].TargetID = intoID
		}
	}
	// A character that has no line left has nothing to say.
	if p.lineCount(fromID) == 0 {
		p.Characters = slices.DeleteFunc(p.Characters, func(c Character) bool { return c.ID == fromID })
	}
	return nil
}

// rebuildCharacters makes new reference clips and voice prints after lines
// changed owner, and drops characters that have no lines left.
func (s *Service) rebuildCharacters(id string) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	settings := s.Settings()
	installed := localModels(s.home, s.modelCache(), settings.ModelFolders)
	separator := settings.SeparatorModel
	if p.Models.Separator != "" && isModelInstalled(p.Models.Separator, kindSeparator, installed) {
		separator = p.Models.Separator
	} else if fallback := fallbackModel(settings.SeparatorModel, kindSeparator, installed); fallback != "" {
		separator = fallback
	}
	var result struct {
		Characters []Character `json:"characters"`
		Warning    string      `json:"warning"`
	}
	err = s.engine.request("references", map[string]any{
		"projectDir": dir, "lines": p.Lines, "separator": separator,
	}, &result, s.report)
	if err != nil {
		return nil, err
	}
	return withNotice(result.Warning)(s.store.update(id, func(p *Project) error {
		p.Channels = result.Warning == ""
		p.Models = backfillModels(dir, p)
		p.Models.Separator = separator
		p.applyReferences(result.Characters)
		// Takes must not point at a character that is gone.
		for i := range p.Takes {
			t := &p.Takes[i]
			t.Matches = slices.DeleteFunc(t.Matches, func(m Match) bool { return p.character(m.CharacterID) == nil })
			if p.character(t.TargetID) == nil {
				t.TargetID = ""
				if l := p.line(t.LineID); l != nil {
					t.TargetID = l.CharacterID
				}
			}
		}
		return nil
	}))
}

// applyReferences writes the voice samples the engine made back into the
// project. A character added by hand has no lines yet, so it keeps its place
// with empty samples; one whose lines are gone leaves the list.
func (p *Project) applyReferences(found []Character) {
	kept := make([]Character, 0, len(p.Characters))
	for _, c := range p.Characters {
		i := slices.IndexFunc(found, func(f Character) bool { return f.ID == c.ID })
		switch {
		case i >= 0:
			c.Seconds, c.Reference, c.Track = found[i].Seconds, found[i].Reference, found[i].Track
			c.Added = false
		case c.Added:
			c.Seconds, c.Reference, c.Track = 0, "", ""
		default:
			continue
		}
		kept = append(kept, c)
	}
	p.Characters = kept
}

func (s *Service) convert(dir string, p *Project, t *Take, targetID, vcEngine string) error {
	target := p.character(targetID)
	if target == nil {
		return errors.New(msg("target character not found", "hedef karakter bulunamadı"))
	}
	out := "takes/" + t.ID + ".vc.wav"
	err := s.engine.request("convert", map[string]any{
		"source":    filepath.Join(dir, t.Raw),
		"reference": filepath.Join(dir, target.Reference),
		"output":    filepath.Join(dir, out),
		"engine":    vcEngine,
	}, nil, s.report)
	if err != nil {
		return err
	}
	t.Converted, t.TargetID, t.Engine = out, targetID, vcEngine
	t.Edits.UseConverted = true
	return nil
}

func lineLength(p *Project, lineID string) float64 {
	if l := p.line(lineID); l != nil {
		return l.End - l.Start
	}
	return 0
}

// SaveRecording stores a recording made in the window. lineID may be empty for
// a free take. targetID empty means the line's character, or else the most
// similar one. With auto the take is converted, fitted and placed on the line.
func (s *Service) SaveRecording(id, lineID, targetID string, data []byte, auto bool, vcEngine string) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New(msg("recording is empty. Check the microphone permission", "kayıt boş. Mikrofon iznini kontrol edin"))
	}

	t := Take{ID: newID(), LineID: lineID, Matches: []Match{}, Edits: Edits{Speed: 1, Normalize: true}}
	upload := filepath.Join(dir, "takes", t.ID+".upload")
	if err := os.WriteFile(upload, data, 0o644); err != nil {
		return nil, err
	}
	defer os.Remove(upload)
	t.Raw = "takes/" + t.ID + ".wav"
	if err := ffmpeg("-i", upload, "-ac", "1", "-ar", strconv.Itoa(mixRate), filepath.Join(dir, t.Raw)); err != nil {
		return nil, err
	}

	var bounds struct {
		Start    float64 `json:"start"`
		End      float64 `json:"end"`
		Duration float64 `json:"duration"`
		Speech   bool    `json:"speech"`
		Peak     float64 `json:"peak"`
		Loud     float64 `json:"loud"`
	}
	s.report(msg("Inspecting recording", "Kayıt inceleniyor"), 0.1)
	if err := s.engine.request("bounds", map[string]any{"audio": filepath.Join(dir, t.Raw)}, &bounds, nil); err != nil {
		return nil, err
	}
	t.RawLength = bounds.Duration
	t.Edits.TrimStart = max(0, bounds.Start-0.05)
	t.Edits.TrimEnd = max(0, bounds.Duration-bounds.End-0.1)

	gain, silent := recordingGain(bounds.Speech, bounds.Peak, bounds.Loud)
	if silent {
		// Matching or converting noise would only produce nonsense.
		t.Warning = msg("No speech is audible in the recording. Check that the right microphone is selected.", "Kayıtta konuşma duyulmuyor. Doğru mikrofonun seçili olduğunu kontrol edin.")
		t.Edits.TrimStart, t.Edits.TrimEnd, t.Edits.Normalize = 0, 0, false
		auto = false
	} else if gain > 0 {
		louder := filepath.Join(dir, "takes", t.ID+".gain.wav")
		if err := ffmpeg("-i", filepath.Join(dir, t.Raw), "-af", "volume="+num(gain)+"dB", louder); err != nil {
			return nil, err
		}
		if err := os.Rename(louder, filepath.Join(dir, t.Raw)); err != nil {
			return nil, err
		}
		if gain > 18 {
			t.Warning = fmt.Sprintf(msg("The recording was very quiet, raised by %.0f dB. Move closer to the microphone for a cleaner sound.", "Kayıt çok kısıktı, %.0f dB yükseltildi. Daha temiz ses için mikrofona yaklaşın."), gain)
		}
	}

	if p.Analyzed && !silent {
		s.report(msg("Comparing with characters", "Karakterlerle karşılaştırılıyor"), 0.15)
		var matched struct {
			Matches []Match `json:"matches"`
		}
		err := s.engine.request("match", map[string]any{"projectDir": dir, "audio": filepath.Join(dir, t.Raw)}, &matched, nil)
		if err != nil {
			t.Warning = err.Error()
		} else {
			t.Matches = matched.Matches
		}
	}

	if targetID == "" {
		if l := p.line(lineID); l != nil {
			targetID = l.CharacterID
		} else if len(t.Matches) > 0 {
			targetID = t.Matches[0].CharacterID
		}
	}
	t.TargetID = targetID

	if auto && targetID != "" {
		t.Edits.FitLine = lineID != ""
		// A failed conversion must not cost the user the recording.
		if err := s.convert(dir, p, &t, targetID, vcEngine); err != nil {
			t.Warning = strings.TrimSpace(t.Warning + msg(" Voice conversion failed: ", " Ses dönüştürülemedi: ") + err.Error())
		}
	}
	if err := renderTake(dir, &t, lineLength(p, lineID)); err != nil {
		return nil, err
	}

	return s.store.update(id, func(p *Project) error {
		p.Takes = append(p.Takes, t)
		// A silent take must not replace the original voice on the line.
		if l := p.line(lineID); l != nil && !silent {
			l.TakeID = t.ID
		}
		return nil
	})
}

// PickAudio shows the dialog for adding a ready made recording.
func (s *Service) PickAudio() (string, error) {
	return application.Get().Dialog.OpenFile().
		SetTitle(msg("Choose an audio file", "Ses dosyası seçin")).
		AddFilter(msg("Audio", "Ses"), "*.wav;*.mp3;*.m4a;*.aac;*.flac;*.ogg;*.mp4;*.mov").
		PromptForSingleSelection()
}

// AddTakeFromFile adds an external audio file onto a line (or as a free take).
// Unlike a raw microphone recording, external files are kept intact without
// speech-VAD rejection or automatic edge trimming, and are only voice-converted
// when auto is true.
func (s *Service) AddTakeFromFile(id, lineID, targetID, path string, auto bool, vcEngine string) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	t := Take{ID: newID(), LineID: lineID, Matches: []Match{}, Edits: Edits{Speed: 1, Normalize: false}}
	if err := os.MkdirAll(filepath.Join(dir, "takes"), 0o755); err != nil {
		return nil, err
	}
	t.Raw = "takes/" + t.ID + ".wav"
	s.report(msg("Preparing audio file", "Ses dosyası hazırlanıyor"), 0.1)
	if err := ffmpeg("-i", path, "-ac", "1", "-ar", strconv.Itoa(mixRate), filepath.Join(dir, t.Raw)); err != nil {
		return nil, err
	}
	info, err := probe(filepath.Join(dir, t.Raw))
	if err != nil {
		return nil, err
	}
	if info.Duration < 0.05 {
		os.Remove(filepath.Join(dir, t.Raw))
		return nil, errors.New(msg("the chosen audio file is empty or too short", "seçilen ses dosyası boş veya çok kısa"))
	}
	t.RawLength = info.Duration

	if p.Analyzed {
		s.report(msg("Comparing with characters", "Karakterlerle karşılaştırılıyor"), 0.2)
		var matched struct {
			Matches []Match `json:"matches"`
		}
		if err := s.engine.request("match", map[string]any{"projectDir": dir, "audio": filepath.Join(dir, t.Raw)}, &matched, nil); err == nil {
			t.Matches = matched.Matches
		}
	}

	if targetID == "" {
		if l := p.line(lineID); l != nil {
			targetID = l.CharacterID
		} else if len(t.Matches) > 0 {
			targetID = t.Matches[0].CharacterID
		}
	}
	t.TargetID = targetID

	if auto && targetID != "" {
		t.Edits.FitLine = lineID != ""
		if err := s.convert(dir, p, &t, targetID, vcEngine); err != nil {
			t.Warning = strings.TrimSpace(t.Warning + msg(" Voice conversion failed: ", " Ses dönüştürülemedi: ") + err.Error())
		}
	}
	if err := renderTake(dir, &t, lineLength(p, lineID)); err != nil {
		return nil, err
	}

	return s.store.update(id, func(p *Project) error {
		p.Takes = append(p.Takes, t)
		if l := p.line(lineID); l != nil {
			l.TakeID = t.ID
		}
		return nil
	})
}

// LineClip cuts the original voice of a line, so it can be heard on its own.
// It returns the file name inside the project.
func (s *Service) LineClip(id, lineID string) (string, error) {
	p, err := s.store.load(id)
	if err != nil {
		return "", err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return "", err
	}
	l := p.line(lineID)
	if l == nil {
		return "", errors.New(msg("line not found", "satır bulunamadı"))
	}
	source, version := "vocals.wav", int64(0)
	if c := p.character(l.CharacterID); c != nil && c.Track != "" {
		if info, err := os.Stat(filepath.Join(dir, c.Track)); err == nil {
			source, version = c.Track, info.ModTime().UnixMilli()
		}
	}
	name := fmt.Sprintf("clips/%s-%d-%d-%d.wav", l.CharacterID, int(l.Start*1000), int(l.End*1000), version)
	out := filepath.Join(dir, name)
	if _, err := os.Stat(out); err == nil {
		return name, nil
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	return name, ffmpeg("-i", filepath.Join(dir, source), "-ss", num(l.Start), "-to", num(l.End), "-ac", "1", out)
}

// changeTake applies a change to a copy of the take, renders it and saves.
func (s *Service) changeTake(id, takeID string, change func(dir string, p *Project, t *Take) error) (*Project, error) {
	p, err := s.store.load(id)
	if err != nil {
		return nil, err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	found := p.take(takeID)
	if found == nil {
		return nil, errors.New(msg("take not found", "kayıt bulunamadı"))
	}
	t := *found
	if err := change(dir, p, &t); err != nil {
		return nil, err
	}
	t.Warning = ""
	if err := renderTake(dir, &t, lineLength(p, t.LineID)); err != nil {
		return nil, err
	}
	return s.store.update(id, func(p *Project) error {
		current := p.take(takeID)
		if current == nil {
			return errors.New(msg("the take was deleted", "kayıt silinmiş"))
		}
		*current = t
		return nil
	})
}

// UpdateTake applies manual edits to a take.
func (s *Service) UpdateTake(id, takeID string, edits Edits) (*Project, error) {
	return s.changeTake(id, takeID, func(_ string, _ *Project, t *Take) error {
		t.Edits = edits
		return nil
	})
}

// ConvertTake gives a recording the voice of a character.
func (s *Service) ConvertTake(id, takeID, targetID, vcEngine string) (*Project, error) {
	return s.changeTake(id, takeID, func(dir string, p *Project, t *Take) error {
		return s.convert(dir, p, t, targetID, vcEngine)
	})
}

// SelectTake chooses which take plays on a line. An empty takeID restores the
// original voice.
func (s *Service) SelectTake(id, lineID, takeID string) (*Project, error) {
	return s.store.update(id, func(p *Project) error {
		l := p.line(lineID)
		if l == nil {
			return errors.New(msg("line not found", "satır bulunamadı"))
		}
		l.TakeID = takeID
		return nil
	})
}

// DeleteTake removes a recording.
func (s *Service) DeleteTake(id, takeID string) (*Project, error) {
	dir, err := s.store.dir(id)
	if err != nil {
		return nil, err
	}
	return s.store.update(id, func(p *Project) error {
		t := p.take(takeID)
		if t == nil {
			return nil
		}
		for _, name := range []string{t.Raw, t.Converted, t.Rendered} {
			if name != "" {
				os.Remove(filepath.Join(dir, name))
			}
		}
		for i := range p.Lines {
			if p.Lines[i].TakeID == takeID {
				p.Lines[i].TakeID = ""
			}
		}
		p.Takes = slices.DeleteFunc(p.Takes, func(t Take) bool { return t.ID == takeID })
		return nil
	})
}

// Preview renders the current dub and returns its file name in the project.
func (s *Service) Preview(id string, keepOriginal bool) (string, error) {
	p, err := s.store.load(id)
	if err != nil {
		return "", err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return "", err
	}
	return "preview.wav", mixDub(dir, p, keepOriginal, filepath.Join(dir, "preview.wav"))
}

func normalizeExportRange(duration, start, end float64) (float64, float64, bool, error) {
	if duration <= 0 {
		return 0, 0, false, nil
	}
	if start == 0 && end == 0 {
		return 0, duration, false, nil
	}
	start = clamp(start, 0, duration)
	if end <= 0 || end > duration {
		end = duration
	}
	if end-start < 0.1 {
		return 0, 0, false, errors.New(msg("selected range must be at least 0.1 s", "seçilen aralık en az 0,1 sn olmalı"))
	}
	if start <= 0.05 && end >= duration-0.05 {
		return 0, duration, false, nil
	}
	return start, end, true, nil
}

func rangeFileTag(start, end float64) string {
	clockTag := func(sec float64) string {
		total := int(math.Round(sec))
		return fmt.Sprintf("%02d-%02d", total/60, total%60)
	}
	return fmt.Sprintf(" %s_%s", clockTag(start), clockTag(end))
}

func (s *Service) exportDub(id string, keepOriginal bool, out string) error {
	return s.exportDubRange(id, keepOriginal, 0, 0, out)
}

func (s *Service) exportDubRange(id string, keepOriginal bool, start, end float64, out string) error {
	p, err := s.store.load(id)
	if err != nil {
		return err
	}
	from, to, trimmed, err := normalizeExportRange(p.Duration, start, end)
	if err != nil {
		return err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return err
	}
	mix := filepath.Join(dir, "export.wav")
	defer os.Remove(mix)
	if err := mixDub(dir, p, keepOriginal, mix); err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(out))
	if trimmed {
		span := num(to - from)
		at := num(from)
		switch ext {
		case ".mp4", ".mov", ".m4v":
			if p.Video == "" {
				return ffmpeg("-ss", at, "-i", mix, "-t", span, "-c:a", "aac", "-b:a", "192k", out)
			}
			return ffmpeg(
				"-ss", at, "-i", filepath.Join(dir, p.Video),
				"-ss", at, "-i", mix,
				"-t", span,
				"-map", "0:v:0", "-map", "1:a:0",
				"-c:v", "libx264", "-preset", "veryfast", "-crf", "22", "-pix_fmt", "yuv420p",
				"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
				"-c:a", "aac", "-b:a", "192k",
				"-shortest",
				out,
			)
		default:
			return ffmpeg("-ss", at, "-i", mix, "-t", span, out)
		}
	}
	switch ext {
	case ".mp4", ".mov", ".m4v":
		if p.Video == "" {
			return ffmpeg("-i", mix, "-c:a", "aac", "-b:a", "192k", out)
		}
		return ffmpeg("-i", filepath.Join(dir, p.Video), "-i", mix, "-map", "0:v:0", "-map", "1:a:0",
			"-c:v", "copy", "-c:a", "aac", "-b:a", "192k", out)
	case ".wav":
		return copyFile(mix, out)
	default:
		return ffmpeg("-i", mix, out)
	}
}

func (s *Service) beginExport() (context.Context, func()) {
	s.exportMu.Lock()
	if s.cancelExport != nil {
		s.cancelExport()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelExport = cancel
	s.exportMu.Unlock()
	return ctx, func() {
		s.exportMu.Lock()
		s.cancelExport = nil
		s.exportMu.Unlock()
		cancel()
	}
}

func (s *Service) cancelExportRange() {
	s.exportMu.Lock()
	cancel := s.cancelExport
	s.cancelExport = nil
	s.exportMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// resolveSourceMedia locates the full-length video (if any) and audio source
// file for a project without mutating project files on disk.
func resolveSourceMedia(dir string, p *Project) (videoPath, audioPath string, err error) {
	if p.Preview != "" {
		candidate := filepath.Join(dir, p.Preview)
		if _, statErr := os.Stat(candidate); statErr == nil {
			videoPath = candidate
		}
	}
	if videoPath == "" && p.Video != "" && p.SourceDuration <= 0 {
		candidate := filepath.Join(dir, p.Video)
		if _, statErr := os.Stat(candidate); statErr == nil {
			videoPath = candidate
		}
	}
	if videoPath == "" && p.Source != "" {
		if info, probeErr := probe(p.Source); probeErr == nil && info.VideoCodec != "" {
			videoPath = p.Source
		}
	}
	for _, candidate := range []string{
		filepath.Join(dir, fullAudio),
		filepath.Join(dir, "audio.wav"),
		p.Source,
	} {
		if candidate == "" {
			continue
		}
		if _, statErr := os.Stat(candidate); statErr == nil {
			audioPath = candidate
			break
		}
	}
	if videoPath == "" && audioPath == "" {
		return "", "", errors.New(msg("the project's media file was not found. Import the file again", "projenin medya dosyası bulunamadı. Dosyayı yeniden içe aktarın"))
	}
	return videoPath, audioPath, nil
}

func (s *Service) exportSourceRange(ctx context.Context, id string, start, end float64, out string) error {
	p, err := s.store.load(id)
	if err != nil {
		return err
	}
	from, to, trimmed, err := normalizeExportRange(p.wholeFile(), start, end)
	if err != nil {
		return err
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return err
	}
	videoPath, audioPath, err := resolveSourceMedia(dir, p)
	if err != nil {
		return err
	}
	s.report(msg("Exporting range", "Aralık dışa aktarılıyor"), 0.25)

	ext := strings.ToLower(filepath.Ext(out))
	isVideoExt := ext == ".mp4" || ext == ".mov" || ext == ".m4v"
	var runErr error
	if trimmed {
		at := num(from)
		span := num(to - from)
		if isVideoExt && videoPath != "" {
			runErr = ffmpegContext(
				ctx,
				"-ss", at, "-i", videoPath,
				"-t", span,
				"-map", "0:v:0", "-map", "0:a:0?",
				"-c:v", "libx264", "-preset", "veryfast", "-crf", "22", "-pix_fmt", "yuv420p",
				"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
				"-c:a", "aac", "-b:a", "192k",
				"-movflags", "+faststart",
				out,
			)
		} else {
			src := audioPath
			if src == "" {
				src = videoPath
			}
			if isVideoExt {
				runErr = ffmpegContext(ctx, "-ss", at, "-i", src, "-t", span, "-vn", "-c:a", "aac", "-b:a", "192k", out)
			} else {
				runErr = ffmpegContext(ctx, "-ss", at, "-i", src, "-t", span, "-vn", out)
			}
		}
	} else {
		if isVideoExt && videoPath != "" {
			if strings.EqualFold(filepath.Ext(videoPath), ext) {
				runErr = copyFile(videoPath, out)
			} else {
				runErr = ffmpegContext(
					ctx,
					"-i", videoPath,
					"-map", "0:v:0", "-map", "0:a:0?",
					"-c:v", "libx264", "-preset", "veryfast", "-crf", "22", "-pix_fmt", "yuv420p",
					"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
					"-c:a", "aac", "-b:a", "192k",
					"-movflags", "+faststart",
					out,
				)
			}
		} else {
			src := audioPath
			if src == "" {
				src = videoPath
			}
			if ext == ".wav" && strings.EqualFold(filepath.Ext(src), ".wav") {
				runErr = copyFile(src, out)
			} else if isVideoExt {
				runErr = ffmpegContext(ctx, "-i", src, "-vn", "-c:a", "aac", "-b:a", "192k", out)
			} else {
				runErr = ffmpegContext(ctx, "-i", src, "-vn", out)
			}
		}
	}
	if runErr != nil {
		if ctx.Err() != nil {
			_ = os.Remove(out)
		}
		return runErr
	}
	s.report(msg("Exporting range", "Aralık dışa aktarılıyor"), 1)
	return nil
}

// ExportSourceRange asks where to save and writes the selected time range of
// the imported source video or audio without running analysis. It returns an
// empty string when the save dialog is cancelled.
func (s *Service) ExportSourceRange(id string, start, end float64) (string, error) {
	p, err := s.store.load(id)
	if err != nil {
		return "", err
	}
	from, to, trimmed, err := normalizeExportRange(p.wholeFile(), start, end)
	if err != nil {
		return "", err
	}
	tag := ""
	if trimmed {
		tag = rangeFileTag(from, to)
	}
	ext := ".wav"
	if p.Preview != "" || p.Video != "" {
		ext = ".mp4"
	}
	name := p.Name + tag + ext
	out, err := application.Get().Dialog.SaveFile().SetFilename(unsafeName.Replace(name)).PromptForSingleSelection()
	if err != nil || out == "" {
		return "", err
	}
	ctx, done := s.beginExport()
	defer done()
	return out, s.exportSourceRange(ctx, id, from, to, out)
}

// ExportDub asks where to save and writes the dubbed video or audio. It
// returns an empty string when the dialog is cancelled.
func (s *Service) ExportDub(id string, keepOriginal bool) (string, error) {
	return s.ExportDubRange(id, keepOriginal, 0, 0)
}

// ExportDubRange asks where to save and writes the selected time range of the
// dubbed video or audio. Passing 0, 0 exports the entire project.
func (s *Service) ExportDubRange(id string, keepOriginal bool, start, end float64) (string, error) {
	p, err := s.store.load(id)
	if err != nil {
		return "", err
	}
	from, to, trimmed, err := normalizeExportRange(p.Duration, start, end)
	if err != nil {
		return "", err
	}
	tag := ""
	if trimmed {
		tag = rangeFileTag(from, to)
	}
	name := p.Name + msg(" dub", " dublaj") + tag + ".wav"
	if p.Video != "" {
		name = p.Name + msg(" dub", " dublaj") + tag + ".mp4"
	}
	out, err := application.Get().Dialog.SaveFile().SetFilename(unsafeName.Replace(name)).PromptForSingleSelection()
	if err != nil || out == "" {
		return "", err
	}
	return out, s.exportDubRange(id, keepOriginal, from, to, out)
}

// ExportAssets asks for a folder and writes the voice of each chosen character
// there (all when the list is empty), and the background with the whole voice
// track when background is set.
func (s *Service) ExportAssets(id string, characterIDs []string, background bool) (string, error) {
	p, err := s.store.load(id)
	if err != nil {
		return "", err
	}
	for _, cid := range characterIDs {
		if p.character(cid) == nil {
			return "", fmt.Errorf(msg("character not found: %s", "karakter bulunamadı: %s"), cid)
		}
	}
	dir, err := s.store.dir(id)
	if err != nil {
		return "", err
	}
	parent, err := application.Get().Dialog.OpenFile().
		SetTitle(msg("Folder to save the files in", "Dosyaların kaydedileceği klasör")).
		CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(true).
		PromptForSingleSelection()
	if err != nil || parent == "" {
		return "", err
	}
	folder := filepath.Join(parent, unsafeName.Replace(p.Name)+msg(" voices", " sesler"))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	return folder, exportAssets(dir, p, folder, characterIDs, background)
}
