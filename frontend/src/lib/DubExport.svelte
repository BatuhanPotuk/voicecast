<script lang="ts">
  import Icon from "./Icon.svelte";
  import { Service, app, clock, notify, run } from "./app.svelte";
  import { t } from "./i18n.svelte";
  import { player } from "./player.svelte";

  const MIN = 0.1;

  let root: HTMLElement;
  let bar = $state<HTMLDivElement | null>(null);
  let open = $state(false);
  let useRange = $state(false);
  let start = $state(0);
  let end = $state(0);
  let startText = $state("0:00.0");
  let endText = $state("0:00.0");
  let editing = $state<"" | "start" | "end">("");
  let drag = $state<"" | "start" | "end">("");

  const duration = $derived(Math.max(0, app.project?.duration ?? 0));
  const span = $derived(Math.max(0, end - start));
  const validRange = $derived(!useRange || span >= MIN);

  const clamp = (value: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, value));
  const snap = (seconds: number) => Math.round(seconds * 20) / 20;
  const percent = (seconds: number) => (duration > 0 ? clamp((seconds / duration) * 100, 0, 100) : 0);

  function resetRange() {
    start = 0;
    end = duration;
  }

  function toggleOpen() {
    open = !open;
    if (open && (end <= 0 || end > duration || start >= end)) {
      resetRange();
    }
  }

  function setStart(value: number) {
    start = clamp(snap(value), 0, Math.max(0, end - MIN));
  }

  function setEnd(value: number) {
    end = clamp(snap(value), Math.min(start + MIN, duration), duration);
  }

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

  function commit(which: "start" | "end") {
    const value = parseClock(which === "start" ? startText : endText);
    if (value !== null) {
      if (which === "start" && value <= end - MIN) setStart(value);
      else if (which === "end" && value >= start + MIN && value <= duration) setEnd(value);
    }
    editing = "";
  }

  function commitKey(event: KeyboardEvent) {
    if (event.key === "Enter") (event.currentTarget as HTMLInputElement).blur();
  }

  function grab(event: PointerEvent, which: "start" | "end") {
    event.preventDefault();
    drag = which;
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
  }

  function slide(event: PointerEvent) {
    const box = bar?.getBoundingClientRect();
    if (!drag || !box || duration <= 0) return;
    const seconds = clamp(((event.clientX - box.left) / box.width) * duration, 0, duration);
    if (drag === "start") setStart(seconds);
    else setEnd(seconds);
  }

  function drop(event: PointerEvent) {
    if (!drag) return;
    drag = "";
    const handle = event.currentTarget as HTMLElement;
    if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
  }

  function previewRange() {
    if (span < MIN) return;
    player.unlock();
    player.playRange(start, end).catch(() => {});
  }

  $effect(() => {
    const total = duration;
    if (end > total || (total > 0 && end === 0)) {
      start = 0;
      end = total;
    }
  });

  $effect(() => {
    const value = start;
    if (editing !== "start") startText = clock(value);
  });

  $effect(() => {
    const value = end;
    if (editing !== "end") endText = clock(value);
  });

  async function exportDub() {
    if (!validRange) return;
    open = false;
    const from = useRange ? start : 0;
    const to = useRange ? end : 0;
    const path = await run(t("Exporting the dub", "Dublaj dışa aktarılıyor"), () =>
      useRange
        ? Service.ExportDubRange(app.project!.id, player.keepOriginal, from, to)
        : Service.ExportDub(app.project!.id, player.keepOriginal),
    );
    if (path) notify(`${t("Saved", "Kaydedildi")}: ${path}`);
  }
</script>

<svelte:window
  onclick={(e) => !root.contains(e.target as Node) && (open = false)}
  onkeydown={(e) => e.key === "Escape" && (open = false)}
/>

