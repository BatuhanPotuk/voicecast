<script lang="ts">
  import type { Settings, TranslateKeyStatus } from "../../bindings/voicecast/internal/studio";
  import Icon from "./Icon.svelte";
  import { Service, app, apply, notify } from "./app.svelte";
  import { i18n, plural, t } from "./i18n.svelte";
  import {
    TRANSLATE_LANGUAGES,
    TRANSLATE_PROVIDERS,
    defaultTranslateTarget,
    languageLabel,
    translateProviderLabel,
  } from "./models";

  let root: HTMLElement;
  let open = $state(false);
  let picked = $state<string[]>([]);
  let provider = $state("google");
  let targetLang = $state("tr");
  let savedSettings = $state<Settings | null>(null);
  let keyStatus = $state<TranslateKeyStatus>({ deepl: false, libretranslate: false, openai: false });

  const isLocalUrl = (raw: string | undefined) =>
    /^https?:\/\/(localhost|127\.0\.0\.1|\[::1\])(?::|\/|$)/i.test(raw?.trim() ?? "");

  const characters = $derived(app.project!.characters);
  const chosen = $derived(characters.filter((c) => picked.includes(c.id)).map((c) => c.id));
  const all = $derived(characters.length > 0 && chosen.length === characters.length);
  const count = (id: string) => app.project!.lines.filter((l) => l.characterId === id).length;
  const chosenLineIds = $derived(
    app.project!.lines.filter((l) => chosen.includes(l.characterId)).map((l) => l.id),
  );
  const translatedCount = $derived(
    app.project!.lines.filter((l) => chosen.includes(l.characterId) && !!l.originalText).length,
  );

  const isLocalProvider = $derived.by(() => {
    if (provider === "libretranslate") return isLocalUrl(savedSettings?.translateLibreUrl);
    if (provider === "openai") return isLocalUrl(savedSettings?.translateOpenaiUrl);
    return false;
  });

  const needsApiKey = $derived.by(() => {
    if (provider === "deepl") return !keyStatus.deepl;
    if (provider === "openai") return !keyStatus.openai && !isLocalUrl(savedSettings?.translateOpenaiUrl);
    return false;
  });

  async function toggleOpen() {
    open = !open;
    if (!open) return;
    if (chosen.length === 0) {
      picked = characters.map((c) => c.id);
    }
    try {
      const [s, ks] = await Promise.all([Service.Settings(), Service.TranslateKeyStatus()]);
      savedSettings = s;
      keyStatus = ks;
      provider = s.translateProvider || "google";
      targetLang = defaultTranslateTarget(app.project?.language, i18n.locale, s.translateTarget);
    } catch {
      targetLang = defaultTranslateTarget(app.project?.language, i18n.locale);
    }
  }

  function toggleChar(id: string) {
    picked = picked.includes(id) ? picked.filter((p) => p !== id) : [...picked, id];
  }

  function openSettings() {
    open = false;
    app.settingsOpen = true;
  }

  async function translate() {
    if (chosenLineIds.length === 0) return;
    open = false;
    const id = app.project!.id;
    const ids = all ? [] : chosenLineIds;
    if (savedSettings && (savedSettings.translateProvider !== provider || savedSettings.translateTarget !== targetLang)) {
      const nextSettings = {
        ...$state.snapshot(savedSettings),
        translateProvider: provider,
        translateTarget: targetLang,
      };
      savedSettings = await Service.SaveSettings(nextSettings).catch(() => savedSettings);
    }
    const updated = await apply(
      t("Translating lines", "Replikler çevriliyor"),
      () => Service.TranslateLines(id, ids, targetLang, provider),
      true,
    );
    if (updated) {
      notify(
        t(
          `Translated into ${languageLabel(targetLang)}`,
          `${languageLabel(targetLang)} diline çevrildi`,
        ),
      );
    }
  }

  async function restore() {
    if (translatedCount === 0) return;
    open = false;
    const id = app.project!.id;
    const ids = all ? [] : chosenLineIds;
    const updated = await apply(t("Restoring original text", "Orijinal metin geri yükleniyor"), () =>
      Service.RestoreOriginalLines(id, ids),
    );
    if (updated) notify(t("Original text restored", "Orijinal metin geri yüklendi"));
  }
</script>

<svelte:window
  onclick={(e) => !root.contains(e.target as Node) && (open = false)}
  onkeydown={(e) => e.key === "Escape" && (open = false)}
/>

