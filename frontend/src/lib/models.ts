import { t } from "./i18n.svelte";

export type { LocalModel } from "../../bindings/voicecast/internal/studio";

export function defaultThreshold(modelId: string): number {
  const lower = modelId.toLowerCase();
  if (["wespeaker", "ecapa", "eres2net", "campplus", "speechbrain"].some((m) => lower.includes(m))) {
    return 0.7;
  }
  return 0.8;
}

export const LANGUAGES = [
  { id: "" },
  { id: "tr" },
  { id: "en" },
  { id: "de" },
  { id: "fr" },
  { id: "es" },
  { id: "it" },
  { id: "ja" },
  { id: "ko" },
];

export const TRANSLATE_LANGUAGES = [
  { id: "tr" },
  { id: "en" },
  { id: "de" },
  { id: "fr" },
  { id: "es" },
  { id: "it" },
  { id: "pt" },
  { id: "ru" },
  { id: "ja" },
  { id: "ko" },
  { id: "zh" },
  { id: "ar" },
  { id: "nl" },
  { id: "pl" },
];

export const TRANSLATE_PROVIDERS = [
  { id: "google" },
  { id: "mymemory" },
  { id: "deepl" },
  { id: "libretranslate" },
  { id: "openai" },
] as const;

export type TranslateProvider = (typeof TRANSLATE_PROVIDERS)[number]["id"];

export function translateProviderLabel(id: string): string {
  switch (id) {
    case "google":
      return t("Google Translate (experimental, no key)", "Google Translate (deneysel, anahtarsız)");
    case "mymemory":
      return t("MyMemory (free, no key)", "MyMemory (ücretsiz, anahtarsız)");
    case "deepl":
      return t("DeepL API (API key)", "DeepL API (API anahtarı)");
    case "libretranslate":
      return t("LibreTranslate (self-hosted / URL)", "LibreTranslate (kendi sunucun / URL)");
    case "openai":
      return t("OpenAI / Compatible LLM (dubbing-aware)", "OpenAI / Uyumlu LLM (dublaj uyarlamalı)");
    default:
      return id;
  }
}

export function defaultTranslateTarget(projectLanguage: string | undefined, uiLocale: string, savedTarget?: string): string {
  if (savedTarget) return savedTarget;
  const src = (projectLanguage ?? "").toLowerCase();
  if (uiLocale === "tr" && src !== "tr") return "tr";
  if (src === "tr") return "en";
  return uiLocale === "tr" ? "tr" : "en";
}

/** The display name of a language id; called while rendering so it follows the locale. */
export function languageLabel(id: string): string {
  switch (id) {
    case "tr":
      return t("Turkish", "Türkçe");
    case "en":
      return t("English", "İngilizce");
    case "de":
      return t("German", "Almanca");
    case "fr":
      return t("French", "Fransızca");
    case "es":
      return t("Spanish", "İspanyolca");
    case "it":
      return t("Italian", "İtalyanca");
    case "pt":
      return t("Portuguese", "Portekizce");
    case "ru":
      return t("Russian", "Rusça");
    case "ja":
      return t("Japanese", "Japonca");
    case "ko":
      return t("Korean", "Korece");
    case "zh":
      return t("Chinese", "Çince");
    case "ar":
      return t("Arabic", "Arapça");
    case "nl":
      return t("Dutch", "Felemenkçe");
    case "pl":
      return t("Polish", "Lehçe");
    default:
      return t("Detect automatically", "Otomatik algıla");
  }
}
