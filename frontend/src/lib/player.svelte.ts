import { Service, app, errorText, media, notify } from "./app.svelte";

export type Monitor = "original" | "background" | "dub";

export const PLAYBACK_RATES = [0.25, 0.5, 0.75, 1, 1.25, 1.5, 1.75, 2, 4] as const;

/**
 * The picture is the clock. In "background" and "dub" modes it is muted and a
 * second audio element follows it.
 */
class Player {
  time = $state(0);
  playing = $state(false);
  rate = $state(1);
  monitor = $state<Monitor>("original");
  keepOriginal = $state(true);
  // The single file player: takes, character samples, original lines.
  clipUrl = $state("");
  clipTime = $state(0);
  clipPlaying = $state(false);
  /** The character whose voice is heard alone, in step with the picture. */
  solo = $state("");

  private segments: { start: number; end: number }[] = [];
  private monitorSrc = ""; // what the companion track plays outside solo

  // Web Audio engine: used both for solo line buffers and for decoded
  // "background" / "dub" companion mixes so playback never stalls on HTTP range
  // seeks or CoreAudio playbackRate toggling.
  private audio: AudioContext | null = null;
  private monitorGain: GainNode | null = null;
  private monitorBuffer: AudioBuffer | null = null;
  private monitorSource: AudioBufferSourceNode | null = null;
  private monitorStartCtx = 0;
  private monitorStartVideo = 0;
  private monitorSeq = 0;
  private soloLines: { id: string; start: number; end: number }[] = [];
  private buffers = new Map<string, Promise<AudioBuffer | null>>();
  private ready = new Map<string, AudioBuffer>();
  private voices = new Map<string, AudioBufferSourceNode>();
  private jumping = false;
  private jumpToken = 0;

  private cancelJump() {
    this.jumpToken++;
    this.jumping = false;
  }

  video: HTMLMediaElement | null = null;
  private side = new Audio();
  // A timer, not animation frames: those stop when the window is not painting,
  // and the sound would then lose the picture.
  private timer: ReturnType<typeof setInterval> | undefined;
  private stopAt: number | null = null;
  private clip = new Audio();
  /** Film time where the loaded clip begins, when it belongs to a moment of the film. */
  private clipAt: number | null = null;
  /** The picture is silently following the clip. */
  private following = false;

  constructor() {
    this.clip.onplay = () => {
      this.clipPlaying = true;
      this.follow();
      this.clipTick();
    };
    this.clip.onpause = this.clip.onended = () => {
      this.clipPlaying = false;
      this.clipTime = this.clip.currentTime;
      this.unfollow();
    };
    this.clip.onseeked = () => {
      if (this.following) this.syncPicture(true);
    };
    this.side.onloadedmetadata = () => {
      if (this.video && this.monitor !== "original" && !this.solo) {
        this.syncSide(true);
      }
    };
  }

  private clipTick = () => {
    this.clipTime = this.clip.currentTime;
    if (this.following) this.syncPicture(false);
    if (!this.clip.paused) requestAnimationFrame(this.clipTick);
  };

  /** Starts the muted picture at the clip's moment of the film. */
  private follow() {
    const video = this.video;
    if (!video || this.clipAt === null) return;
    this.endSolo();
    this.stopAt = null;
    this.side.pause();
    this.stopMonitorSound();
    this.following = true;
    video.muted = true;
    this.syncPicture(true);
    video.play().catch(() => {});
  }

  private unfollow() {
    if (!this.following) return;
    this.following = false;
    const video = this.video;
    if (!video) return;
    video.pause();
    video.muted = this.monitor !== "original";
    this.time = video.currentTime;
  }

  private syncPicture(force: boolean) {
    const video = this.video;
    if (!video || this.clipAt === null) return;
    const want = Math.max(0, this.clipAt + this.clip.currentTime);
    if (force || (!video.seeking && Math.abs(video.currentTime - want) > 0.15)) video.currentTime = want;
    this.time = video.currentTime;
  }

