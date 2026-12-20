# VoiceCast

**English** | [Türkçe](README.tr.md)

A desktop dubbing studio for dubbing artists that runs locally, built with Go, [Wails 3](https://v3.wails.io) and Svelte 5; all audio processing happens directly on your computer.



![The VoiceCast studio in the default English interface](docs/voicecast.png)

*The studio in the default English interface. Switch the interface language to **Türkçe** anytime from **Settings**.*

## Features

- **Range selection:** Analyzes only the part of the video or audio you choose, or saves only that selected range directly without running analysis.
- **Source separation and transcript:** Separates the background sound, turns speech into text and groups characters automatically.
- **Splitting simultaneous speakers:** Splits overlapping speech into character channels; you can listen to a single character in sync with the video.
- **Manual editing:** Edit line ranges, text and character assignments; add and merge characters.
- **Script translation (optional):** Automatically translate dubbing lines per line, per character, or across the whole scene, with automatic original-text backup and one-click restore.
- **Recording, similarity and voice conversion:** Record with a live level meter or load an external audio file, measure voice similarity to characters and convert the voice to a target character.
- **Audio editing and export:** Export the dubbed video/audio, a timestamped transcript and character voices with effects such as trim, speed, pitch, echo and noise reduction.
- **Project packaging (.zip):** Shares the selected scene, audio, recordings, transcript and the models used in a single `.zip` file.

## Download and Installation

The download contains the whole audio engine. On the first launch the app installs its own Python runtime, the audio libraries and `ffmpeg`, and downloads the models — all inside the app's own folder. No terminal, no Homebrew, no project folder.

### 1. Download the App

- **macOS:** [download voicecast.dmg](https://github.com/Rhaluk/voicecast/releases/latest/download/voicecast.dmg) — open it and drag `voicecast.app` into the **Applications** folder.
- **Windows:** [download voicecast.exe](https://github.com/Rhaluk/voicecast/releases/latest/download/voicecast.exe) — download it and run it directly.

### 2. First Launch

The current release is not signed or notarized yet:

- **macOS:** double-clicking may be blocked by Gatekeeper. Right-click the app and choose **Open**, or run
  ```sh
  xattr -dr com.apple.quarantine /Applications/voicecast.app
  ```
- **Windows:** SmartScreen may warn. Choose **More info → Run anyway**.

Then press **Install** on the screen that opens. The app:

1. downloads Python and the audio libraries (about 1 GB),
2. installs `ffmpeg` (about 120 MB),
3. downloads the models (about 2.4 GB; you can untick this and let the first analysis fetch them).

Allow about 4 GB of free disk space and keep the connection open for this one-time step. Python and `ffmpeg` are kept in the app's own folder:

- **macOS:** `~/Library/Application Support/voicecast/engine`
- **Windows:** `%APPDATA%\voicecast\engine`

The models go to the standard Hugging Face and Torch caches (`~/.cache/huggingface`, `~/.cache/torch`), so models downloaded before — for example by the manual setup below — are reused. **Settings → Audio engine → Reinstall / repair** repeats the installation and only fetches what is missing; the log is written next to it as `install.log`. Deleting the engine folder removes the engine, and the app offers to install it again on the next launch.

### Optional: the overlap detector

The overlap detector is the one model that needs a Hugging Face account, because its licence is accepted per user. The app asks once after the installation and offers it again in **Settings → Audio engine**:

1. Open the [model page](https://huggingface.co/pyannote/speaker-diarization-community-1) and accept the conditions.
2. Create a [read token](https://huggingface.co/settings/tokens) if the download asks for one and paste it in the app.
3. Press **Download**.

Without it everything still works: every second of speech is separated instead of only the overlapping parts, which is slower. If the download keeps failing, **Do it in Terminal instead** shows the two steps the app would run — `hf auth login`, then the bundled `engine/prefetch.py` — with copy buttons, and you can skip the step entirely.

## Development and Packaging

Working from a checkout uses the project folder as before, so `VOICECAST_HOME` and a `.venv` still work there. To run from source or build your own `.dmg` / `.exe` package you need Go 1.26+, Node 20.19+ (or 22.12+), and the [Wails 3 CLI](https://v3.wails.io):

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@latest
wails3 dev                       # run in development mode
wails3 task darwin:package:dmg   # build bin/voicecast.dmg for macOS
wails3 task windows:build        # build bin/voicecast.exe for Windows
```

The Python side can be installed in the checkout exactly as before:

```sh
brew install ffmpeg uv
uv venv --python 3.12 .venv
uv pip install --python .venv/bin/python -r engine/requirements.txt
uv pip install --python .venv/bin/python --no-deps clearvoice==0.1.2 speechbrain>=1.1
```

## Models

Models are downloaded automatically, either during the installation or on the first analysis; there is nothing to install by hand:

- **Demucs** (`htdemucs`, ~84 MB) separates the background.
- **faster-whisper** (`large-v3-turbo`, ~1.6 GB) turns speech into text.
- **WeSpeaker ResNet34** (~27 MB) builds voice prints and voice similarity.
- **MossFormer2** (~640 MB) splits people who speak at the same time.

One default is different: the overlap detector `pyannote/speaker-diarization-community-1` (~34 MB) is a **gated** Hugging Face model. Analysis also works without it, but then every second of speech is separated instead of only the overlapping parts — much slower, and the ~640 MB MossFormer2 model is downloaded even when nobody speaks at the same time. See [Optional: the overlap detector](#optional-the-overlap-detector) for the in-app sign-in.

If you want, you can choose different Hugging Face models or external models in a local folder from the **Settings** screen.

| Task | Default / Supported Tools |
| --- | --- |
| Background separation | [Demucs](https://github.com/adefossez/demucs) (`htdemucs`) |
| Transcript | [faster-whisper](https://github.com/SYSTRAN/faster-whisper), Hugging Face Transformers (Whisper) |
| Voice print and similarity | [WeSpeaker ResNet34](https://huggingface.co/pyannote/wespeaker-voxceleb-resnet34-LM), `pyannote/embedding`, [SpeechBrain](https://github.com/speechbrain/speechbrain), ONNX |
| Overlap separation | [MossFormer2](https://huggingface.co/alibabasglab/MossFormer2_SS_16K), [SpeechBrain SepFormer](https://github.com/speechbrain/speechbrain) |
| Voice conversion | [coqui-tts](https://github.com/idiap/coqui-ai-TTS) (kNN-VC, OpenVoice v2, FreeVC) |
| Trim, effects, mix | `ffmpeg` |

> The legacy `pyannote/embedding` model (only used if you select it) also requires Hugging Face approval.

## Script Translation (Optional)

All audio processing stays local on your computer. If you use the **Translate** menu in the studio or the per-line **Translate** button, **line texts are sent to the selected service only when you click Translate** — never automatically in the background. Original texts are backed up on each line so you can restore them anytime.

Supported providers (configurable in **Settings → Script translation**):

- **Google Translate** (`client=gtx`, experimental / unofficial, no API key — may rate-limit)
- **MyMemory** (free, no API key)
- **DeepL API** (Free `:fx` and Pro keys auto-detected)
- **LibreTranslate** (hosted or self-hosted, e.g. `http://localhost:5000` to keep translations local)
- **OpenAI-compatible LLM** (OpenAI, Gemini OpenAI endpoint, OpenRouter, or local Ollama / LM Studio)

API keys are stored separately from `settings.json` in a restricted `0600` file (`translate-keys.json`) inside the app data folder, are never returned to the UI, and are never included in exported `.zip` project packages. Custom endpoints require HTTPS (plain HTTP is allowed only for `localhost`, `127.0.0.1`, and `::1`).

## Contributing

Bug reports, feature ideas and code contributions are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains what to include in a bug report or feature request, and lists popular models that could be added or tested. Issues and pull requests in English or Turkish are both fine.

## License

This project is licensed under the [MIT License](LICENSE).
