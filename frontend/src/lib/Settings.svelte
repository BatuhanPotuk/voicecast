<script lang="ts">
  // Which of the downloaded models turn speech into text, tell characters apart
  // and split voices that speak at once.
  import { onMount } from "svelte";
  import type { Settings } from "../../bindings/voicecast/internal/studio";
  import Icon from "./Icon.svelte";
  import ModelList from "./ModelList.svelte";
  import { Service, app, apply, errorText, notify } from "./app.svelte";
  import { LANGUAGES, languageLabel, type LocalModel } from "./models";
  import { plural, t } from "./i18n.svelte";
  import { player } from "./player.svelte";

  // project: an analyzed project is open behind this screen.
  let { project, onreanalyze }: { project: boolean; onreanalyze: () => void } = $props();

  let settings = $state<Settings | null>(null);
  let models = $state<LocalModel[]>([]);

  const of = (kind: string) => models.filter((m) => m.kind === kind);
  const fail = (error: unknown) => notify(errorText(error), true);
  const isMac = typeof navigator !== "undefined" && /Mac/i.test(navigator.userAgent);

  async function scan() {
    models = (await Service.LocalModels()) ?? [];
  }

  onMount(() => {
    Service.Settings().then((s) => (settings = s), fail);
    scan().catch(fail);
  });

  const close = () => (app.settingsOpen = false);

  async function save(): Promise<boolean> {
    try {
      await Service.SaveSettings($state.snapshot(settings!));
      return true;
    } catch (error) {
      fail(error);
      return false;
    }
  }

  async function addFolder() {
    try {
      // Keep unsaved choices: the folder is added on top of them.
      if (!(await save())) return;
      const added = await Service.AddModelFolder();
      if (added) {
        settings = await Service.Settings();
        await scan();
        const count = models.filter(
          (m) => m.path === added || m.path.startsWith(added + "/") || m.path.startsWith(added + "\\"),
        ).length;
        notify(t(`${count} ${plural(count, "model", "models", "model")} found.`, `${count} model bulundu.`));
      }
    } catch (error) {
      fail(error);
    }
  }

  async function removeFolder(folder: string) {
    settings!.modelFolders = (settings!.modelFolders ?? []).filter((f) => f !== folder);
    if (await save()) await scan();
  }

  async function reset() {
    const folders = settings!.modelFolders;
    settings = { ...(await Service.DefaultSettings()), modelFolders: folders };
  }

  async function findCharacters() {
    const speakers = settings!.speakers;
    if (!(await save())) return;
    close();
    player.pause();
    player.endSolo();
    const done = await apply(t("Re-separating characters", "Karakterler yeniden ayrılıyor"), () =>
      Service.FindCharacters(app.project!.id, speakers),
    );
    if (done) {
      notify(t(`${done.characters.length} ${plural(done.characters.length, "character", "characters", "karakter")} found.`, `${done.characters.length} karakter bulundu.`));
      player.refresh();
    }
  }

  async function reanalyze() {
    if (!(await save())) return;
    close();
    onreanalyze();
  }
</script>

<svelte:window onkeydown={(e) => e.key === "Escape" && close()} />