  attach(video: HTMLMediaElement) {
    this.video = video;
    this.time = 0;
    video.defaultPlaybackRate = this.rate;
    video.playbackRate = this.rate;
    video.onplay = () => {
      if (this.following) return; // the clip is the clock
      this.clip.pause();
      this.playing = true;
      this.audio?.resume();
      if (!this.solo && !this.monitorBuffer) this.syncSide(true);
      clearInterval(this.timer);
      this.timer = setInterval(this.tick, 30);
    };
    video.onpause = () => {
      if (this.following) return;
      this.playing = false;
      this.side.pause();
      this.stopMonitorSound();
      this.silence();
      clearInterval(this.timer);
      this.time = video.currentTime;
    };
    // Companion and solo sounds start once frames really move, and stop whenever they do not.
    video.onplaying = () => {
      if (this.following) return;
      if (this.solo) this.voice();
      else this.startMonitorSound();
    };
    video.onwaiting = video.onseeking = () => {
      if (this.following) return;
      this.stopMonitorSound();
      this.silence();
    };
    video.onseeked = () => {
      if (this.following) return;
      this.time = video.currentTime;
      if (this.solo) this.voice();
      else if (this.monitorBuffer) this.startMonitorSound();
      else this.syncSide(true);
    };
  }

  detach() {
    this.video?.pause();
    this.side.pause();
    this.stopMonitorSound();
    this.monitorBuffer = null;
    this.clip.pause();
    clearInterval(this.timer);
    this.following = false;
    this.endSolo();
    this.video = null;
    this.rate = 1;
    this.solo = "";
    this.monitor = "original";
    this.side.defaultPlaybackRate = 1;
    this.side.playbackRate = 1;
    this.clip.defaultPlaybackRate = 1;
    this.clip.playbackRate = 1;
    this.side.removeAttribute("src");
    this.clipUrl = "";
  }

  private tick = () => {
    if (!this.video) return;
    this.time = this.video.currentTime;
    if (this.solo) return this.soloTick();
    if (this.stopAt !== null && this.time >= this.stopAt) {
      this.stopAt = null;
      this.video.pause();
      return;
    }
    this.syncSide(false);
  };

  private soloTick() {
    const video = this.video!;
    const now = video.currentTime;
    this.prefetch(now);
    if (video.seeking || this.jumping) return;
    // Jump over everyone else's lines.
    const next = this.segments.find((s) => now < s.end);
    if (!next) {
      video.pause();
      this.endSolo();
      return;
    }
    if (now < next.start - 0.05) {
      this.jump(next.start);
      return;
    }
    // Lines decoded after the sound started join in now.
    if (!video.paused && video.readyState >= 3) this.voice();
  }

  /**
   * Moves the picture to `time` and plays on only once it stands there and the
   * sound for it is decoded. A seek while playing lets frames resume at an
   * unknown moment; a fresh play() always announces itself with "playing",
   * which is when the sound starts.
   */
  private async jump(time: number) {
    const video = this.video;
    if (!video) return;
    const token = ++this.jumpToken;
    this.jumping = true;
    this.silence();
    video.pause();
    const due = this.soloLines.filter((l) => l.end > time).slice(0, 2);
    const sound = Promise.all(due.map((l) => this.fetchLine(l.id)));
    const seeked =
      Math.abs(video.currentTime - time) < 0.01
        ? Promise.resolve()
        : new Promise((done) => video.addEventListener("seeked", done, { once: true }));
    video.currentTime = time;
    await Promise.race([Promise.all([sound, seeked]), new Promise((done) => setTimeout(done, 2500))]);
    if (token !== this.jumpToken || !this.solo || this.video !== video) return;
    this.jumping = false;
    video.play().catch((e) => notify(errorText(e), true));
  }

  /** Decodes one line of the solo character, once. */
  private fetchLine(id: string): Promise<AudioBuffer | null> {
    let job = this.buffers.get(id);
    if (job) return job;
    const project = app.project!;
    const ctx = this.audio!;
    const ready = this.ready; // a later playSolo starts a new map
    job = Service.LineClip(project.id, id)
      .then((file) => fetch(media(file)))
      .then((r) => r.arrayBuffer())
      .then((data) => ctx.decodeAudioData(data))
      .then((buffer) => {
        ready.set(id, buffer);
        return buffer;
      })
      .catch((error) => {
        console.warn("line clip", id, error);
        return null;
      });
    this.buffers.set(id, job);
    return job;
  }

