import { Service, type Character, type Line, type Match, type SetupStatus, type UpdateStatus } from "../../bindings/voicecast/internal/studio";
import type * as bound from "../../bindings/voicecast/internal/studio";
import { t } from "./i18n.svelte";

export { Service, type SetupStatus, type UpdateStatus };

// Go always sends arrays (see store.save), but the generated types allow null.
export type Take = Omit<bound.Take, "matches"> & { matches: Match[] };
export type Project = Omit<bound.Project, "characters" | "lines" | "takes"> & {
  characters: Character[];
  lines: Line[];
  takes: Take[];
};
export const asProject = (project: bound.Project) => project as Project;

export const app = $state({
  project: null as Project | null,
  mediaBase: "",
  settingsOpen: false,
  moving: "", // id of the character whose lines are being moved
  problems: [] as string[],
  busy: null as { label: string; pct: number; cancellable: boolean } | null,
  toast: null as { text: string; error: boolean } | null,
  update: null as UpdateStatus | null,
  askAutoUpdate: false,
  setup: null as SetupStatus | null,
  overlapOpen: false,
});

let toastTimer: ReturnType<typeof setTimeout>;

export function notify(text: string, error = false) {
  app.toast = { text, error };
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (app.toast = null), error ? 9000 : 4000);
}

export function errorText(error: unknown): string {
  const raw = error instanceof Error ? error.message : String(error);
  try {
    return JSON.parse(raw).message ?? raw;
  } catch {
    return raw;
  }
}

/** Runs a backend job behind the progress overlay and reports failures. */
export async function run<T>(label: string, job: () => PromiseLike<T>, cancellable = false): Promise<T | null> {
  if (app.busy) return null;
  app.busy = { label, pct: 0, cancellable };
  try {
    return await job();
  } catch (error) {
    notify(errorText(error), true);
    return null;
  } finally {
    app.busy = null;
  }
}

/** Runs a job that returns the changed project and shows the new state. */
export async function apply(
  label: string,
  job: () => PromiseLike<bound.Project | null>,
  cancellable = false,
): Promise<Project | null> {
  const result = await run(label, job, cancellable);
  if (!result) return null;
  const project = asProject(result);
  app.project = project;
  if (project.notice) notify(project.notice, true);
  return project;
}

/** URL of a file inside the open project. */
export function media(file: string, revision: number | string = 0): string {
  return `${app.mediaBase}/${app.project!.id}/${file}?v=${revision}`;
}

export function character(id: string): Character | undefined {
  return app.project?.characters.find((c) => c.id === id);
}

export function clock(seconds: number): string {
  const s = Math.max(0, seconds);
  const minutes = Math.floor(s / 60);
  const rest = (s % 60).toFixed(1).padStart(4, "0");
  return `${String(minutes).padStart(2, "0")}:${rest}`;
}

/** Packs a project into one zip: video, sound, recordings and script. */
export async function exportProject(id: string) {
  const path = await run(t("Packing project", "Proje paketleniyor"), () => Service.ExportProject(id));
  if (path) notify(`${t("Saved", "Kaydedildi")}: ${path}`);
}

export const isArchive = (path: string) => path.toLowerCase().endsWith(".zip");
