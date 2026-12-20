<script lang="ts">
  // Picks the part of a fresh import that the analysis should cover.
  import { untrack } from "svelte";
  import Icon from "./Icon.svelte";
  import SpeedMenu from "./SpeedMenu.svelte";
  import Waveform from "./Waveform.svelte";
  import { clock } from "./app.svelte";
  import { t } from "./i18n.svelte";
  import { PLAYBACK_RATES } from "./player.svelte";

  let {
    src,
    duration,
    initial,
    onpick,
    oncancel,
  }: {
    src: string; // playable URL of the whole file (mp4/mov or wav)
    duration: number; // length of the whole file, seconds
    initial: { start: number; end: number } | null; // current choice, null = whole file
    onpick: (start: number, end: number) => void;
    oncancel: (() => void) | null;
  } = $props();

  const MIN = 0.3; // the shortest range worth analysing, seconds
  const STEP = 0.05; // the handles snap to this grid

  let el = $state<HTMLVideoElement | null>(null);
  let bar = $state<HTMLDivElement | null>(null);

  let total = $state(untrack(() => Math.max(0, duration)));
  let sized = $state(untrack(() => duration > 0)); // the real length is known
  let start = $state(untrack(() => initial?.start ?? 0));
  let end = $state(untrack(() => initial?.end ?? Math.max(0, duration)));

  let time = $state(0);
  let playing = $state(false);
  let rate = $state(1);
  let listening = $state(false); // "Aralığı dinlet" plays up to `end`, then stops
  let drag = $state<"" | "start" | "end">("");

  let editing = $state<"" | "start" | "end">(""); // field holding raw text right now
  let startText = $state(untrack(() => clock(start)));
  let endText = $state(untrack(() => clock(end)));

  const audio = $derived(/\.wav(?:[?#].*)?$/i.test(src));
  const ready = $derived(total > MIN);
  const span = $derived(Math.max(0, end - start));

  const snap = (seconds: number) => Math.round(seconds / STEP) * STEP;
  const clamp = (value: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, value));
  const percent = (seconds: number) => (total > 0 ? clamp((seconds / total) * 100, 0, 100) : 0);

  /** Keeps the selection inside a file of `found` seconds and at least MIN long. */
  function settle(found: number, whole: boolean) {
    total = found;
    start = whole ? 0 : clamp(snap(start), 0, Math.max(0, found - MIN));
    end = whole ? found : clamp(snap(end), start + MIN, found);
    if (end - start < MIN) {
      end = Math.min(found, Math.max(0, start) + MIN);
      start = Math.max(0, end - MIN);
    }
  }

  if (untrack(() => total) > 0) untrack(() => settle(total, initial === null));

  /** The prop can arrive before the metadata; the file's own length then fills it in. */
  function measure() {
    if (sized) return;
    const found = duration > 0 ? duration : (el?.duration ?? 0);
    if (!Number.isFinite(found) || found <= 0) return;
    sized = true;
    settle(found, initial === null);
  }

  function setStart(value: number) {
    start = clamp(snap(value), 0, Math.max(0, end - MIN));
  }

  function setEnd(value: number) {
    end = clamp(snap(value), Math.min(start + MIN, total), total);
  }

  function play() {
    const video = el;
    if (!video) return;
    void video.play().catch(() => (playing = false));
  }

  function toggle() {
    if (!el) return;
    if (el.paused) play();
    else el.pause();
  }

  function setRate(next: number) {
    if (!Number.isFinite(next) || next <= 0) return;
    rate = next;
    if (el) {
      el.defaultPlaybackRate = next;
      el.playbackRate = next;
    }
  }

  function stepRate(by: -1 | 1) {
    const idx = PLAYBACK_RATES.findIndex((r) => Math.abs(r - rate) < 0.001);
    const current = idx === -1 ? PLAYBACK_RATES.indexOf(1) : idx;
    const next = PLAYBACK_RATES[Math.min(PLAYBACK_RATES.length - 1, Math.max(0, current + by))];
    if (next !== undefined) setRate(next);
  }

  function started() {
    playing = true;
  }

  function stopped() {
    playing = false;
    listening = false;
  }

  function ended() {
    stopped();
    time = total;
  }

  /** Keeps the playhead and the picture in step, and ends a range preview. */
  function progressed() {
    const video = el;
    if (!video) return;
    time = video.currentTime;
    if (listening && time >= end) {
      listening = false;
      video.pause();
    }
  }

  function listenRange() {
    if (!el || !ready) return;
    listening = true;
    el.currentTime = start;
    time = start;
    play();
  }

  function selectAll() {
    start = 0;
    end = total;
  }

  function seekTo(seconds: number) {
    const video = el;
    if (!video || !(total > 0)) return;
    const at = clamp(seconds, 0, Math.max(0, total - 0.02));
    video.currentTime = at;
    time = at;
    listening = false;
  }

  function seekTrack(event: MouseEvent) {
    const box = (event.currentTarget as HTMLElement).getBoundingClientRect();
    seekTo(((event.clientX - box.left) / box.width) * total);
  }

  function grab(event: PointerEvent, which: "start" | "end") {
    event.preventDefault();
    drag = which;
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
  }

  function slide(event: PointerEvent) {
    const box = bar?.getBoundingClientRect();
    if (!drag || !box || !(total > 0)) return;
    const seconds = clamp(((event.clientX - box.left) / box.width) * total, 0, total);
    if (drag === "start") setStart(seconds);
    else setEnd(seconds);
  }

  function drop(event: PointerEvent) {
    if (!drag) return;
    drag = "";
    const handle = event.currentTarget as HTMLElement;
    if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
  }

  function nudge(event: KeyboardEvent, which: "start" | "end") {
    const step = event.shiftKey ? 1 : 0.1;
    const key = event.key;
    const delta = key === "ArrowLeft" || key === "ArrowDown" ? -step : key === "ArrowRight" || key === "ArrowUp" ? step : 0;
    if (!delta) return;
    event.preventDefault();
    if (which === "start") setStart(start + delta);
    else setEnd(end + delta);
  }

  /** Reads "mm:ss.s", "mm:ss", "hh:mm:ss", "75", "75.4" or "01:23,4"; null otherwise. */
  function parseClock(text: string): number | null {
    const trimmed = text.trim().replace(",", ".");
    if (!trimmed) return null;
    const parts = trimmed.split(":");
    if (parts.length > 3) return null;
    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      const ok = i === parts.length - 1 ? /^\d+(?:\.\d+)?$/.test(part) : /^\d+$/.test(part);
      if (!ok) return null;
    }
    return parts.reduce((sum, part) => sum * 60 + Number(part), 0);
  }

  /** Applies a typed time; bad or impossible text falls back to the current value. */
  function commit(which: "start" | "end") {
    const value = parseClock(which === "start" ? startText : endText);
    if (value !== null) {
      if (which === "start" && value <= end - MIN) setStart(value);
      else if (which === "end" && value >= start + MIN && value <= total) setEnd(value);
    }
    editing = ""; // the field shows the value that really won
  }

  function commitKey(event: KeyboardEvent) {
    if (event.key === "Enter") (event.currentTarget as HTMLInputElement).blur();
  }

  function keys(event: KeyboardEvent) {
    const tag = (event.target as HTMLElement | null)?.tagName;
    if (tag && ["INPUT", "TEXTAREA", "SELECT"].includes(tag)) return;
    if (event.metaKey || event.ctrlKey) return;
    if (event.code === "Space") toggle();
    else if (event.code === "KeyI") setStart(time);
    else if (event.code === "KeyO") setEnd(time);
    else if (event.shiftKey && event.code === "Comma") stepRate(-1);
    else if (event.shiftKey && event.code === "Period") stepRate(1);
    else return;
    event.preventDefault();
  }

  // `timeupdate` alone is coarse; a short tick keeps the playhead smooth.
  $effect(() => {
    if (!playing) return;
    const id = setInterval(progressed, 30);
    return () => clearInterval(id);
  });

  $effect(() => {
    if (!el) return;
    void src;
    el.defaultPlaybackRate = rate;
    el.playbackRate = rate;
  });

  // The fields follow the numbers, unless someone is typing in them right now.
  $effect(() => {
    const value = start;
    if (editing === "start") return;
    startText = clock(value);
  });

  $effect(() => {
    const value = end;
    if (editing === "end") return;
    endText = clock(value);
  });
</script>

<svelte:window onkeydown={keys} />

<div class="picker">
  <div class="column">
    <header>
      <h1>{t("Which range will you analyze?", "Hangi aralığı analiz edeceksiniz?")}</h1>
      <p class="dim">
        {t("If you do not choose a range, the whole file is analyzed.", "Aralık seçmezseniz dosyanın tamamı analiz edilir.")}
        {t("File length", "Dosya uzunluğu")} <span class="num">{clock(total)}</span>.
      </p>
    </header>

    <div class="screen" class:audio>
      <!-- svelte-ignore a11y_media_has_caption -->
      <video
        bind:this={el}
        {src}
        playsinline
        preload="auto"
        onplay={started}
        onpause={stopped}
        ontimeupdate={progressed}
        onended={ended}
        onloadedmetadata={measure}
        ondurationchange={measure}
        onclick={toggle}
      ></video>
      {#if audio}
        <div class="wave"><Waveform url={src} height={90} color="#f5b942" /></div>
      {/if}
    </div>

    <div class="row">
      <button class="icon primary" onclick={toggle} aria-label={playing ? t("Pause", "Duraklat") : t("Play", "Oynat")}>
        <Icon name={playing ? "pause-fill" : "play-fill"} />
      </button>
      <button class="quiet" onclick={listenRange} disabled={!ready} title={t("Play the selected range from start to end", "Seçilen aralığı baştan sona dinlet")}>
        <Icon name="headphones" />{t("Listen to range", "Aralığı dinlet")}
      </button>
      <button class="quiet" onclick={selectAll} disabled={!ready}>{t("Select all", "Tümünü seç")}</button>
      <span class="num readout">{clock(time)} / {clock(total)}</span>
      <SpeedMenu value={rate} onchange={setRate} />
    </div>

    <div class="bar" bind:this={bar}>
      <button class="track" onclick={seekTrack} aria-label={t("Seek to another point in the file", "Dosyada başka bir yere git")}></button>
      <div class="picked" aria-hidden="true" style:left="{percent(start)}%" style:width="{percent(span)}%"></div>
      <div class="head" aria-hidden="true" style:left="{percent(time)}%"></div>
      <button
        class="handle"
        style:left="{percent(start)}%"
        role="slider"
        aria-label={t("Start", "Başlangıç")}
        aria-valuemin={0}
        aria-valuemax={total}
        aria-valuenow={start}
        aria-valuetext={clock(start)}
        onpointerdown={(event) => grab(event, "start")}
        onpointermove={slide}
        onpointerup={drop}
        onpointercancel={drop}
        onkeydown={(event) => nudge(event, "start")}
      ></button>
      <button
        class="handle"
        style:left="{percent(end)}%"
        role="slider"
        aria-label={t("End", "Bitiş")}
        aria-valuemin={0}
        aria-valuemax={total}
        aria-valuenow={end}
        aria-valuetext={clock(end)}
        onpointerdown={(event) => grab(event, "end")}
        onpointermove={slide}
        onpointerup={drop}
        onpointercancel={drop}
        onkeydown={(event) => nudge(event, "end")}
      ></button>
    </div>

    <div class="row fields">
      <label for="range-start">{t("Start", "Başlangıç")}</label>
      <input
        id="range-start"
        class="field"
        type="text"
        inputmode="decimal"
        spellcheck="false"
        bind:value={startText}
        onfocus={() => (editing = "start")}
        oninput={() => (editing = "start")}
        onblur={() => commit("start")}
        onkeydown={commitKey}
      />
      <label for="range-end">{t("End", "Bitiş")}</label>
      <input
        id="range-end"
        class="field"
        type="text"
        inputmode="decimal"
        spellcheck="false"
        bind:value={endText}
        onfocus={() => (editing = "end")}
        oninput={() => (editing = "end")}
        onblur={() => commit("end")}
        onkeydown={commitKey}
      />
      <button class="quiet" onclick={() => setStart(time)} disabled={time >= end - MIN}
        >{t("Start = playhead", "Başlangıç = imleç")}</button
      >
      <button class="quiet" onclick={() => setEnd(time)} disabled={time <= start + MIN}
        >{t("End = playhead", "Bitiş = imleç")}</button
      >
    </div>

    <div class="row footer">
      {#if oncancel}
        <button class="quiet" onclick={oncancel}>{t("Cancel", "Vazgeç")}</button>
      {/if}
      <div class="grow"></div>
      <span class="dim num length">{t(`Range of ${clock(span)}`, `${clock(span)} uzunluğunda aralık`)}</span>
      <button onclick={() => onpick(0, total)} disabled={!ready}>{t("Analyze the whole file", "Tüm dosyayı analiz et")}</button>
      <button class="primary" onclick={() => onpick(start, end)} disabled={!ready}>
        <Icon name="waveform" />{t("Analyze this range", "Bu aralığı analiz et")}
      </button>
    </div>
  </div>
</div>

<style>
  .picker { flex: 1; min-height: 0; display: flex; justify-content: center; overflow-y: auto; padding: 20px 24px 28px; }
  .column { width: min(760px, 100%); display: flex; flex-direction: column; gap: 12px; }
  header { display: flex; flex-direction: column; gap: 4px; }
  h1 { font-size: 20px; }

  .screen { position: relative; flex: none; height: clamp(160px, 38vh, 360px); border-radius: 10px; overflow: hidden; background: #000; }
  .screen.audio { height: 120px; min-height: 120px; background: var(--panel); }
  video { width: 100%; height: 100%; display: block; object-fit: contain; }
  .audio video { display: none; }
  .wave { padding: 14px 16px; }

  .readout { margin-left: auto; font: 600 15px var(--narrow); }

  .bar { position: relative; flex: none; height: 46px; }
  button.track {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    padding: 0;
    border: 1px solid var(--edge);
    border-radius: 10px;
    background-color: var(--booth);
    background-image: repeating-linear-gradient(135deg, rgba(255, 255, 255, 0.04) 0 5px, transparent 5px 11px);
    cursor: pointer;
  }
  .picked {
    position: absolute;
    top: 1px;
    bottom: 1px;
    border-left: 2px solid var(--lamp);
    border-right: 2px solid var(--lamp);
    border-radius: 2px;
    background: rgba(245, 185, 66, 0.22);
    box-shadow: inset 0 0 0 1px rgba(245, 185, 66, 0.28);
    pointer-events: none;
  }
  .head { position: absolute; top: 3px; bottom: 3px; width: 2px; border-radius: 1px; background: var(--film); pointer-events: none; }
  .handle {
    position: absolute;
    top: 50%;
    width: 18px;
    height: 18px;
    padding: 0;
    border: 2px solid var(--booth);
    border-radius: 50%;
    background: var(--lamp);
    transform: translate(-50%, -50%);
    cursor: ew-resize;
  }
  .handle:hover:not(:disabled) { border-color: var(--booth); }

  .fields { flex-wrap: wrap; }
  .fields label { color: var(--dim); font-size: 12px; }
  .field { width: 92px; text-align: center; font: 600 14px var(--narrow); }

  .footer { flex-wrap: wrap; gap: 10px; }
  .length { font-size: 12px; }
</style>