  /** Keeps the next few lines decoded ahead of the picture. */
  private prefetch(now: number) {
    let ahead = 0;
    for (const line of this.soloLines) {
      if (line.end <= now) continue;
      this.fetchLine(line.id);
      if (++ahead >= 4) break;
    }
  }

  /**
   * Starts every decoded line that is due within the next seconds, timed
   * against the picture as it stands now. Lines already sounding are left alone.
   */
  private voice() {
    const video = this.video;
    const ctx = this.audio;
    if (!this.solo || !video || !ctx || video.paused || video.seeking) return;
    if (ctx.state === "suspended") ctx.resume();
    const now = video.currentTime;
    const clock = ctx.currentTime;
    for (const line of this.soloLines) {
      if (line.end <= now) continue;
      if (line.start > now + Math.max(4, 4 * this.rate)) break;
      if (this.voices.has(line.id)) continue;
      const buffer = this.ready.get(line.id);
      if (!buffer) continue;
      const offset = Math.max(0, now - line.start);
      if (offset >= buffer.duration) continue;
      const source = ctx.createBufferSource();
      source.buffer = buffer;
      source.playbackRate.value = this.rate;
      source.connect(ctx.destination);
      source.onended = () => {
        if (this.voices.get(line.id) === source) this.voices.delete(line.id);
      };
      source.start(clock + Math.max(0, line.start - now) / this.rate, offset);
      this.voices.set(line.id, source);
    }
  }

  /** Stops all solo sound; voice() restarts it from the picture's time. */
  private silence() {
    for (const source of this.voices.values()) {
      source.onended = null;
      try {
        source.stop();
      } catch {}
    }
    this.voices.clear();
  }

  /**
   * Plays the film from this moment with only one character's lines audible.
   * Call it directly from a click: nothing may be awaited before play().
   */
  playSolo(characterId: string) {
    const video = this.video;
    if (!video || !app.project) return;
    this.segments = [];
    this.soloLines = [];
    for (const line of [...app.project.lines].sort((a, b) => a.start - b.start)) {
      if (line.characterId !== characterId) continue;
      this.soloLines.push({ id: line.id, start: line.start, end: line.end });
      const last = this.segments.at(-1);
      // Close neighbours play as one stretch, without a stutter between them.
      if (last && line.start - last.end < 0.4) last.end = Math.max(last.end, line.end);
      else this.segments.push({ start: line.start, end: line.end });
    }
    if (!this.segments.length) return;

    this.clip.pause();
    this.side.pause();
    this.stopMonitorSound();
    this.silence();
    // Created inside the click, so the browser lets it sound.
    this.audio = this.ensureAudio();
    this.audio.resume();
    // Lines may have been retimed since: decode afresh.
    this.buffers = new Map();
    this.ready = new Map();
    this.stopAt = null;
    this.solo = characterId;
    video.muted = true;

    const next = this.segments.find((s) => video.currentTime < s.end - 0.1) ?? this.segments[0];
    const start = Math.max(next.start, video.currentTime < next.end ? video.currentTime : 0);
    // Granted now, inside the click; jump() plays again after an await.
    video.play().catch(() => {});
    this.jump(start);
  }

  /** Returns to what was audible before. */
  endSolo() {
    if (!this.solo) return;
    this.solo = "";
    this.cancelJump();
    this.silence();
    if (this.video) this.video.muted = this.monitor !== "original";
  }

  private ensureAudio(): AudioContext {
    if (!this.audio) {
      this.audio = new AudioContext();
      this.monitorGain = this.audio.createGain();
      this.monitorGain.connect(this.audio.destination);
    } else if (!this.monitorGain) {
      this.monitorGain = this.audio.createGain();
      this.monitorGain.connect(this.audio.destination);
    }
    return this.audio;
  }

