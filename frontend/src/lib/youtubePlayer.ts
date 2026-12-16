// Official YouTube IFrame Player API loader (https://www.youtube.com/iframe_api).

export interface YTPlayer {
  playVideo(): void;
  pauseVideo(): void;
  seekTo(seconds: number, allowSeekAhead?: boolean): void;
  getCurrentTime(): number;
  getDuration(): number;
  getPlayerState(): number;
  setPlaybackRate?: (suggestedRate: number) => void;
  getPlaybackRate?: () => number;
  getAvailablePlaybackRates?: () => number[];
  getVideoData?: () => { video_id?: string; title?: string; author?: string };
  destroy(): void;
}

const YT_ID_RE = /^[A-Za-z0-9_-]{11}$/;

/** Extracts the 11-character YouTube video ID from any standard YouTube URL. */
export function extractYouTubeId(raw: string): string {
  let text = raw.trim();
  if (!text) return "";
  if (!text.includes("://") && /(?:youtube\.com\/|youtu\.be\/)/i.test(text)) {
    text = `https://${text}`;
  }
  try {
    const u = new URL(text);
    const host = u.hostname.toLowerCase().replace(/^www\./, "");
    const parts = u.pathname.replace(/^\/+|\/+$/g, "").split("/");
    let id = "";
    if (host === "youtu.be") {
      id = parts[0] ?? "";
    } else if (["youtube.com", "m.youtube.com", "music.youtube.com", "youtube-nocookie.com"].includes(host)) {
      id = u.searchParams.get("v") ?? "";
      if (!id && parts.length >= 2 && ["shorts", "embed", "live", "v"].includes(parts[0])) {
        id = parts[1];
      }
    }
    return YT_ID_RE.test(id) ? id : "";
  } catch {
    return "";
  }
}

export interface YTPlayerEvent {
  target: YTPlayer;
  data: number;
}

export interface YTPlayerOptions {
  videoId: string;
  width?: string | number;
  height?: string | number;
  playerVars?: Record<string, string | number>;
  events?: {
    onReady?: (event: YTPlayerEvent) => void;
    onStateChange?: (event: YTPlayerEvent) => void;
    onError?: (event: YTPlayerEvent) => void;
  };
}

interface YTNamespace {
  Player: new (element: HTMLElement, options: YTPlayerOptions) => YTPlayer;
  PlayerState?: {
    ENDED: number;
    PLAYING: number;
    PAUSED: number;
    BUFFERING: number;
    CUED: number;
  };
}

declare global {
  interface Window {
    YT?: YTNamespace;
    onYouTubeIframeAPIReady?: () => void;
  }
}

let apiPromise: Promise<YTNamespace> | null = null;

/** Loads the official YouTube IFrame Player API once and resolves with `window.YT`. */
export function loadYouTubeIFrameAPI(): Promise<YTNamespace> {
  if (typeof window === "undefined") {
    return Promise.reject(new Error("YouTube IFrame API requires a browser environment"));
  }
  if (window.YT?.Player) {
    return Promise.resolve(window.YT);
  }
  if (apiPromise) return apiPromise;

  apiPromise = new Promise<YTNamespace>((resolve, reject) => {
    const prevReady = window.onYouTubeIframeAPIReady;
    window.onYouTubeIframeAPIReady = () => {
      prevReady?.();
      if (window.YT?.Player) resolve(window.YT);
      else reject(new Error("YouTube IFrame API failed to initialize"));
    };

    const existing = document.querySelector<HTMLScriptElement>('script[src="https://www.youtube.com/iframe_api"]');
    if (!existing) {
      const script = document.createElement("script");
      script.src = "https://www.youtube.com/iframe_api";
      script.async = true;
      script.onerror = () => {
        apiPromise = null;
        reject(new Error("YouTube IFrame API could not be loaded"));
      };
      document.head.appendChild(script);
    }
  });

  return apiPromise;
}