<div class="translate" bind:this={root}>
  <button onclick={toggleOpen} aria-haspopup="dialog" aria-expanded={open} title={t("Translate dubbing lines automatically", "Dublaj metinlerini otomatik çevir")}>
    <Icon name="translate" />{t("Translate", "Çevir")}
  </button>
  {#if open}
    <div class="pop" role="dialog" aria-label={t("Translate script", "Metni çevir")}>
      <div class="field">
        <label for="tr-target">{t("Target language", "Hedef dil")}</label>
        <select id="tr-target" bind:value={targetLang}>
          {#each TRANSLATE_LANGUAGES as l (l.id)}
            <option value={l.id}>{languageLabel(l.id)}</option>
          {/each}
        </select>
      </div>
      <div class="field">
        <label for="tr-provider">{t("Translation API", "Çeviri API")}</label>
        <select id="tr-provider" bind:value={provider}>
          {#each TRANSLATE_PROVIDERS as p (p.id)}
            <option value={p.id}>{translateProviderLabel(p.id)}</option>
          {/each}
        </select>
      </div>
      {#if needsApiKey}
        <div class="warn-box">
          <span>{t("This provider needs an API key in Settings.", "Bu sağlayıcı için Ayarlar'da API anahtarı gerekiyor.")}</span>
          <button class="quiet small-btn" onclick={openSettings}><Icon name="gear-six" size={14} />{t("Settings", "Ayarlar")}</button>
        </div>
      {/if}
      <label class="row all">
        <input
          type="checkbox"
          checked={all}
          indeterminate={chosen.length > 0 && !all}
          onchange={() => (picked = all ? [] : characters.map((c) => c.id))}
        />
        {t("Select all", "Hepsini seç")}
      </label>
      <ul>
        {#each characters as c (c.id)}
          <li>
            <label class="row" style:--who={c.color}>
              <input type="checkbox" checked={picked.includes(c.id)} onchange={() => toggleChar(c.id)} />
              <span class="swatch"></span>
              <span class="grow ellipsis">{c.name}</span>
              <span class="dim num">{t(`${count(c.id)} ${plural(count(c.id), "line", "lines", "replik")}`, `${count(c.id)} replik`)}</span>
            </label>
          </li>
        {/each}
      </ul>
      <p class="dim hint">
        {#if isLocalProvider}
          {t(
            "Line texts are sent only to your local server when you click Translate. Originals are backed up automatically.",
            "Replik metinleri yalnızca Çevir'e bastığınızda yerel sunucunuza gönderilir. Orijinaller otomatik yedeklenir.",
          )}
        {:else}
          {t(
            "Line texts are sent to the selected external service only when you click Translate. Originals are backed up automatically.",
            "Replik metinleri yalnızca Çevir'e bastığınızda seçili harici servise gönderilir. Orijinaller otomatik yedeklenir.",
          )}
        {/if}
        {#if provider === "google"}
          {" "}{t(
            "The keyless Google endpoint is unofficial and experimental, and may rate-limit.",
            "Anahtarsız Google uç noktası resmi olmayan deneysel bir yoldur ve istek sınırına takılabilir.",
          )}
        {/if}
      </p>
      <button class="primary" disabled={chosenLineIds.length === 0 || needsApiKey} onclick={translate}>
        <Icon name="translate" />{t("Translate", "Çevir")}
      </button>
      {#if translatedCount > 0}
        <button class="quiet" onclick={restore}>
          <Icon name="arrow-counter-clockwise" />{t("Restore original", "Orijinale dön")} ({translatedCount})
        </button>
      {/if}
    </div>
  {/if}
</div>

<style>
  .translate { position: relative; --wails-draggable: no-drag; }
  .pop {
    position: absolute;
    right: 0;
    top: calc(100% + 6px);
    z-index: 9;
    width: 308px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px;
    border: 1px solid var(--edge);
    border-radius: 10px;
    background: var(--raised);
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
  }
  .pop button { --wails-draggable: no-drag; justify-content: center; }
  .field { display: flex; flex-direction: column; gap: 4px; }
  .field label { font-size: 12px; color: var(--dim); }
  .field select { width: 100%; }
  .warn-box {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 6px 8px;
    border: 1px solid var(--lamp);
    border-radius: 8px;
    font-size: 12px;
    color: var(--lamp);
    background: var(--booth);
  }
  .warn-box span { flex: 1; line-height: 1.35; }
  .small-btn { height: 26px; padding: 0 8px; font-size: 12px; color: var(--ink) !important; }
  ul { list-style: none; margin: 0; padding: 6px 0; max-height: 200px; overflow-y: auto; border-block: 1px solid var(--edge); }
  .row { gap: 8px; padding: 4px 2px; cursor: pointer; }
  .all { font-weight: 600; }
  .swatch { width: 8px; height: 8px; border-radius: 50%; background: var(--who); flex: none; }
  .hint { font-size: 11px; line-height: 1.4; }
</style>
