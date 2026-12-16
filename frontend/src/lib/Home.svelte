<script lang="ts">
  import { onMount } from "svelte";
  import type { Summary, YouTubeVideo } from "../../bindings/voicecast/internal/studio";
  import Icon from "./Icon.svelte";
  import { Service, app, asProject, clock, errorText, exportProject, notify, run } from "./app.svelte";
  import { plural, t } from "./i18n.svelte";
  import { extractYouTubeId } from "./youtubePlayer";

  let {
    onimport,
    onimporturl,
    onpreviewyoutube,
  }: {
    onimport: (path: string) => void;
    onimporturl: (url: string) => void;
    onpreviewyoutube: (video: YouTubeVideo) => void;
  } = $props();

  let projects = $state<Summary[]>([]);
  let deleting = $state("");
  let query = $state("");
  let hasApiKey = $state(false);
  let searching = $state(false);
  let results = $state<YouTubeVideo[]>([]);

  const directMediaRe = /^https?:\/\/.+\.(?:mp4|mov|m4v|mkv|avi|webm|wav|mp3|m4a|aac|flac|ogg)(?:[?#].*)?$/i;
  const youtubeUrlRe = /(?:youtube\.com\/|youtu\.be\/)/i;

  const isDirectMedia = $derived(directMediaRe.test(query.trim()));
  const isYouTubeUrl = $derived(youtubeUrlRe.test(query.trim()));

  async function load() {
    try {
      projects = (await Service.ListProjects()) ?? [];
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  async function refreshKeyStatus() {
    try {
      hasApiKey = await Service.HasYouTubeAPIKey();
    } catch {
      hasApiKey = false;
    }
  }

  onMount(() => {
    load();
    refreshKeyStatus();
  });

  // Refresh the API key badge whenever the user closes Settings.
  $effect(() => {
    if (!app.settingsOpen) refreshKeyStatus();
  });

  async function pick() {
    try {
      const path = await Service.PickMedia();
      if (path) onimport(path);
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  function formatDuration(seconds: number): string {
    const total = Math.max(0, Math.round(seconds));
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    if (h > 0) return `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
    return `${m}:${String(s).padStart(2, "0")}`;
  }

  async function submitLinkOrSearch(event: SubmitEvent) {
    event.preventDefault();
    const cleaned = query.trim();
    if (!cleaned || searching || app.busy) return;

    if (directMediaRe.test(cleaned)) {
      onimporturl(cleaned);
      return;
    }

    const ytId = extractYouTubeId(cleaned);
    if (ytId && !hasApiKey) {
      results = [];
      onpreviewyoutube({
        id: ytId,
        title: `YouTube (${ytId})`,
        channel: "",
        thumbnail: "",
        duration: 0,
        url: `https://www.youtube.com/watch?v=${ytId}`,
        publishedAt: "",
      });
      return;
    }

    if (!hasApiKey) {
      notify(
        t(
          "To search YouTube by keyword, add a YouTube Data API v3 key in Settings (or paste a direct YouTube link).",
          "Kelimeyle YouTube araması için Ayarlar'dan YouTube Data API v3 anahtarı ekleyin (veya doğrudan YouTube linki yapıştırın).",
        ),
        true,
      );
      app.settingsOpen = true;
      return;
    }

    searching = true;
    try {
      const found = (await Service.YouTubeLookup(cleaned)) ?? [];
      if (found.length === 0) {
        results = [];
        notify(t("No YouTube videos found", "YouTube videosu bulunamadı"));
      } else if (youtubeUrlRe.test(cleaned) && found.length === 1) {
        results = [];
        onpreviewyoutube(found[0]);
      } else {
        results = found;
      }
    } catch (error) {
      notify(errorText(error), true);
    } finally {
      searching = false;
    }
  }

  async function open(id: string) {
    const project = await run(t("Opening project", "Proje açılıyor"), () => Service.OpenProject(id));
    if (!project) return;
    app.project = asProject(project);
    if (project.notice) notify(project.notice, true);
  }

  async function remove(id: string) {
    deleting = "";
    await run(t("Deleting project", "Proje siliniyor"), () => Service.DeleteProject(id));
    load();
  }
</script>

<div class="home">
  <div class="inner">
    <h1>{t("Which scene will you voice?", "Hangi sahneyi seslendireceksiniz?")}</h1>

    {#each app.problems as problem}
      <p class="problem row"><Icon name="warning-circle" />{problem}</p>
    {/each}

    <form class="url-card" onsubmit={submitLinkOrSearch}>
      <div class="row">
        <Icon name="link" />
        <label class="url-label grow" for="media-url">
          {t("YouTube search or video link", "YouTube araması veya video linki")}
        </label>
        <button
          type="button"
          class="quiet api-btn"
          class:missing={!hasApiKey}
          onclick={() => (app.settingsOpen = true)}
        >
          <Icon name={hasApiKey ? "check" : "gear-six"} size={14} />
          {hasApiKey ? t("API key ready", "API key hazır") : t("Add YouTube API key", "YouTube API key ekle")}
        </button>
      </div>
      <div class="row url-row">
        <input
          id="media-url"
          class="grow url-input"
          type="text"
          spellcheck="false"
          autocomplete="off"
          placeholder={t("Paste a YouTube link or search YouTube...", "YouTube linki yapıştırın veya YouTube'da arayın...")}
          bind:value={query}
        />
        <button type="submit" class="primary open-url" disabled={!query.trim() || searching || !!app.busy}>
          {#if searching}
            <Icon name="circle-notch" spin />{t("Searching", "Aranıyor")}
          {:else if isDirectMedia}
            <Icon name="play-fill" />{t("Open", "Aç")}
          {:else if isYouTubeUrl}
            <Icon name="play-fill" />{t("Open", "Aç")}
          {:else}
            <Icon name="magnifying-glass" />{t("Search", "Ara")}
          {/if}
        </button>
      </div>

      {#if !hasApiKey}
        <p class="dim hint">
          {t(
            "Paste any YouTube link to play directly with YouTube IFrame Player. Add an API key in Settings to also search by keyword.",
            "Herhangi bir YouTube linkini yapıştırıp doğrudan YouTube IFrame oynatıcıda açabilirsiniz. Kelimeyle arama için Ayarlar'dan API anahtarı ekleyebilirsiniz.",
          )}
        </p>
      {/if}

      {#if results.length}
        <div class="yt-head row">
          <span class="dim">{t("YouTube results", "YouTube sonuçları")}</span>
          <span class="grow"></span>
          <button type="button" class="quiet api-btn" onclick={() => (results = [])}>
            <Icon name="x" size={14} />{t("Clear", "Temizle")}
          </button>
        </div>
        <ul class="yt-list">
          {#each results as v (v.id)}
            <li>
              <button type="button" class="yt-item" onclick={() => onpreviewyoutube(v)} disabled={!!app.busy}>
                <div class="thumb">
                  {#if v.thumbnail}
                    <img src={v.thumbnail} alt="" loading="lazy" />
                  {/if}
                  {#if v.duration > 0}
                    <span class="dur num">{formatDuration(v.duration)}</span>
                  {/if}
                </div>
                <div class="yt-meta grow">
                  <strong class="yt-title">{v.title}</strong>
                  <span class="dim ellipsis">{v.channel}</span>
                </div>
                <span class="yt-open"><Icon name="play-fill" size={14} />{t("Open", "Aç")}</span>
              </button>
            </li>
          {/each}
        </ul>
      {/if}
    </form>

    <div class="divider dim"><span>{t("or", "veya")}</span></div>

    <button class="drop" data-file-drop-target onclick={pick}>
      <Icon name="film-strip" size={40} />
      <strong>{t("Drop a video, an audio file or a project zip", "Video, ses dosyası ya da proje zip'i bırakın")}</strong>
      <span class="dim">{t(
        "or click to choose: mp4, mov, mkv, wav, mp3, zip (an exported project)",
        "ya da seçmek için tıklayın: mp4, mov, mkv, wav, mp3, zip (dışa aktarılmış proje)",
      )}</span>
    </button>

    {#if projects.length}
      <h2>{t("Projects", "Projeler")}</h2>
      <ul>
        {#each projects as p (p.id)}
          <li class="row">
            <button class="quiet grow open" onclick={() => open(p.id)}>
              <Icon name={p.hasVideo ? "file-video" : "file-audio"} size={20} />
              <span class="grow ellipsis name">{p.name}</span>
              <span class="dim num"
                >{p.characters ? `${p.characters} ${plural(p.characters, "character", "characters", "karakter")}, ` : ""}{clock(p.duration)}</span
              >
            </button>
            <button
              class="quiet icon"
              onclick={() => exportProject(p.id)}
              title={t("Pack as zip", "Zip olarak paketle")}
              aria-label={t("Pack the project as a zip", "Projeyi zip olarak paketle")}
            >
              <Icon name="file-zip" />
            </button>
            {#if deleting === p.id}
              <button class="danger" onclick={() => remove(p.id)}>{t("Delete with recordings", "Kayıtlarla birlikte sil")}</button>
              <button class="quiet icon" onclick={() => (deleting = "")} aria-label={t("Cancel", "Vazgeç")}><Icon name="x" /></button>
            {:else}
              <button class="quiet icon" onclick={() => (deleting = p.id)} aria-label={t("Delete project", "Projeyi sil")}
                ><Icon name="trash" /></button
              >
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</div>

<style>
  .home { flex: 1; overflow-y: auto; }
  .inner { max-width: 680px; margin: 0 auto; padding: 48px 24px; display: flex; flex-direction: column; gap: 18px; }
  h1 { font: 700 38px/1.1 var(--narrow); }
  .problem { color: var(--lamp); }
  .url-card {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 16px 18px;
    border: 1px solid var(--edge);
    border-radius: 16px;
    background: var(--panel);
  }
  .url-label { font-weight: 600; font-size: 14px; }
  .api-btn { height: 26px; padding: 0 8px; font-size: 12px; }
  .api-btn.missing { color: var(--lamp); }
  .url-row { gap: 10px; }
  .url-input { height: 38px; padding: 0 12px; font-size: 13px; }
  .open-url { height: 38px; padding: 0 16px; }
  .hint { font-size: 12px; }
  .yt-head { font-size: 12px; padding-top: 4px; }
  .yt-list { display: flex; flex-direction: column; gap: 6px; margin: 0; padding: 0; list-style: none; }
  .yt-list li { border: 0; padding: 0; }
  .yt-item {
    width: 100%;
    height: auto;
    padding: 8px;
    gap: 12px;
    justify-content: flex-start;
    text-align: left;
    border: 1px solid var(--edge);
    border-radius: 10px;
    background: var(--booth);
    white-space: normal;
  }
  .yt-item:hover:not(:disabled) { border-color: var(--lamp); background: var(--raised); }
  .thumb {
    position: relative;
    flex: none;
    width: 104px;
    height: 58px;
    border-radius: 6px;
    overflow: hidden;
    background: #000;
  }
  .thumb img { width: 100%; height: 100%; object-fit: cover; display: block; }
  .dur {
    position: absolute;
    right: 4px;
    bottom: 4px;
    padding: 1px 5px;
    border-radius: 4px;
    background: rgba(15, 17, 26, 0.86);
    color: var(--ink);
    font-size: 11px;
    font-weight: 600;
  }
  .yt-meta { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
  .yt-title {
    font-size: 13px;
    line-height: 1.3;
    color: var(--ink);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
  .yt-open {
    flex: none;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 5px 10px;
    border-radius: 7px;
    background: var(--raised);
    color: var(--lamp);
    font-size: 12px;
    font-weight: 600;
  }
  .yt-item:hover:not(:disabled) .yt-open { background: var(--lamp); color: var(--lamp-ink); }
  .divider {
    display: flex;
    align-items: center;
    gap: 12px;
    font-size: 12px;
    text-transform: uppercase;
    letter-spacing: 0.06em;
  }
  .divider::before, .divider::after { content: ""; flex: 1; height: 1px; background: var(--edge); }
  .drop {
    height: 180px;
    flex-direction: column;
    gap: 10px;
    border: 2px dashed var(--edge);
    border-radius: 16px;
    background: var(--panel);
  }
  .drop strong { font-size: 17px; }
  .drop:hover, .drop:global(.file-drop-target-active) { border-color: var(--lamp) !important; color: var(--lamp); }
  ul { margin: 0; padding: 0; list-style: none; }
  li { border-bottom: 1px solid var(--edge); padding: 4px 0; }
  .open { height: 44px; justify-content: flex-start; text-align: left; }
  .name { color: var(--ink); font-size: 14px; }
</style>
