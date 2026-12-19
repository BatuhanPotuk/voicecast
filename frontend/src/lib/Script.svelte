<script lang="ts">
  // The transcript as plain text. Controls appear only on the selected line.
  import type { Line } from "../../bindings/voicecast/internal/studio";
  import Icon from "./Icon.svelte";
  import LineEditor from "./LineEditor.svelte";
  import { Service, app, apply, character, clock, errorText, notify } from "./app.svelte";
  import { i18n, t } from "./i18n.svelte";
  import { defaultTranslateTarget } from "./models";
  import { player } from "./player.svelte";

  // draft: the line open in the editor; its id is empty while it is new.
  let {
    selected,
    onselect,
    draft = $bindable(),
  }: { selected: string; onselect: (id: string) => void; draft: Line | null } = $props();

  let list: HTMLElement;

  $effect(() => {
    list?.querySelector(`[data-line="${selected}"]`)?.scrollIntoView({ block: "nearest" });
  });

  // A new line is edited where it will land.
  const insertAt = $derived.by(() => {
    if (!draft || draft.id) return -1;
    const index = app.project!.lines.findIndex((l) => l.start > draft!.start);
    return index < 0 ? app.project!.lines.length : index;
  });

  function close(id?: string) {
    draft = null;
    if (id !== undefined) onselect(id);
  }

  // Another character speaks during this line, so their voices were separated.
  const simultaneous = (line: Line) =>
    app.project!.lines.some((l) => l.characterId !== line.characterId && l.start < line.end && line.start < l.end);

  async function swap(lineId: string) {
    player.pause();
    player.endSolo();
    await apply(t("Swapping voices", "Sesler yer değiştiriyor"), () => Service.SwapVoices(app.project!.id, lineId));
    player.refresh();
  }

  async function reassign(lineId: string, value: string) {
    await apply(t("Updating character voices", "Karakter sesleri güncelleniyor"), () =>
      Service.SetLineCharacter(app.project!.id, lineId, value === "new" ? "" : value),
    );
    player.refresh();
  }

  const isPlaying = (line: Line) =>
    player.playing && player.time >= line.start - 0.05 && player.time < line.end + 0.05;

  async function playLine(line: Line) {
    if (isPlaying(line)) {
      player.pause();
      return;
    }
    onselect(line.id);
    player.unlock();
    const anyDubbed = app.project?.lines.some((l) => l.takeId) ?? false;
    if (anyDubbed && (player.monitor !== "dub" || !player.keepOriginal)) {
      await player.ensureDub();
    }
    await player.playRange(line.start, line.end).catch((e) => notify(errorText(e), true));
  }

  async function replaceWithFile(lineId: string) {
    try {
      const path = await Service.PickAudio();
      if (!path) return;
      const project = await apply(t("Placing the audio file", "Ses dosyası yerleştiriliyor"), () =>
        Service.AddTakeFromFile(app.project!.id, lineId, "", path, false, "knnvc"),
      );
      if (project) {
        await player.ensureDub();
      }
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  async function translateLine(lineId: string) {
    try {
      const s = await Service.Settings();
      const target = defaultTranslateTarget(app.project?.language, i18n.locale, s.translateTarget);
      await apply(
        t("Translating line", "Replik çevriliyor"),
        () => Service.TranslateLines(app.project!.id, [lineId], target, s.translateProvider || "google"),
        true,
      );
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  async function restoreLine(lineId: string) {
    await apply(t("Restoring original text", "Orijinal metin geri yükleniyor"), () =>
      Service.RestoreOriginalLines(app.project!.id, [lineId]),
    );
  }
</script>

{#snippet editor()}
  {#key draft}
    <LineEditor line={draft!} onclose={close} />
  {/key}
{/snippet}

<div class="script" bind:this={list}>
  {#each app.project!.lines as line, i (line.id)}
    {@const who = character(line.characterId)}
    {@const turn = app.project!.lines[i - 1]?.characterId !== line.characterId}
    {#if insertAt === i}{@render editor()}{/if}
    {#if draft?.id === line.id}
      {@render editor()}
    {:else}
    <div class="line" class:turn class:selected={line.id === selected} data-line={line.id}>
      <button
        class="quiet icon play-line"
        class:active={isPlaying(line)}
        onclick={() => playLine(line)}
        title={isPlaying(line) ? t("Pause", "Duraklat") : t("Listen to this range", "Bu aralığı dinle")}
        aria-label={isPlaying(line) ? t("Pause", "Duraklat") : t("Listen to this range", "Bu aralığı dinle")}
      >
        <Icon name={isPlaying(line) ? "pause-fill" : "play-fill"} size={11} />
      </button>
      <span class="time num">{clock(line.start)}</span>

      <div class="grow">
        {#if turn}
          <strong style:color={who?.color}>{who?.name}</strong>
        {/if}

        <button class="text" onclick={() => onselect(line.id)} ondblclick={() => (draft = { ...line })}>
          {line.text || t("(no text)", "(metin yok)")}
        </button>
        {#if line.originalText && line.originalText !== line.text}
          <span class="original dim">{line.originalText}</span>
        {/if}

        {#if line.id === selected}
          <div class="row tools">
            <button class="quiet" onclick={() => (draft = { ...line })}>
              <Icon name="pencil-simple" />{t("Edit", "Düzelt")}
            </button>
            <button class="quiet" onclick={() => translateLine(line.id)} title={t("Translate this line using the API chosen in Settings", "Bu repliği Ayarlar'da seçili API ile çevir")}>
              <Icon name="translate" />{t("Translate", "Çevir")}
            </button>
            {#if line.originalText}
              <button class="quiet" onclick={() => restoreLine(line.id)} title={t("Restore original untranslated text", "Çeviri öncesi orijinal metne dön")}>
                <Icon name="arrow-counter-clockwise" />{t("Original", "Orijinal")}
              </button>
            {/if}
            <button class="quiet" onclick={() => replaceWithFile(line.id)} title={t("Replace only this line's range with an external audio file", "Sadece bu replik aralığını harici bir ses dosyasıyla değiştir")}>
              <Icon name="upload-simple" />{t("Replace with file", "Dosyayla değiştir")}
            </button>
            {#if simultaneous(line)}
              <button
                class="quiet"
                onclick={() => swap(line.id)}
                title={t("Swaps two simultaneous voices that ended up on the wrong characters", "Aynı anda konuşan iki ses yanlış karakterlere gittiyse yer değiştirir")}
              >
                <Icon name="arrows-left-right" />{t("Swap voices", "Sesleri değiştir")}
              </button>
            {/if}
            <select value={line.characterId} onchange={(e) => reassign(line.id, e.currentTarget.value)} aria-label={t("The line's character", "Repliğin karakteri")}>
              {#each app.project!.characters as c (c.id)}
                <option value={c.id}>{c.name}</option>
              {/each}
              <option value="new">{t("New character", "Yeni karakter")}</option>
            </select>
          </div>
        {/if}
      </div>

      <span class="state" title={line.takeId ? t("Has a dub recording", "Dublaj kaydı var") : undefined}>
        {#if line.takeId}<Icon name="check" />{/if}
      </span>
    </div>
    {/if}
  {/each}
  {#if insertAt === app.project!.lines.length}{@render editor()}{/if}
</div>

<style>
  .script { flex: 1; min-height: 0; overflow-y: auto; padding-right: 4px; }
  .line { display: flex; gap: 8px; padding: 3px 10px 3px 6px; border-radius: 8px; align-items: flex-start; }
  .line.turn { margin-top: 10px; }
  .line.selected { background: var(--panel); }
  .play-line { width: 24px; height: 24px; flex: none; border-radius: 50%; color: var(--dim); margin-top: 1px; }
  .play-line:hover, .play-line.active { color: var(--lamp); background: var(--raised); }
  .time { width: 48px; flex: none; padding-top: 4px; color: var(--dim); font-size: 12px; }
  .line.turn .time { padding-top: 2px; }
  strong { display: block; font-size: 12px; }
  .text {
    display: block;
    width: 100%;
    height: auto;
    padding: 1px 0;
    border: 0;
    border-radius: 0;
    background: none;
    font-size: 15px;
    line-height: 1.55;
    text-align: left;
    white-space: normal;
  }
  .tools { padding: 4px 0 6px; gap: 4px; flex-wrap: wrap; }
  .original { display: block; font-size: 12px; line-height: 1.4; margin-top: 1px; }
  .tools button { height: 26px; padding: 0 8px; font-size: 12px; }
  .tools button:first-child { margin-left: -8px; }
  .tools select { height: 26px; font-size: 12px; margin-left: auto; }
  .state { width: 16px; flex: none; padding-top: 3px; color: #4fd69c; }
</style>
