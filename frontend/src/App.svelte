<script lang="ts">
  import { onMount } from "svelte";
  import { Events } from "@wailsio/runtime";
  import Home from "./lib/Home.svelte";
  import Icon from "./lib/Icon.svelte";
  import Install from "./lib/Install.svelte";
  import Overlap from "./lib/Overlap.svelte";
  import RangePick from "./lib/RangePick.svelte";
  import Settings from "./lib/Settings.svelte";
  import Setup from "./lib/Setup.svelte";
  import Studio from "./lib/Studio.svelte";
  import CharacterExport from "./lib/CharacterExport.svelte";
  import DubExport from "./lib/DubExport.svelte";
  import MoveLines from "./lib/MoveLines.svelte";
  import TranslateMenu from "./lib/TranslateMenu.svelte";
  import { Service, app, asProject, character, clock, errorText, exportProject, isArchive, media, notify, run, type Project } from "./lib/app.svelte";
  import { syncLocale, t } from "./lib/i18n.svelte";
  import { player, type Monitor } from "./lib/player.svelte";

  let reanalyzing = $state(false);
  let repicking = $state(false); // "Aralığı değiştir" was pressed
  let exportingRange = $state(false); // keeps RangePick mounted while exporting a range
  let range = $state<{ start: number; end: number } | null>(null); // the part the user confirmed
  let updateDismissed = $state(false);
  let pendingImport = $state<{ path: string; defaultName: string; name: string } | null>(null);
  let editingTitle = $state(false);
  let titleDraft = $state("");
  let overlapShown = $state(false);

  const mb = (bytes: number) => `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  const hasUpdate = $derived(
    !!app.update?.latest &&
      (app.update.state === "available" ||
        app.update.state === "downloading" ||
        app.update.state === "installing" ||
        app.update.state === "ready" ||
        app.update.state === "error"),
  );
  const showUpdateBar = $derived(hasUpdate && !updateDismissed);

  const unanalyzed = $derived(!!app.project && !app.project.analyzed);
  // The picker comes before any analysis, and whenever the user asks for another part.
  const picking = $derived(!!app.project && (repicking || (unanalyzed && !range)) && (!app.busy || exportingRange));
  const inStudio = $derived(!!app.project?.analyzed && !reanalyzing && !picking);
  // The first launch must finish before the app can do anything useful.
  const installing = $derived(
    !!app.setup?.managed && (app.setup.state !== "ready" || app.setup.models === "running"),
  );
  const monitors = $derived<{ id: Monitor; label: string; icon: "film-strip" | "music-notes" | "user-sound" }[]>([
    { id: "original", label: t("Original", "Orijinal"), icon: "film-strip" },
    { id: "background", label: t("Background", "Fon"), icon: "music-notes" },
    { id: "dub", label: t("Dub", "Dublaj"), icon: "user-sound" },
  ]);

  /** The part of the file a project covers; projects from before the picker cover all of it. */
  function partOf(p: Project) {
    const total = p.sourceDuration || p.duration;
    return { start: p.rangeStart ?? 0, end: p.rangeEnd > 0 ? p.rangeEnd : total };
  }

  /** The header names the covered part, unless it is the whole file. */
  function partLabelOf(p: Project | null): string {
    if (!p) return "";
    const part = partOf(p);
    if (part.start <= 0.05 && part.end >= (p.sourceDuration || p.duration) - 0.05) return "";
    return `${clock(part.start)} – ${clock(part.end)}`;
  }

  const partLabel = $derived(partLabelOf(app.project));

  function fileBaseName(path: string): string {
    const file = path.split(/[\\/]/).pop() ?? path;
    return file.replace(/\.[^.]+$/, "") || file;
  }

  async function importFile(path: string, customName = "") {
    const project = await run(t("Preparing file", "Dosya hazırlanıyor"), () => Service.ImportMedia(path));
    if (project) {
      const trimmed = customName.trim();
      const finalProject = trimmed
        ? ((await Service.RenameProject(project.id, trimmed).catch(() => null)) ?? project)
        : project;
      app.moving = "";
      reanalyzing = false;
      repicking = false;
      range = null;
      app.project = asProject(finalProject);
    }
  }

  function confirmPendingImport() {
    if (!pendingImport) return;
    const { path, name } = pendingImport;
    pendingImport = null;
    importFile(path, name);
  }

  function startTitleEdit() {
    if (!app.project) return;
    titleDraft = app.project.name;
    editingTitle = true;
  }

  async function commitTitleEdit() {
    if (!editingTitle || !app.project) return;
    editingTitle = false;
    const next = titleDraft.trim();
    if (!next || next === app.project.name) return;
    try {
      const updated = await Service.RenameProject(app.project.id, next);
      if (updated) app.project = asProject(updated);
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  /** A project zip opens straight into the studio; anything else asks for a project name first. */
  async function openPath(path: string) {
    if (!isArchive(path)) {
      pendingImport = { path, defaultName: fileBaseName(path), name: "" };
      return;
    }
    const project = await run(t("Opening project package", "Proje paketi açılıyor"), () => Service.ImportProject(path));
    if (project) {
      app.moving = "";
      reanalyzing = false;
      repicking = false;
      range = null;
      app.project = asProject(project);
      if (project.notice) notify(project.notice, true);
      else notify(t("Project package opened", "Proje paketi açıldı"));
    }
  }

  function close() {
    app.project = null;
    app.moving = "";
    editingTitle = false;
    reanalyzing = false;
    repicking = false;
    range = null;
  }

  async function downloadRange(start: number, end: number) {
    if (!app.project) return;
    exportingRange = true;
    try {
      const path = await run(
        t("Exporting range", "Aralık dışa aktarılıyor"),
        () => Service.ExportSourceRange(app.project!.id, start, end),
        true,
      );
      if (path) notify(`${t("Saved", "Kaydedildi")}: ${path}`);
    } finally {
      exportingRange = false;
    }
  }

  async function chooseAutoUpdate(mode: "auto" | "notify" | "off") {
    app.askAutoUpdate = false;
    try {
      await Service.SetAutoUpdate(mode);
      if (mode === "auto" || mode === "notify") {
        Service.CheckForUpdate(mode === "auto").catch(() => {});
      }
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  async function installUpdate() {
    updateDismissed = false;
    try {
      await Service.InstallUpdate();
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  async function restartToUpdate() {
    try {
      await Service.RestartToUpdate();
    } catch (error) {
      notify(errorText(error), true);
    }
  }

  onMount(() => {
    // The backend writes its messages in the chosen language.
    syncLocale();
    Service.Status()
      .then((status) => {
        app.mediaBase = status?.mediaBase ?? "";
        app.problems = status?.problems ?? [];
        app.setup = status?.setup ?? null;
      })
      .catch((error) => notify(errorText(error), true));

    const offSetup = Events.On("setup", async (event: any) => {
      const wasReady = app.setup?.state === "ready";
      app.setup = event.data;
      if (event.data?.state === "ready" && !wasReady) {
        // The engine is usable now: refresh what the start screen shows.
        try {
          const status = await Service.Status();
          app.problems = status?.problems ?? [];
          app.mediaBase = status?.mediaBase ?? "";
        } catch {
          // A failed refresh only leaves the old problems in place.
        }
      }
    });

    const offUpdate = Events.On("update", (event: any) => {
      app.update = event.data;
      if (
        event.data?.state === "downloading" ||
        event.data?.state === "installing" ||
        event.data?.state === "ready"
      ) {
        updateDismissed = false;
      }
    });

    Promise.all([Service.Settings(), Service.UpdateStatus()])
      .then(([s, st]) => {
        app.update = st;
        if (!s.autoUpdate) {
          app.askAutoUpdate = true;
        } else if (s.autoUpdate === "auto" || s.autoUpdate === "notify") {
          Service.CheckForUpdate(s.autoUpdate === "auto").catch(() => {});
        }
      })
      .catch(() => {});

    const offProgress = Events.On("progress", (event: any) => {
      if (app.busy) {
        app.busy.label = event.data.stage;
        app.busy.pct = event.data.pct;
      }
    });
    // Dropped files are only accepted on the start screen.
    const offDrop = Events.On("file-dropped", (event: any) => {
      if (!app.project) openPath(event.data);
    });
    return () => {
      offUpdate();
      offSetup();
      offProgress();
      offDrop();
    };
  });

  // Ask once, after the first installation, whether to add the optional
  // overlap detector. The answer is remembered by the backend.
  $effect(() => {
    if (
      !overlapShown &&
      app.setup?.managed &&
      app.setup.state === "ready" &&
      app.setup.models !== "running" &&
      app.setup.overlap === "missing" &&
      !app.setup.overlapAsked &&
      !app.settingsOpen
    ) {
      overlapShown = true;
      app.overlapOpen = true;
    }
  });
</script>

<div class="window">
  <header>
    {#if app.project}
      <button class="quiet" onclick={close}><Icon name="caret-left" />{t("Projects", "Projeler")}</button>
      {#if editingTitle}
        <input
          class="title-input"
          type="text"
          bind:value={titleDraft}
          aria-label={t("Project name", "Proje adı")}
          onblur={commitTitleEdit}
          onkeydown={(e) => {
            if (e.key === "Enter") commitTitleEdit();
            else if (e.key === "Escape") editingTitle = false;
          }}
        />
      {:else}
        <button
          class="quiet title-btn"
          onclick={startTitleEdit}
          title={t("Rename project", "Proje adını değiştir")}
        >
          <span class="title ellipsis">{app.project.name}</span>
          <Icon name="pencil-simple" size={13} />
        </button>
      {/if}
      {#if inStudio && partLabel}
        <span class="dim num range" title={t("Analyzed range", "Analiz edilen aralık")}>{partLabel}</span>
      {/if}
    {:else}
      <span class="title brand"><Icon name="user-sound" size={20} />VoiceCast</span>
    {/if}
    <span class="grow"></span>

    {#if inStudio}
      <div class="segmented" role="group" aria-label={t("Monitoring", "Dinleme")}>
        {#each monitors as m (m.id)}
          <button class:on={player.monitor === m.id} aria-pressed={player.monitor === m.id} onclick={() => player.setMonitor(m.id)}>
            <Icon name={m.icon} />{m.label}
          </button>
        {/each}
      </div>
      <TranslateMenu />
      <CharacterExport kind="text" />
      <CharacterExport kind="audio" />
      <button onclick={() => exportProject(app.project!.id)} title={t("Packs the video, audio, takes and script into one zip file", "Video, ses, kayıtlar ve metinleri tek zip dosyasına paketler")}>
        <Icon name="file-zip" />{t("Pack", "Paketle")}
      </button>
      <DubExport />
    {/if}
    <button class="quiet icon" onclick={() => (app.settingsOpen = true)} title={t("Settings", "Ayarlar")} aria-label={t("Settings", "Ayarlar")}>
      <Icon name="gear-six" size={18} />
    </button>
  </header>

  {#if showUpdateBar && app.update}
    <div
      class="update-bar"
      class:err={app.update.state === "error"}
      class:ready={app.update.state === "ready"}
      role="status"
      aria-live="polite"
    >
      {#if app.update.state === "downloading"}
        <Icon name="circle-notch" size={15} spin />
        <span>{t(`Downloading update (v${app.update.latest}) in the background…`, `Yeni sürüm (v${app.update.latest}) arka planda indiriliyor…`)}</span>
        <div class="update-track">
          <div class="update-fill" style:width="{Math.round(app.update.pct * 100)}%"></div>
        </div>
        <span class="dim num">
          {#if app.update.total > 0}
            {mb(app.update.downloaded)} / {mb(app.update.total)} ·
          {/if}
          {t(`${Math.round(app.update.pct * 100)}%`, `%${Math.round(app.update.pct * 100)}`)}
        </span>
      {:else if app.update.state === "installing"}
        <Icon name="circle-notch" size={15} spin />
        <span class="grow">{t(`Preparing update v${app.update.latest}…`, `Yeni sürüm (v${app.update.latest}) hazırlanıyor…`)}</span>
        <div class="update-track"><div class="update-fill" style:width="100%"></div></div>
      {:else if app.update.state === "ready"}
        <Icon name="check" size={16} />
        <span class="grow">
          {t(
            `Update successful (v${app.update.latest}) — restart the app to apply updates.`,
            `Güncelleme başarılı (v${app.update.latest}) — güncellemeler için uygulamayı yeniden başlatın.`,
          )}
        </span>
        <button class="primary small-btn" onclick={restartToUpdate}>{t("Restart app", "Uygulamayı yeniden başlat")}</button>
        <button class="quiet icon" onclick={() => (updateDismissed = true)} aria-label={t("Dismiss", "Gizle")}><Icon name="x" /></button>
      {:else if app.update.state === "available"}
        <Icon name="arrow-counter-clockwise" size={15} />
        <span class="grow">
          {t("New version available:", "Yeni sürüm mevcut:")} <strong>v{app.update.latest}</strong>
          <span class="dim">({t("current:", "mevcut:")} v{app.update.current})</span>
        </span>
        <button class="primary small-btn" onclick={installUpdate}>{t("Download & update", "İndir ve güncelle")}</button>
        <button class="quiet icon" onclick={() => (updateDismissed = true)} aria-label={t("Dismiss", "Gizle")}><Icon name="x" /></button>
      {:else if app.update.state === "error"}
        <Icon name="warning-circle" size={15} />
        <span class="grow ellipsis">{app.update.message || t("Update could not be completed.", "Güncelleme tamamlanamadı.")}</span>
        <button class="small-btn" onclick={installUpdate}>{t("Retry", "Tekrar dene")}</button>
        <button class="quiet icon" onclick={() => (updateDismissed = true)} aria-label={t("Close", "Kapat")}><Icon name="x" /></button>
      {/if}
    </div>
  {/if}

  {#if !app.project}
    <Home onimport={openPath} />
  {:else if picking}
    <RangePick
      src={media(app.project.preview || app.project.video || (app.project.analyzed ? "audio.wav" : "source.wav"))}
      duration={app.project.sourceDuration || app.project.duration}
      initial={range ?? partOf(app.project)}
      onpick={(start, end) => {
        range = { start, end };
        repicking = false;
      }}
      ondownload={downloadRange}
      oncancel={reanalyzing || app.project.analyzed ? () => (repicking = false) : close}
    />
  {:else if !inStudio}
    <Setup
      range={range}
      onback={() => (repicking = true)}
      oncancel={reanalyzing ? () => (reanalyzing = false) : null}
      ondone={() => (reanalyzing = false)}
    />
  {:else}
    {#key app.project.id}
      <Studio onreanalyze={() => (reanalyzing = true)} />
    {/key}
  {/if}
</div>

{#if app.settingsOpen}
  <Settings project={inStudio} onreanalyze={() => (reanalyzing = true)} />
{/if}

{#if app.overlapOpen}
  <Overlap onclose={() => (app.overlapOpen = false)} />
{/if}

{#if installing}
  <Install />
{/if}

{#if app.moving && character(app.moving)}
  <MoveLines from={character(app.moving)!} onclose={() => (app.moving = "")} />
{/if}

{#if pendingImport}
  <div class="overlay" role="dialog" aria-modal="true" aria-label={t("Project name", "Proje adı")}>
    <form
      class="prompt-card"
      onsubmit={(e) => {
        e.preventDefault();
        confirmPendingImport();
      }}
    >
      <div class="row">
        <Icon name="film-strip" size={20} />
        <strong>{t("Project name", "Proje adı")}</strong>
      </div>
      <p class="dim">
        {t(
          "Give this project a name, or leave it blank to use the file name automatically.",
          "Bu projeye bir isim verin; boş bırakırsanız otomatik olarak dosyanın adı kullanılır.",
        )}
      </p>
      <input
        type="text"
        bind:value={pendingImport.name}
        placeholder={pendingImport.defaultName}
        aria-label={t("Project name", "Proje adı")}
      />
      <div class="prompt-actions">
        <button type="button" class="quiet" onclick={() => (pendingImport = null)}>{t("Cancel", "Vazgeç")}</button>
        <button type="submit" class="primary">{t("Continue", "Devam et")}</button>
      </div>
    </form>
  </div>
{/if}

{#if app.askAutoUpdate && !app.settingsOpen && !installing && !app.overlapOpen}
  <div class="overlay" role="dialog" aria-modal="true" aria-label={t("Automatic updates", "Otomatik güncelleme")}>
    <div class="prompt-card">
      <div class="row">
        <Icon name="arrow-counter-clockwise" size={20} />
        <strong>{t("Enable automatic updates?", "Otomatik güncelleme ister misiniz?")}</strong>
      </div>
      <p class="dim">
        {t(
          "When a new VoiceCast release is published on GitHub Releases, it can download in the background, install the update and restart automatically. You can change this anytime in Settings.",
          "GitHub Releases üzerinde yeni bir sürüm yayınlandığında arka planda indirip uygulamayı güncelleyerek yeniden başlatır. Bu tercihi istediğiniz zaman Ayarlar ekranından değiştirebilirsiniz.",
        )}
      </p>
      <div class="prompt-actions">
        <button class="primary" onclick={() => chooseAutoUpdate("auto")}>{t("Yes, update automatically", "Evet, otomatik güncelle")}</button>
        <button onclick={() => chooseAutoUpdate("notify")}>{t("Only notify me", "Yalnızca bana sor")}</button>
        <button class="quiet" onclick={() => chooseAutoUpdate("off")}>{t("No, turn off", "Hayır, kapat")}</button>
      </div>
    </div>
  </div>
{/if}

{#if app.busy}
  <div class="overlay" role="status" aria-live="polite">
    <div class="busy">
      <div class="row"><Icon name="circle-notch" size={20} spin /><strong>{app.busy.label}</strong></div>
      {#if app.busy.pct > 0}
        <div class="bar"><div style:width="{app.busy.pct * 100}%"></div></div>
      {/if}
      {#if app.busy.cancellable}
        <button onclick={() => Service.Cancel()}>{t("Cancel", "İptal et")}</button>
      {/if}
    </div>
  </div>
{/if}

{#if app.toast}
  <div class="toast" class:error={app.toast.error} role="alert">
    <Icon name={app.toast.error ? "warning-circle" : "check"} size={18} />
    <span class="grow">{app.toast.text}</span>
    <button class="quiet icon" onclick={() => (app.toast = null)} aria-label={t("Close", "Kapat")}><Icon name="x" /></button>
  </div>
{/if}

<style>
  .window { height: 100%; display: flex; flex-direction: column; min-height: 0; }
  header {
    --wails-draggable: drag;
    height: 52px;
    flex: none;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 0 12px 0 86px; /* room for the macOS window buttons */
    border-bottom: 1px solid var(--edge);
  }
  header button, header input, .segmented { --wails-draggable: no-drag; }
  .title { font-weight: 600; font-size: 14px; max-width: 260px; }
  .title-btn { padding: 0 6px; height: 30px; gap: 6px; }
  .title-btn :global(svg) { opacity: 0.45; }
  .title-btn:hover :global(svg) { opacity: 1; }
  .title-input { height: 30px; width: 220px; font-weight: 600; font-size: 14px; }
  .range { font: 600 12px var(--narrow); }
  .brand { display: flex; align-items: center; gap: 8px; }
  .segmented { display: flex; gap: 2px; padding: 3px; border-radius: 10px; background: var(--panel); }
  .segmented button { height: 28px; border: 0; background: transparent; color: var(--dim); }
  .segmented button.on { background: var(--raised); color: var(--ink); }
  .overlay { position: fixed; inset: 0; display: grid; place-items: center; background: rgba(15, 17, 26, 0.7); z-index: 10; }
  .busy { width: 360px; display: flex; flex-direction: column; gap: 14px; padding: 20px; border-radius: 14px; background: var(--raised); }
  .bar { height: 6px; border-radius: 3px; background: var(--booth); overflow: hidden; }
  .bar div { height: 100%; background: var(--lamp); transition: width 0.3s; }
  .toast {
    position: fixed;
    left: 50%;
    bottom: 18px;
    transform: translateX(-50%);
    z-index: 20;
    width: min(620px, 92vw);
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 8px 8px 8px 14px;
    border: 1px solid var(--edge);
    border-radius: 12px;
    background: var(--raised);
    user-select: text;
  }
  .toast.error { border-color: var(--rec); }
  .update-bar {
    flex: none;
    min-height: 36px;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 4px 14px;
    font-size: 13px;
    background: var(--booth);
    border-bottom: 1px solid var(--lamp);
  }
  .update-bar.ready { border-bottom-color: #2fb67c; }
  .update-bar.err { border-bottom-color: var(--rec); }
  .update-track {
    flex: 1;
    max-width: 260px;
    height: 6px;
    border-radius: 3px;
    background: var(--panel);
    overflow: hidden;
  }
  .update-fill {
    height: 100%;
    background: var(--lamp);
    transition: width 0.15s linear;
  }
  .small-btn { height: 26px; padding: 0 10px; font-size: 12px; }
  .prompt-card {
    width: min(440px, 92vw);
    display: flex;
    flex-direction: column;
    gap: 14px;
    padding: 20px;
    border: 1px solid var(--edge);
    border-radius: 14px;
    background: var(--panel);
  }
  .prompt-card p { line-height: 1.45; }
  .prompt-actions { display: flex; flex-wrap: wrap; gap: 8px; justify-content: flex-end; }
</style>