  private startMonitorSound() {
    this.stopMonitorSound();
    const video = this.video;
    if (!video || this.monitor === "original" || this.solo || this.following || video.paused || video.seeking) return;
    if (!this.monitorBuffer) return;
    const ctx = this.ensureAudio();
    if (ctx.state === "suspended") ctx.resume();
    const offset = Math.max(0, video.currentTime);
    if (offset >= this.monitorBuffer.duration) return;
    const source = ctx.createBufferSource();
    source.buffer = this.monitorBuffer;
    source.playbackRate.value = this.rate;
    source.connect(this.monitorGain!);
    source.onended = () => {
      if (this.monitorSource === source) this.monitorSource = null;
    };
    this.monitorStartCtx = ctx.currentTime;
    this.monitorStartVideo = offset;
    source.start(0, offset);
    this.monitorSource = source;
  }

  private stopMonitorSound() {
    if (!this.monitorSource) return;
    const src = this.monitorSource;
    this.monitorSource = null;
    src.onended = null;
    try {
      src.stop();
    } catch {}
  }

  private syncSide(force: boolean) {
    const video = this.video;
    if (!video || this.monitor === "original" || this.solo || this.following) return;
    if (this.monitorBuffer) {
      if (force) {
        if (!video.paused && !video.seeking) this.startMonitorSound();
        return;
      }
      if (!video.paused && !video.seeking && video.readyState >= 3) {
        if (!this.monitorSource) {
          this.startMonitorSound();
        } else if (this.audio) {
          const expected = this.monitorStartVideo + (this.audio.currentTime - this.monitorStartCtx) * this.rate;
          if (Math.abs(video.currentTime - expected) > 0.15) this.startMonitorSound();
        }
      }
      return;
    }
    // Fallback HTMLAudioElement path for very long (>15 min) files: never
    // oscillate playbackRate, only re-seek on large drift.
    const side = this.side;
    if (side.playbackRate !== this.rate) side.playbackRate = this.rate;
    if (force) {
      side.currentTime = video.currentTime;
    } else if (!video.seeking && !side.seeking && side.readyState >= 3) {
      if (Math.abs(side.currentTime - video.currentTime) > 0.35) {
        side.currentTime = video.currentTime;
      }
    }
    if (!video.paused && side.paused) side.play().catch(() => {});
  }

  private waitSideReady(): Promise<void> {
    if (this.side.readyState >= 1) return Promise.resolve();
    return new Promise((done) => {
      const finish = () => {
        clearTimeout(timer);
        done();
      };
      const timer = setTimeout(finish, 2000);
      this.side.addEventListener("loadedmetadata", finish, { once: true });
      this.side.addEventListener("error", finish, { once: true });
    });
  }

  async setMonitor(mode: Monitor) {
    if (!this.video || !app.project) return;
    const seq = ++this.monitorSeq;
    this.endSolo();
    this.side.pause();
    this.stopMonitorSound();
    try {
      if (mode === "original") {
        this.monitorSrc = "";
        this.monitorBuffer = null;
      } else {
        const url =
          mode === "background"
            ? media("background.wav")
            : media(await Service.Preview(app.project.id, this.keepOriginal), Date.now());
        if (seq !== this.monitorSeq) return;
        this.monitorSrc = url;
        if (app.project.duration <= 900) {
          const ctx = this.ensureAudio();
          const data = await fetch(url).then((r) => r.arrayBuffer());
          if (seq !== this.monitorSeq) return;
          this.monitorBuffer = await ctx.decodeAudioData(data);
          if (seq !== this.monitorSeq) return;
          this.side.removeAttribute("src");
        } else {
          this.monitorBuffer = null;
          this.side.src = url;
          this.side.defaultPlaybackRate = this.rate;
          this.side.playbackRate = this.rate;
          this.side.load();
          await this.waitSideReady();
          if (seq !== this.monitorSeq) return;
        }
      }
    } catch (error) {
      notify(errorText(error), true);
      return;
    }
    this.monitor = mode;
    this.video.muted = mode !== "original";
    this.syncSide(true);
  }

  /** Switches to dub preview with original voices kept on untouched lines. */
  async ensureDub() {
    this.keepOriginal = true;
    await this.setMonitor("dub");
  }

