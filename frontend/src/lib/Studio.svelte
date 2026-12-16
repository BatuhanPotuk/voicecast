<script lang="ts">
  import { onMount, untrack } from "svelte";
  import type { Line } from "../../bindings/voicecast/internal/studio";
  import Booth from "./Booth.svelte";
  import Characters from "./Characters.svelte";
  import Icon from "./Icon.svelte";
  import Script from "./Script.svelte";
  import Waveform from "./Waveform.svelte";
  import { app, character, clock, media } from "./app.svelte";
  import { t } from "./i18n.svelte";
  import { PLAYBACK_RATES, player } from "./player.svelte";

  let { onreanalyze }: { onreanalyze: () => void } = $props();

  let selected = $state(app.project!.lines[0]?.id ?? "");
  let draft = $state.raw<Line | null>(null); // the line open in the editor
  let screen: HTMLVideoElement;
  let booth: Booth;

  const lines = $derived(app.project!.lines);

  onMount(() => {
    player.attach(screen);
    if (app.project?.lines.some((l) => l.takeId)) {
      player.ensureDub();
    }
    return () => player.detach();
  });

  // While the film plays, the selection follows the line being spoken.
  $effect(() => {
    const time = player.time;
    if (!player.playing || draft) return;
    untrack(() => {
      if (player.monitor === "background") return; // recording keeps its line
      const speaking = (l: Line) => time >= l.start && time < l.end;
      // Of two lines spoken at once, the chosen one stays chosen.
      if (lines.some((l) => l.id === selected && speaking(l))) return;
      const current = lines.find(speaking);
      if (current) selected = current.id;
    });
  });

  function select(id: string) {
    selected = id;
    const line = lines.find((l) => l.id === id);
    if (line && !player.playing) player.seek(line.start);
  }

  function step(by: number) {
    const index = lines.findIndex((l) => l.id === selected);
    const next = lines[Math.min(lines.length - 1, Math.max(0, index + by))];
    if (next) select(next.id);
  }

  // A new line starts where the picture stands.
  function addLine() {
    player.pause();
    const duration = app.project!.duration;
    const start = Math.max(0, Math.min(player.time, duration - 0.5));
    const next = lines.find((l) => l.start > start + 0.2);
    const previous = lines.findLast((l) => l.start <= start) ?? lines[0];
    // Someone talking over a line is most likely another person.
    const over = lines.some((l) => start >= l.start && start < l.end);
    draft = {
      id: "",
      characterId: over ? "" : (previous?.characterId ?? ""),
      start,
      end: Math.min(start + 2, duration, next?.start ?? duration),
      text: "",
      takeId: "",
      swapped: false,
    };
  }

  function keys(event: KeyboardEvent) {
    const tag = (event.target as HTMLElement).tagName;
    if (
      ["INPUT", "TEXTAREA", "SELECT"].includes(tag) ||
      event.metaKey ||
      event.ctrlKey ||
      app.busy ||
      app.settingsOpen ||
      app.moving
    )
      return;
    if (event.code === "Space") player.toggle();
    else if (event.code === "KeyR" && !event.repeat) booth.toggleRecord();
    else if (event.code === "Escape") booth.discard();
    else if (event.code === "ArrowUp") step(-1);
    else if (event.code === "ArrowDown") step(1);
    else return;
    event.preventDefault();
  }
</script>

<svelte:window onkeydown={keys} />

<div class="studio">
  <Characters {onreanalyze} />

  <main>
    <div class="screen" class:audio={!app.project!.video}>
      <!-- svelte-ignore a11y_media_has_caption -->
      <video bind:this={screen} src={media(app.project!.video || "audio.wav")} playsinline preload="auto" onclick={() => player.toggle()}></video>
      {#if player.solo}
        <button class="solo" onclick={() => { player.pause(); player.endSolo(); }}>
          <span class="dot" style:background={character(player.solo)?.color}></span>
          {t(`Only ${character(player.solo)?.name} can be heard`, `Yalnız ${character(player.solo)?.name} duyuluyor`)}
          <Icon name="x" />
        </button>
      {/if}
      {#if !app.project!.video}
        <div class="wave"><Waveform url={media("audio.wav")} height={90} color="#f5b942" /></div>
      {/if}
    </div>

    <div class="row transport">
      <button class="icon quiet" onclick={() => step(-1)} aria-label={t("Previous line", "Önceki replik")}><Icon name="skip-back-fill" /></button>
      <button class="icon primary" onclick={() => player.toggle()} aria-label={player.playing ? t("Pause", "Duraklat") : t("Play", "Oynat")}>
        <Icon name={player.playing ? "pause-fill" : "play-fill"} />
      </button>
      <button class="icon quiet" onclick={() => step(1)} aria-label={t("Next line", "Sonraki replik")}><Icon name="skip-forward-fill" /></button>
      <input
        class="grow"
        type="range"
        min="0"
        max={app.project!.duration}
        step="0.01"
        value={player.time}
        oninput={(e) => player.seek(Number(e.currentTarget.value))}
        aria-label={t("Time", "Zaman")}
      />
      <span class="num time">{clock(player.time)} / {clock(app.project!.duration)}</span>
      <select
        class="speed num"
        value={player.rate}
        onchange={(e) => player.setRate(Number(e.currentTarget.value))}
        title={t("Playback speed", "Yürütme hızı")}
        aria-label={t("Playback speed", "Yürütme hızı")}
      >
        {#each PLAYBACK_RATES as r (r)}
          <option value={r}>{r}×</option>
        {/each}
      </select>
      <button onclick={addLine} title={t("Add a line where the video is paused", "Videonun durduğu yere replik ekle")}><Icon name="plus" />{t("Add line", "Replik ekle")}</button>
    </div>

    <Script {selected} onselect={select} bind:draft />
  </main>

  <Booth bind:this={booth} {selected} />
</div>

<style>
  .studio { display: grid; grid-template-columns: 252px minmax(0, 1fr) 400px; min-height: 0; flex: 1; }
  main { display: flex; flex-direction: column; gap: 10px; min-height: 0; padding: 12px; }
  .screen { position: relative; flex: none; height: 38%; min-height: 160px; border-radius: 10px; overflow: hidden; background: #000; }
  .screen.audio { height: 120px; min-height: 120px; background: var(--panel); }
  video { width: 100%; height: 100%; object-fit: contain; display: block; }
  .audio video { display: none; }
  .wave { padding: 14px 16px; }
  .solo { position: absolute; top: 8px; left: 8px; background: rgba(27, 30, 43, 0.9); }
  .dot { width: 10px; height: 10px; border-radius: 50%; }
  .time { font-family: var(--narrow); font-size: 15px; }
  .speed { width: auto; padding: 0 8px; font-weight: 600; }
</style>
