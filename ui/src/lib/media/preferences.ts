const KEY = "teldrive-media-preferences";

type PlaybackPreferences = {
  volume?: number;
  muted?: boolean;
  rate?: number;
  audioLanguage?: string;
  subtitleLanguage?: string | null;
};

export function readPlaybackPreferences(): PlaybackPreferences {
  try {
    const value = JSON.parse(localStorage.getItem(KEY) ?? "{}");
    if (!value || typeof value !== "object") return {};
    return {
      volume:
        typeof value.volume === "number" && value.volume >= 0 && value.volume <= 1
          ? value.volume
          : undefined,
      muted: typeof value.muted === "boolean" ? value.muted : undefined,
      rate:
        typeof value.rate === "number" && value.rate >= 0.1 && value.rate <= 16
          ? value.rate
          : undefined,
      audioLanguage: typeof value.audioLanguage === "string" ? value.audioLanguage : undefined,
      subtitleLanguage:
        value.subtitleLanguage === null || typeof value.subtitleLanguage === "string"
          ? value.subtitleLanguage
          : undefined,
    };
  } catch {
    return {};
  }
}

export function savePlaybackPreferences(patch: PlaybackPreferences) {
  try {
    localStorage.setItem(KEY, JSON.stringify({ ...readPlaybackPreferences(), ...patch }));
  } catch {
    // Playback remains available when browser storage is disabled.
  }
}