<div class="export" bind:this={root}>
  <button class="primary" onclick={toggleOpen} aria-haspopup="dialog" aria-expanded={open}>
    <Icon name="export" />{t("Export dub", "Dublajı dışa aktar")}
  </button>
  {#if open}
    <div class="pop" role="dialog" aria-label={t("Export dub", "Dublajı dışa aktar")}>
      <label class="row option" title={t("Lines without a take keep the original voice", "Kaydı olmayan repliklerde orijinal ses kalır")}>
        <input type="checkbox" bind:checked={player.keepOriginal} onchange={() => player.refresh()} />
        <span class="grow">{t("Keep original on missing lines", "Eksikte orijinal")}</span>
      </label>
      <p class="dim hint">
        {t("Lines without a take keep the original voice.", "Kaydı olmayan repliklerde orijinal ses kalır.")}
      </p>

      <div class="sep"></div>

      <label class="row option">
        <input type="checkbox" bind:checked={useRange} />
        <span class="grow">{t("Export only a selected range", "Sadece seçili aralığı dışa aktar")}</span>
      </label>

      {#if useRange}
        <div class="range-box">
          <div class="bar" bind:this={bar}>
            <div class="track"></div>
            <div class="picked" style:left="{percent(start)}%" style:width="{percent(span)}%"></div>
            <div class="head" style:left="{percent(player.time)}%"></div>
            <button
              type="button"
              class="handle"
              style:left="{percent(start)}%"
              aria-label={t("Start", "Başlangıç")}
              onpointerdown={(e) => grab(e, "start")}
              onpointermove={slide}
              onpointerup={drop}
              onpointercancel={drop}
            ></button>
            <button
              type="button"
              class="handle"
              style:left="{percent(end)}%"
              aria-label={t("End", "Bitiş")}
              onpointerdown={(e) => grab(e, "end")}
              onpointermove={slide}
              onpointerup={drop}
              onpointercancel={drop}
            ></button>
          </div>

          <div class="grid">
            <label for="export-start">{t("Start", "Başlangıç")}</label>
            <input
              id="export-start"
              class="field num"
              type="text"
              inputmode="decimal"
              spellcheck="false"
              bind:value={startText}
              onfocus={() => (editing = "start")}
              oninput={() => (editing = "start")}
              onblur={() => commit("start")}
              onkeydown={commitKey}
            />
            <button
              type="button"
              class="quiet mini"
              disabled={player.time >= end - MIN}
              onclick={() => setStart(player.time)}
              title={t("Set start to current playhead", "Başlangıcı imleç konumuna ayarla")}
            >
              {t("= playhead", "= imleç")}
            </button>

            <label for="export-end">{t("End", "Bitiş")}</label>
            <input
              id="export-end"
              class="field num"
              type="text"
              inputmode="decimal"
              spellcheck="false"
              bind:value={endText}
              onfocus={() => (editing = "end")}
              oninput={() => (editing = "end")}
              onblur={() => commit("end")}
              onkeydown={commitKey}
            />
            <button
              type="button"
              class="quiet mini"
              disabled={player.time <= start + MIN}
              onclick={() => setEnd(player.time)}
              title={t("Set end to current playhead", "Bitişi imleç konumuna ayarla")}
            >
              {t("= playhead", "= imleç")}
            </button>
          </div>

          <div class="row range-actions">
            <span class="dim num span">{t(`Length: ${clock(span)}`, `Süre: ${clock(span)}`)}</span>
            <button type="button" class="quiet mini" onclick={previewRange} disabled={span < MIN}>
              <Icon name="headphones" size={14} />{t("Listen", "Dinle")}
            </button>
            <button type="button" class="quiet mini" onclick={resetRange}>{t("All", "Tümü")}</button>
          </div>
        </div>
      {/if}

      <button class="primary" onclick={exportDub} disabled={!validRange}>
        <Icon name="export" />{useRange ? t("Export selected range", "Seçili aralığı dışa aktar") : t("Export", "Dışa aktar")}
      </button>
    </div>
  {/if}
</div>

<style>
  .export { position: relative; --wails-draggable: no-drag; }
  .pop {
    position: absolute;
    right: 0;
    top: calc(100% + 6px);
    z-index: 9;
    width: 300px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px;
    border: 1px solid var(--edge);
    border-radius: 10px;
    background: var(--raised);
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
  }
  .pop button { --wails-draggable: no-drag; justify-content: center; }
  .option { gap: 8px; padding: 2px; cursor: pointer; font-weight: 500; }
  .hint { font-size: 12px; line-height: 1.35; }
  .sep { height: 1px; background: var(--edge); margin: 2px 0; }
  .range-box { display: flex; flex-direction: column; gap: 10px; padding: 8px; border-radius: 8px; background: var(--panel); border: 1px solid var(--edge); }
  .bar { position: relative; height: 24px; }
  .track { position: absolute; left: 0; right: 0; top: 8px; height: 8px; border-radius: 4px; background: var(--booth); border: 1px solid var(--edge); }
  .picked { position: absolute; top: 8px; height: 8px; border-radius: 4px; background: rgba(245, 185, 66, 0.45); border-left: 2px solid var(--lamp); border-right: 2px solid var(--lamp); pointer-events: none; }
  .head { position: absolute; top: 4px; bottom: 4px; width: 2px; background: var(--film); pointer-events: none; }
  .handle {
    position: absolute;
    top: 50%;
    width: 14px;
    height: 14px;
    padding: 0;
    border: 2px solid var(--booth);
    border-radius: 50%;
    background: var(--lamp);
    transform: translate(-50%, -50%);
    cursor: ew-resize;
  }
  .grid { display: grid; grid-template-columns: auto 1fr auto; align-items: center; gap: 6px; }
  .grid label { font-size: 12px; color: var(--dim); }
  .field { height: 28px; text-align: center; font: 600 13px var(--narrow); padding: 0 6px; }
  .mini { height: 26px; padding: 0 8px; font-size: 12px; }
  .range-actions { gap: 4px; }
  .span { font-size: 12px; margin-right: auto; }
</style>
