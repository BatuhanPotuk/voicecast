<script lang="ts">
  import type { YouTubeVideo } from "../../bindings/voicecast/internal/studio";
  import Icon from "./Icon.svelte";
  import { Service, app, asProject, clock, errorText, notify, run } from "./app.svelte";
  import { LANGUAGES, languageLabel, type LocalModel } from "./models";
  import { t } from "./i18n.svelte";

  let {
    youtube = null,
    range,
    onback,
    oncancel,
    ondone,
  }: {
    youtube?: YouTubeVideo | null;
    range: { start: number; end: number } | null; // the part the picker confirmed
    onback: () => void;
    oncancel: (() => void) | null;
    ondone: () => void;
  } = $props();

  let speakers = $state(0);
  let language = $state("");
  let model = $state("");
  let models = $state<LocalModel[]>([]);

  const total = $derived(app.project ? app.project.sourceDuration || app.project.duration : (youtube?.duration ?? 0));
  const title = $derived(app.project?.name ?? youtube?.title ?? "");
  // A fresh import has no video for the analysis yet, only the copy to pick from.
  const hasVideo = $derived(youtube ? true : !!(app.project?.video || app.project?.preview));
  // The part this run covers: the picker's choice, else what the project already had.
  const part = $derived(
    range ?? {
      start: app.project?.rangeStart ?? 0,
      end: app.project && app.project.rangeEnd > 0 ? app.project.rangeEnd : total,
    },
  );
  const whole = $derived(part.start <= 0.05 && part.end >= total - 0.05);

  const sentence = $derived(
    whole
      ? t(`The whole file (${clock(total)}) is analyzed.`, `Dosyanın tamamı (${clock(total)}) analiz edilir.`)
      : t(
          `The part of the file from ${clock(part.start)} to ${clock(part.end)} (${clock(part.end - part.start)}) is analyzed.`,
          `Dosyanın ${clock(part.start)} – ${clock(part.end)} arası (${clock(part.end - part.start)}) analiz edilir.`,
        ),
  );

  // Start from the project's own installed model when re-analyzing, else saved settings.
  $effect(() => {
    if (app.settingsOpen) return;
    Promise.all([Service.Settings(), Service.LocalModels()]).then(
      ([s, found]) => {
        const available = (found ?? []).filter((m) => m.kind === "transcribe");
        const projectModel = app.project?.models?.transcribe ?? "";
        const chosenModel =
          projectModel && available.some((m) => m.id === projectModel || m.path === projectModel)
            ? projectModel
            : s.transcribeModel;
        const chosenLang = app.project?.analyzed && app.project.language ? app.project.language : s.language;
        [speakers, language, model] = [s.speakers, chosenLang, chosenModel];
        models = available;
      },
      (error) => notify(errorText(error), true),
    );
  });

  async function analyze() {
    const project = await run(
      t("Starting analysis", "Analiz başlıyor"),
      async () => {
        let target = app.project;
        if (!target && youtube) {
          const imported = await Service.ImportURL(youtube.url);
          if (!imported) return null;
          target = asProject(imported);
          app.project = target;
        }
        if (!target) return null;
        return Service.Analyze(target.id, speakers, language, model, part.start, part.end);
      },
      true,
    );
    if (project) {
      app.project = asProject(project);
      ondone();
    }
  }
</script>

<div class="setup">
  <div class="box">
    <Icon name={hasVideo ? "file-video" : "file-audio"} size={34} />
    <h1 class="ellipsis">{title}</h1>
    <p class="dim">
      {sentence}
      {t(
        "The background sound is separated, the speech is transcribed and the characters are found.",
        "Arka plan sesi ayrılır, konuşmalar yazıya dökülür ve karakterler bulunur.",
      )}
    </p>

    <div class="fields">
      <label for="speakers">{t("Number of characters", "Karakter sayısı")}</label>
      <select id="speakers" bind:value={speakers}>
        <option value={0}>{t("Detect automatically", "Otomatik bul")}</option>
        {#each Array.from({ length: 12 }, (_, i) => i + 1) as n}
          <option value={n}>{n}</option>
        {/each}
      </select>

      <label for="language">{t("Speech language", "Konuşma dili")}</label>
      <select id="language" bind:value={language}>
        {#each LANGUAGES as l (l.id)}
          <option value={l.id}>{languageLabel(l.id)}</option>
        {/each}
      </select>

      <label for="model">{t("Transcript model", "Transkript modeli")}</label>
      <select id="model" bind:value={model}>
        {#each models as m (m.id)}
          <option value={m.id}>{m.name}</option>
        {/each}
        {#if model && !models.some((m) => m.id === model)}
          <option value={model}>{model} {t("(will be downloaded)", "(indirilecek)")}</option>
        {/if}
      </select>
    </div>
    <div class="row">
      <button class="quiet" onclick={() => (app.settingsOpen = true)}>
        <Icon name="gear-six" />{t("Model settings", "Model ayarları")}
      </button>
      <button class="quiet" onclick={onback} disabled={!!app.busy}
        ><Icon name="arrows-left-right" />{t("Change range", "Aralığı değiştir")}</button
      >
    </div>

    {#if app.project?.analyzed}
      <p class="warn row">
        <Icon name="warning-circle" />{t(
          "Re-analyzing deletes all recordings and edits in this project.",
          "Yeniden analiz, bu projedeki tüm kayıtları ve düzeltmeleri siler.",
        )}
      </p>
    {/if}

    <div class="row">
      {#if oncancel}<button onclick={oncancel}>{t("Cancel", "Vazgeç")}</button>{/if}
      <button class="primary grow" onclick={analyze}>
        <Icon name="waveform" />{app.project?.analyzed
          ? t("Delete and analyze again", "Sil ve yeniden analiz et")
          : t("Analyze", "Analiz et")}
      </button>
    </div>
    <p class="dim small">
      {t("Models are downloaded on the first analysis; this can take a few minutes.", "İlk analizde modeller indirilir, bu birkaç dakika sürebilir.")}
    </p>
  </div>
</div>

<style>
  .setup { flex: 1; display: grid; place-items: center; padding: 24px; }
  .box { width: 440px; display: flex; flex-direction: column; gap: 14px; }
  h1 { font-size: 24px; }
  .fields { display: grid; grid-template-columns: auto 1fr; align-items: center; gap: 10px 16px; }
  .warn { color: var(--lamp); }
  .small { font-size: 12px; }
</style>