<div class="overlay">
  <div class="sheet" role="dialog" aria-modal="true" aria-label={t("Settings", "Ayarlar")}>
    <header class="row">
      <h1 class="grow">{t("Settings", "Ayarlar")}</h1>
      <button class="quiet icon" onclick={close} aria-label={t("Close", "Kapat")}><Icon name="x" size={18} /></button>
    </header>

    {#if settings}
      <div class="body">
        <section>
          <h2 class="row"><Icon name="file-audio" />{t("Speech-to-text model", "Sesten metin çıkarma modeli")}</h2>
          <ModelList name="transcribe" models={of("transcribe")} bind:value={settings.transcribeModel} />
          <div class="fields">
            <label for="s-language">{t("Speech language", "Konuşma dili")}</label>
            <select id="s-language" bind:value={settings.language}>
              {#each LANGUAGES as l (l.id)}
                <option value={l.id}>{languageLabel(l.id)}</option>
              {/each}
            </select>
          </div>
        </section>

        <section>
          <h2 class="row"><Icon name="users-three" />{t("Voice print model", "Ses izi modeli")}</h2>
          <ModelList name="voiceprint" models={of("voiceprint")} bind:value={settings.embeddingModel} />
          <p class="dim">
            {#if settings.pipeline}
              {t(
                "When a diarization pipeline is selected, this model is used for voice similarity and overlap matching.",
                "Ayırma hattı seçiliyken bu model ses benzerliği ve çakışma eşleştirmesinde kullanılır.",
              )}
            {:else}
              {t(
                "Used to separate characters and to compare voice similarity.",
                "Karakterleri ayırmada ve ses benzerliği kıyaslamasında kullanılır.",
              )}
            {/if}
          </p>
          <div class="fields">
            <label for="s-speakers">{t("Number of characters", "Karakter sayısı")}</label>
            <select id="s-speakers" bind:value={settings.speakers}>
              <option value={0}>{t("Detect automatically", "Otomatik bul")}</option>
              {#each Array.from({ length: 12 }, (_, i) => i + 1) as n}
                <option value={n}>{n}</option>
              {/each}
            </select>
            <label for="s-pipeline">{t("Diarization pipeline", "Ayırma hattı")}</label>
            <select id="s-pipeline" bind:value={settings.pipeline} disabled={!of("pipeline").length && !settings.pipeline}>
              <option value="">{t("None, compare voice prints", "Yok, ses izlerini karşılaştır")}</option>
              {#each of("pipeline") as m (m.id)}
                <option value={m.id}>{m.name}</option>
              {/each}
            </select>
          </div>
          {#if !of("pipeline").length && !settings.pipeline}
            <p class="dim">
              {t("You can download", "Ayırma hattı için Hugging Face'ten")}
              <code>pyannote/speaker-diarization-community-1</code>
              {t("from Hugging Face for the diarization pipeline.", "indirebilirsiniz.")}
            </p>
          {/if}
        </section>

        <section>
          <h2 class="row">
            <Icon name="arrows-left-right" />{t("Overlap separation model", "Aynı anda konuşanları ayırma modeli")}
          </h2>
          <ModelList name="separator" models={of("separator")} bind:value={settings.separatorModel} />
        </section>

        <section>
          <h2 class="row"><Icon name="link" />{t("YouTube Data API v3", "YouTube Data API v3")}</h2>
          <div class="fields">
            <label for="s-yt-key">{t("YouTube API key", "YouTube API anahtarı")}</label>
            <input
              id="s-yt-key"
              type="password"
              autocomplete="off"
              spellcheck="false"
              placeholder="AIzaSy..."
              bind:value={settings.youtubeApiKey}
            />
          </div>
          <p class="dim">
            {t(
              "Used to search YouTube and load video titles, channels and thumbnails from Google's YouTube Data API v3.",
              "YouTube'da arama yapmak ve Google YouTube Data API v3 üzerinden başlık, kanal ve kapak bilgilerini almak için kullanılır.",
            )}
          </p>
        </section>

        <section>
          <button onclick={addFolder}><Icon name="folder-simple" />{t("Add model from folder", "Klasörden model ekle")}</button>
          {#each settings.modelFolders ?? [] as folder (folder)}
            <div class="row">
              <span class="grow dim ellipsis" title={folder}>{folder}</span>
              <button class="quiet icon" onclick={() => removeFolder(folder)}
                aria-label={t("Remove folder from list", "Klasörü listeden çıkar")}><Icon name="x" /></button
              >
            </div>
          {/each}
          <p class="dim">
            {t(
              "Models downloaded with Hugging Face are listed automatically. Only add models from sources you trust.",
              "Hugging Face ile indirdikleriniz kendiliğinden listelenir. Yalnız güvendiğiniz kaynaklardan model ekleyin.",
            )}
          </p>
        </section>

        <details>
          <summary><Icon name="sliders-horizontal" />{t("Advanced", "Gelişmiş")}</summary>
          <div class="advanced">
          <div class="fields">
            <label for="s-beam">{t("Beam size", "Metin arama genişliği")}</label>
            <div class="row">
              <input id="s-beam" type="range" min="1" max="10" step="1" bind:value={settings.beamSize} />
              <span class="num value">{settings.beamSize}</span>
            </div>
            <label for="s-device">{t("Device", "Çalışma birimi")}</label>
            <select id="s-device" bind:value={settings.device}>
              <option value="auto">{t("Automatic (fastest)", "Otomatik (en hızlı)")}</option>
              {#if isMac || settings.device === "mps"}
                <option value="mps">Apple GPU (MPS)</option>
              {/if}
              {#if !isMac || settings.device === "cuda"}
                <option value="cuda">NVIDIA GPU (CUDA)</option>
              {/if}
              <option value="cpu">{t("CPU", "İşlemci (CPU)")}</option>
            </select>
          </div>
          <p class="dim">
            {t("Automatic mode picks the fastest device on this machine", "Otomatik mod cihazdaki en hızlı birimi seçer")}
            ({isMac ? "MPS → CPU" : "CUDA → CPU"}); {t("the CPU is used if the device is not supported.", "desteklenmiyorsa CPU kullanılır.")}
          </p>
          <label class="row"><input type="checkbox" bind:checked={settings.vad} />{t("Skip non-speech parts", "Konuşma olmayan yerleri atla")}</label>
          <p class="dim">
            {t(
              "When off, distant and quiet voices are transcribed too. Turn it on if silent parts produce invented text.",
              "Kapalıyken uzak ve kısık sesler de yazıya dökülür. Sessiz yerlerde uydurma metin çıkarsa açın.",
            )}
          </p>
          <div class="fields">
            <label for="s-media-api">{t("Custom download API", "Özel indirme API'si")}</label>
            <input
              id="s-media-api"
              type="url"
              spellcheck="false"
              placeholder={t("Optional (default: built-in yt-dlp)", "İsteğe bağlı (varsayılan: yerel yt-dlp)")}
              bind:value={settings.mediaApiUrl}
            />
            <label for="s-media-key">{t("Download API key", "İndirme API anahtarı")}</label>
            <input
              id="s-media-key"
              type="password"
              autocomplete="off"
              placeholder={t("Optional", "İsteğe bağlı")}
              bind:value={settings.mediaApiKey}
            />
          </div>
          <button onclick={reset}>{t("Reset to defaults", "Varsayılanlara dön")}</button>
          </div>
        </details>
      </div>

      <footer>
        {#if project}
          <div class="row">
            <button class="grow" onclick={reanalyze}><Icon name="waveform" />{t("Analyze from scratch", "Baştan analiz et")}</button>
            <button class="grow" onclick={findCharacters}
              ><Icon name="users-three" />{t("Re-separate characters", "Karakterleri yeniden ayır")}</button
            >
          </div>
          <p class="dim">
            {t(
              "Re-separating keeps the text, the ranges and the recordings; it resets character assignments and names.",
              "Yeniden ayırma metni, aralıkları ve kayıtları korur; karakter atamalarını ve adlarını sıfırlar.",
            )}
          </p>
        {/if}
        <button class="primary" onclick={async () => (await save()) && close()}>{t("Save", "Kaydet")}</button>
      </footer>
    {:else}
      <p class="body dim">{t("Loading settings", "Ayarlar yükleniyor")}</p>
    {/if}
  </div>
</div>

<style>
  .overlay { position: fixed; inset: 0; z-index: 8; display: grid; place-items: center; background: rgba(15, 17, 26, 0.7); }
  .sheet {
    width: min(560px, 94vw);
    max-height: 92vh;
    display: flex;
    flex-direction: column;
    border: 1px solid var(--edge);
    border-radius: 14px;
    background: var(--panel);
  }
  header { padding: 12px 12px 12px 20px; border-bottom: 1px solid var(--edge); }
  h1 { font-size: 17px; }
  .body { overflow-y: auto; padding: 16px 20px; display: flex; flex-direction: column; gap: 22px; min-height: 0; }
  .body > :global(*) { flex-shrink: 0; }
  section, .advanced { display: flex; flex-direction: column; gap: 10px; }
  .advanced { margin-top: 10px; }
  summary { display: flex; align-items: center; gap: 8px; font-weight: 600; list-style: none; cursor: pointer; }
  summary::-webkit-details-marker { display: none; }
  .fields { display: grid; grid-template-columns: 168px minmax(0, 1fr); align-items: center; gap: 8px 12px; }
  .value { width: 52px; flex: none; text-align: right; }
  footer { display: flex; flex-direction: column; gap: 8px; padding: 12px 20px; border-top: 1px solid var(--edge); }
</style>
