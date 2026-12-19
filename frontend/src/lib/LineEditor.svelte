<script lang="ts">
  // One line written by hand: when it is spoken, who says it and what.
  import { onMount, untrack } from "svelte";
  import type { Line } from "../../bindings/voicecast/internal/studio";
  import Icon from "./Icon.svelte";
  import { Service, app, apply, clock } from "./app.svelte";
  import { t } from "./i18n.svelte";
  import { player } from "./player.svelte";

  // line.id is empty for a line being added.
  let { line, onclose }: { line: Line; onclose: (selected?: string) => void } = $props();

  // A copy: the fields change only here until saved.
  const initial = untrack(() => ({ ...line }));
  let start = $state(initial.start);
  let end = $state(initial.end);
  let characterId = $state(initial.characterId);
  let text = $state(initial.text);
  let confirming = $state(false);
  let form: HTMLElement;

  onMount(() => form.scrollIntoView({ block: "nearest" }));

  const valid = $derived(end - start >= 0.2);
  const overlapping = $derived(
    app.project!.lines.filter((l) => l.id !== line.id && start < l.end - 0.15 && end > l.start + 0.15),
  );
  const sameVoice = $derived(overlapping.find((l) => l.characterId === characterId));
  const timeFields = $derived([
    { which: "start" as const, label: t("Start", "Başlangıç"), value: start },
    { which: "end" as const, label: t("End", "Bitiş"), value: end },
  ]);

  function format(seconds: number) {
    const hundredths = Math.round(seconds * 100);
    const rest = ((hundredths % 6000) / 100).toFixed(2).padStart(5, "0");
    return `${String(Math.floor(hundredths / 6000)).padStart(2, "0")}:${rest}`;
  }

  /** Accepts "75.5", "1:15.5" and "01:15,50". */
  function parse(value: string): number {
    const parts = value.trim().replace(",", ".").split(":");
    if (parts.length > 3 || parts.some((p) => p === "" || isNaN(Number(p)))) return NaN;
    return parts.reduce((total, p) => total * 60 + Number(p), 0);
  }

  const limit = (seconds: number) => Math.min(app.project!.duration, Math.max(0, seconds));

  function set(which: "start" | "end", seconds: number) {
    if (which === "start") start = limit(seconds);
    else end = limit(seconds);
  }

  function typed(which: "start" | "end", input: HTMLInputElement) {
    const current = which === "start" ? start : end;
    // Untouched text keeps the exact time behind it.
    const value = input.value === format(current) ? current : parse(input.value);
    if (!isNaN(value)) set(which, value);
    input.value = format(which === "start" ? start : end);
  }

  async function save() {
    // Read the boxes themselves: a click does not always send "change" first.
    for (const input of form.querySelectorAll("input")) typed(input.name as "start" | "end", input);
    if (!valid || app.busy) return;
    player.pause();
    player.endSolo();
    const before = new Set(app.project!.lines.map((l) => l.id));
    const project = await apply(t("Saving the line", "Replik kaydediliyor"), () =>
      Service.SaveLine(app.project!.id, {
        id: line.id,
        characterId,
        start,
        end,
        text,
        originalText: line.originalText ?? "",
        takeId: "",
        swapped: false,
      }),
    );
    if (!project) return;
    player.refresh();
    onclose(line.id || project.lines.find((l) => !before.has(l.id))?.id);
  }

  async function remove() {
    if (!confirming) return (confirming = true);
    player.pause();
    player.endSolo();
    const index = app.project!.lines.findIndex((l) => l.id === line.id);
    const project = await apply(t("Deleting the line", "Replik siliniyor"), () => Service.DeleteLine(app.project!.id, line.id));
    if (!project) return;
    player.refresh();
    onclose(project.lines[Math.min(index, project.lines.length - 1)]?.id ?? "");
  }

  function keys(event: KeyboardEvent) {
    const target = event.target as HTMLElement;
    if (event.key === "Escape") {
      event.stopPropagation();
      onclose();
    } else if (event.key === "Enter" && !event.shiftKey && target.tagName !== "BUTTON") {
      event.preventDefault();
      save();
    }
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div class="editor" role="group" aria-label={line.id ? t("Edit line", "Repliği düzelt") : t("New line", "Yeni replik")} bind:this={form} onkeydown={keys}>
  <div class="times">
    {#each timeFields as { which, label, value } (which)}
      <label for="line-{which}">{label}</label>
      <input
        id="line-{which}"
        name={which}
        type="text"
        class="num"
        value={format(value)}
        onchange={(e) => typed(which, e.currentTarget)}
        onkeydown={(e) => {
          const step = e.key === "ArrowUp" ? 0.1 : e.key === "ArrowDown" ? -0.1 : 0;
          if (!step) return;
          e.preventDefault();
          set(which, value + step);
        }}
      />
      <button onclick={() => set(which, player.time)} title={t("Take the moment where the video is paused", "Videonun durduğu anı al")}>
        {t("Take from video", "Videodan al")} ({clock(player.time)})
      </button>
    {/each}
  </div>

  <select bind:value={characterId} aria-label={t("Character", "Karakter")}>
    {#each app.project!.characters as c (c.id)}
      <option value={c.id}>{c.name}</option>
    {/each}
    <option value="">{t("New character", "Yeni karakter")}</option>
  </select>

  <!-- svelte-ignore a11y_autofocus -->
  <textarea rows="2" autofocus bind:value={text} placeholder={t("Line text", "Repliğin metni")} aria-label={t("Line text", "Repliğin metni")}></textarea>
  {#if line.originalText && line.originalText !== text}
    <p class="dim original-ref">{t("Original:", "Orijinal:")} {line.originalText}</p>
  {/if}

  {#if !valid}
    <p class="warn">{t("The end must be at least 0.2 seconds after the start.", "Bitiş, başlangıçtan en az 0,2 saniye sonra olmalı.")}</p>
  {:else if sameVoice}
    <p class="warn">
      {t(`The line at ${clock(sameVoice.start)} is also this character's. If someone else speaks at the same time, pick a different character; only then are the voices separated.`, `${clock(sameVoice.start)} anındaki replik de bu karakterin. Aynı anda başka biri konuşuyorsa farklı karakter seçin; sesler ancak o zaman ayrılır.`)}
    </p>
  {:else if overlapping.length}
    <p class="dim">{t(`At the same time as the line at ${clock(overlapping[0].start)}: the two voices will be split into separate channels.`, `${clock(overlapping[0].start)} anındaki replikle aynı anda: iki ses ayrı kanallara bölünecek.`)}</p>
  {/if}

  <div class="row">
    <button onclick={() => player.playRange(start, end)} disabled={!valid}>
      <Icon name="play-fill" size={11} />{t("Listen to range", "Aralığı dinle")}
    </button>
    <span class="grow"></span>
    {#if line.id}
      <button class="quiet" onclick={remove}><Icon name="trash" />{confirming ? t("Confirm delete", "Silmeyi onayla") : t("Delete", "Sil")}</button>
    {/if}
    <button class="quiet" onclick={() => onclose()}>{t("Cancel", "Vazgeç")}</button>
    <button class="primary" onclick={save} disabled={!valid}>{t("Save", "Kaydet")}</button>
  </div>
</div>

<style>
  .editor {
    display: flex;
    flex-direction: column;
    gap: 8px;
    margin: 8px 0;
    padding: 12px;
    border: 1px solid var(--lamp);
    border-radius: 10px;
    background: var(--panel);
  }
  .times { display: grid; grid-template-columns: auto 96px minmax(0, 1fr); align-items: center; gap: 6px 10px; }
  .times button { justify-self: start; font-size: 12px; }
  textarea { width: 100%; font-size: 15px; }
  .warn { color: var(--lamp); }
  .original-ref { font-size: 12px; line-height: 1.4; user-select: text; }
</style>