  /** Rebuilds the dub preview after takes changed. */
  async refresh() {
    if (this.monitor === "dub") await this.setMonitor("dub");
  }

  /**
   * Call inside a click or key press, before any await. In Low Power Mode WebKit
   * starts video only from a user action; this lets it start later as well.
   */
  unlock() {
    this.ensureAudio().resume().catch(() => {});
    if (this.video?.paused) {
      this.video.play().catch(() => {});
      this.video.pause();
    }
  }

  private exitClipFollow() {
    this.clip.pause();
    if (this.following) this.unfollow();
  }

  toggle() {
    if (!this.video) return;
    this.cancelJump();
    this.exitClipFollow();
    this.stopAt = null;
    if (this.video.paused) {
      this.ensureAudio().resume().catch(() => {});
      this.video.play().catch((e) => notify(errorText(e), true));
    } else {
      this.video.pause();
    }
  }

  seek(time: number) {
    this.exitClipFollow();
    if (this.video) {
      this.video.currentTime = Math.max(0, time);
      this.time = this.video.currentTime;
    }
  }

  async playRange(start: number, end: number | null) {
    if (!this.video) return;
    this.endSolo();
    this.exitClipFollow();
    this.ensureAudio().resume().catch(() => {});
    this.seek(start);
    this.stopAt = end;
    await this.video.play();
  }

  pause() {
    this.cancelJump();
    this.stopAt = null;
    this.video?.pause();
  }

  private load(url: string, at: number | null) {
    this.clipAt = at;
    if (this.clipUrl === url) return;
    this.clip.src = url;
    this.clip.defaultPlaybackRate = this.rate;
    this.clip.playbackRate = this.rate;
    this.clipUrl = url;
    this.clipTime = 0;
  }

  /**
   * Plays a single file from the start. With `at`, the picture plays along
   * silently from that film time.
   */
  playClip(url: string, at: number | null = null) {
    this.pause();
    this.load(url, at);
    this.clip.currentTime = 0;
    this.clip.play().catch((e) => notify(errorText(e), true));
  }

  toggleClip(url: string, at: number | null = null) {
    if (this.clipUrl === url && !this.clip.paused) return this.clip.pause();
    this.pause();
    this.load(url, at);
    this.clip.play().catch((e) => notify(errorText(e), true));
  }

  seekClip(url: string, time: number, at: number | null = null) {
    this.load(url, at);
    this.clip.currentTime = time;
    this.clipTime = time;
  }

  stopClip() {
    this.clip.pause();
  }

  /** Sets playback speed for the video, companion audio, solo voices and clips. */
  setRate(next: number) {
    if (!Number.isFinite(next) || next <= 0) return;
    this.rate = next;
    if (this.video) {
      this.video.defaultPlaybackRate = next;
      this.video.playbackRate = next;
    }
    this.side.defaultPlaybackRate = next;
    this.side.playbackRate = next;
    this.clip.defaultPlaybackRate = next;
    this.clip.playbackRate = next;
    if (this.video && !this.video.paused && !this.video.seeking && !this.following) {
      if (this.solo) {
        this.silence();
        this.voice();
      } else if (this.monitor !== "original" && this.monitorBuffer) {
        this.startMonitorSound();
      }
    }
  }

  /** Steps playback speed down (-1) or up (+1) through PLAYBACK_RATES. */
  stepRate(by: -1 | 1) {
    const idx = PLAYBACK_RATES.findIndex((r) => Math.abs(r - this.rate) < 0.001);
    const current = idx === -1 ? PLAYBACK_RATES.indexOf(1) : idx;
    const next = PLAYBACK_RATES[Math.min(PLAYBACK_RATES.length - 1, Math.max(0, current + by))];
    if (next !== undefined) this.setRate(next);
  }

  /** Silences the picture and its companion track, for recording in silence. */
  mute(silent: boolean) {
    this.side.muted = silent;
    if (this.monitorGain) this.monitorGain.gain.value = silent ? 0 : 1;
    if (this.video) this.video.muted = silent || this.monitor !== "original";
  }
}

export const player = new Player();
