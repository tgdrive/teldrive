/**
 * EmbeddedTracks — coordinates the audio and subtitle tracks stored inside a video file.
 *
 * What is done depends on the file:
 *   - a Matroska/WebM file with several audio tracks, or one whose audio the browser cannot decode,
 *     is played through a RemuxSession so the audio track can be chosen (see remux-session.ts);
 *   - every other file keeps playing natively, exactly as it would without this feature;
 *   - embedded text subtitles are read lazily, only for the track that is selected, and only ahead
 *     of the playhead.
 *
 * This module (and everything it imports, including Mediabunny) is loaded on demand by the
 * embedded-media integration, so a player that does not enable `embeddedTracks` never fetches it.
 */
/* oxlint-disable eslint/no-await-in-loop -- Subtitle reading fills one gap at a time, by design. */

import { audioDetail, languageKey, trackTitle } from "./labels";
import type { MkvTrack } from "./matroska";
import { MatroskaFile, RangeReader } from "./matroska";
import type { AudioMode, AudioTrackInfo, RemuxSession } from "./remux-session";
import type { TextCue } from "./subtitle-text";
import { blockToCue, mergeOverlapping, subtitleFormat } from "./subtitle-text";

export interface AudioChoice {
  id: number;
  label: string;
  /** Codec and channel layout, e.g. "E-AC-3 5.1". */
  detail: string;
  /** Normalized language (see languageKey), when the file names one. */
  language?: string;
  mode: AudioMode;
}

export interface SubtitleChoice {
  /** The id used for the track in the player's subtitle list. */
  id: string;
  number: number;
  label: string;
  /** Normalized language (see languageKey), when the file names one. */
  language?: string;
  /** False for bitmap formats (PGS, VobSub), which are listed but cannot be shown. */
  supported: boolean;
}

export interface TracksSnapshot {
  audio: AudioChoice[];
  activeAudio?: number;
  audioBusy: boolean;
  subtitles: SubtitleChoice[];
  /** Cues of the selected embedded subtitle track that have been read so far. */
  cues: TextCue[];
  activeSubtitle?: number;
  subtitleStatus: "idle" | "loading" | "ready" | "error";
}

export interface PlaybackSource {
  src: string;
  /** Set when the player should not guess the type from the URL. */
  type?: string;
}

export interface EmbeddedTracksOptions {
  url: string;
  /** Locale for language names, e.g. "en". */
  locale: string;
  /** Name for a track the file does not title or tag with a language. */
  trackName: (number: number) => string;
  /** Language (see languageKey) to start with when the file has an audio track in it. */
  preferredAudioLanguage?: string;
  /**
   * Told when loading reaches a stage the viewer would otherwise stare at: `preparing` is the audio
   * being set up for a file whose tracks need it (the first stage, reading the file, is the one
   * loading starts in).
   */
  onStage?: (stage: "preparing") => void;
}

const EMBEDDED_PREFIX = "embedded:";
/** How far ahead of the playhead subtitles are read, in seconds. */
const LOOKAHEAD = 120;
/** A playhead jump bigger than this is a seek, so reading in the old place is abandoned. */
const SEEK_JUMP = 10;
/**
 * Subtitles count as ready once the reading has got this far past the playhead, in seconds. A cue
 * that is on screen now is stored in a cluster that starts before it, so nothing that is shown
 * now can be missing once the next cluster has begun.
 */
const READY_AHEAD = 0;
/**
 * Reading in a new place (a seek, or choosing a track) is done in two steps, so that the first
 * caption does not wait for what is behind the playhead. First forward from just before it,
 * a little way, which is what will be shown next. Then back to `MAX_CUE_SECONDS` before it: a caption that
 * began before the playhead and is still on screen is stored in an earlier cluster, and shows up
 * as soon as that is read (a few seconds later), still with time left on it. Only then the rest of
 * the lookahead. Reading it all back to front took as long as playing that much of the video
 * from a slow server.
 */
const FORWARD_START = 1;
const MAX_CUE_SECONDS = 8;
/** The part ahead that is read before going back: what is about to be shown, in seconds. */
const NEAR_AHEAD = 10;
/** Bytes asked for at once when reading starts somewhere new, so that the first answers are not a round trip apart. */
const FIRST_READ_BYTES = 5 * 1024 * 1024;
const RETRY_AFTER_ERROR_MS = 10_000;

export const subtitleId = (number: number) => `${EMBEDDED_PREFIX}${number}`;

// Audio codecs a <video> plays natively when it demuxes Matroska itself.
const NATIVE_AUDIO = new Set(["A_AAC", "A_OPUS", "A_VORBIS", "A_FLAC", "A_MPEG/L3", "A_MPEG/L2"]);

function playsNatively(codecId: string): boolean {
  if (NATIVE_AUDIO.has(codecId) || codecId.startsWith("A_PCM/")) return true;
  // Dolby codecs depend on the platform: ask the browser instead of assuming.
  const dolby = codecId.startsWith("A_EAC3") ? "ec-3" : codecId.startsWith("A_AC3") ? "ac-3" : "";
  return (
    !!dolby &&
    typeof MediaSource !== "undefined" &&
    MediaSource.isTypeSupported(`audio/mp4; codecs="${dolby}"`)
  );
}

interface TrackCues {
  raw: TextCue[];
  seen: Set<string>;
  /** Time ranges that have been read completely, sorted and non-overlapping. */
  covered: [number, number][];
  /** Places where reading backwards was tried, so that a gap that cannot be closed is not retried. */
  backTried: Set<number>;
}

function addCovered(ranges: [number, number][], from: number, to: number): void {
  ranges.push([from, to]);
  ranges.sort((a, b) => a[0] - b[0]);
  const merged: [number, number][] = [];
  for (const range of ranges) {
    const last = merged[merged.length - 1];
    if (last && range[0] <= last[1]) last[1] = Math.max(last[1], range[1]);
    else merged.push([range[0], range[1]]);
  }
  ranges.length = 0;
  ranges.push(...merged);
}

/** The first part of [from, to] that is not covered, if any. */
function firstGap(ranges: [number, number][], from: number, to: number): number | undefined {
  let at = from;
  for (const [start, end] of ranges) {
    if (end <= at) continue;
    if (start > at) break;
    at = end;
  }
  return at < to ? at : undefined;
}

/** Where the first covered range after `at` begins, or infinity. */
function nextCoveredStart(ranges: [number, number][], at: number): number {
  for (const [start] of ranges) if (start > at) return start;
  return Number.POSITIVE_INFINITY;
}

export class EmbeddedTracks {
  private snapshot: TracksSnapshot = {
    audio: [],
    audioBusy: false,
    subtitles: [],
    cues: [],
    subtitleStatus: "idle",
  };
  private listeners = new Set<() => void>();
  private disposed = false;

  private mkv?: MatroskaFile;
  private session?: RemuxSession;
  private fallbackListeners = new Set<(source: PlaybackSource) => void>();
  private subtitleTracks = new Map<number, MkvTrack>();
  private cues = new Map<number, TrackCues>();
  private playhead = 0;
  private fillAbort?: AbortController;
  private pumping = false;
  private publishTimer?: ReturnType<typeof setTimeout>;
  private retryAt = 0;
  private video?: HTMLVideoElement;
  private resumeAt?: number;

  constructor(private readonly options: EmbeddedTracksOptions) {}

  // ── State ─────────────────────────────────────────────────

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (): TracksSnapshot => this.snapshot;

  private update(patch: Partial<TracksSnapshot>): void {
    if (this.disposed) return;
    this.snapshot = { ...this.snapshot, ...patch };
    for (const listener of this.listeners) listener();
  }

  /** Called when remuxed playback fails and the player should use the file directly. */
  onFallback(listener: (source: PlaybackSource) => void): () => void {
    this.fallbackListeners.add(listener);
    return () => {
      this.fallbackListeners.delete(listener);
    };
  }

  // ── Loading ───────────────────────────────────────────────

  /**
   * Looks inside the file and decides how to play it. Never rejects: a file that cannot be
   * inspected is simply played as it always was.
   */
  async load(signal: AbortSignal): Promise<PlaybackSource> {
    const { url, locale, trackName } = this.options;
    const direct: PlaybackSource = { src: url };
    let mkv: MatroskaFile;
    try {
      mkv = await MatroskaFile.open(new RangeReader(url, { signal }));
    } catch {
      return direct;
    }
    if (signal.aborted || this.disposed) return direct;
    this.mkv = mkv;

    const subtitles: SubtitleChoice[] = [];
    let index = 0;
    for (const track of mkv.info.tracks) {
      if (track.type !== "subtitle") continue;
      this.subtitleTracks.set(track.number, track);
      subtitles.push({
        id: subtitleId(track.number),
        number: track.number,
        label: trackTitle(track, index++, locale, trackName),
        language: languageKey(track.language),
        supported: subtitleFormat(track) !== undefined,
      });
    }
    this.update({ subtitles });
    // Choosing a subtitle starts at the cue index (it says where in the file a time is), which
    // sits at the end of the file and, on a slow server, would otherwise be waited for then.
    if (subtitles.some((subtitle) => subtitle.supported)) void mkv.loadCues();

    const audio = mkv.info.tracks.filter((track) => track.type === "audio");
    const needsRemux =
      audio.length >= 2 || (audio.length === 1 && !playsNatively(audio[0].codecId));
    if (!needsRemux) return direct;
    this.options.onStage?.("preparing");
    return (await this.startRemux(signal)) ?? direct;
  }

  private async startRemux(signal: AbortSignal): Promise<PlaybackSource | undefined> {
    try {
      const { RemuxSession } = await import("./remux-session");
      if (!RemuxSession.isSupported()) return undefined;
      const preferred = this.options.preferredAudioLanguage;
      // Audio tracks the file marks as disabled are still there to be chosen.
      const enabledFlagOffsets = (this.mkv?.info.tracks ?? [])
        .filter((track) => track.type === "audio" && track.disabledFlagOffset !== undefined)
        .map((track) => track.disabledFlagOffset!);
      const session = await RemuxSession.open(this.options.url, {
        signal,
        enabledFlagOffsets,
        // Start on the language the viewer chose last time, if this file has it.
        pickAudio: (tracks) =>
          preferred
            ? tracks.find(
                (track) =>
                  track.mode !== "unsupported" && languageKey(track.language) === preferred,
              )?.id
            : undefined,
      });
      if (signal.aborted || this.disposed) {
        session.dispose();
        return undefined;
      }
      const playable = session.audioTracks.filter((track) => track.mode !== "unsupported");
      if (playable.length === 0) {
        session.dispose();
        return undefined;
      }
      this.session = session;
      session.onError((error) => {
        console.warn("[teldrive] falling back to direct playback:", error);
        this.fallBack();
      });
      session.onAudioChange((id) => this.update({ activeAudio: id }));
      const choices = session.audioTracks.map((track, index) => this.audioChoice(track, index));
      this.update({ audio: choices, activeAudio: session.activeAudio });
      return { src: session.objectUrl, type: "video/mp4" };
    } catch (error) {
      console.warn("[teldrive] audio track selection is unavailable for this file:", error);
      return undefined;
    }
  }

  private audioChoice(track: AudioTrackInfo, index: number): AudioChoice {
    const { locale, trackName } = this.options;
    return {
      id: track.id,
      label: trackTitle(track, index, locale, trackName),
      detail: audioDetail(track.codec, track.channels),
      language: languageKey(track.language),
      mode: track.mode,
    };
  }

  private fallBack(): void {
    if (this.disposed || !this.session) return;
    this.resumeAt = this.video?.currentTime || undefined;
    this.session.dispose();
    this.session = undefined;
    this.update({ audio: [], activeAudio: undefined, audioBusy: false });
    for (const listener of this.fallbackListeners) listener({ src: this.options.url });
  }

  /** Connects the player's <video> element to the remuxed playback, if there is one. */
  attachVideo(video: HTMLVideoElement | null): void {
    this.video = video ?? undefined;
    if (video) this.session?.attach(video);
  }

  /** Where playback should continue after falling back to the plain file; once only. */
  takeResumeTime(): number | undefined {
    const time = this.resumeAt;
    this.resumeAt = undefined;
    return time;
  }

  // ── Audio ─────────────────────────────────────────────────

  async selectAudio(id: number): Promise<boolean> {
    const session = this.session;
    if (!session || this.snapshot.audioBusy || id === this.snapshot.activeAudio) return true;
    const track = session.audioTracks.find((candidate) => candidate.id === id);
    if (!track || track.mode === "unsupported") return false;
    this.update({ audioBusy: true });
    try {
      await session.selectAudio(id);
      this.update({ activeAudio: id });
      return true;
    } catch (error) {
      console.warn("[teldrive] could not switch audio track:", error);
      return false;
    } finally {
      this.update({ audioBusy: false });
    }
  }

  // ── Subtitles ─────────────────────────────────────────────

  /** Starts (or stops, with undefined) reading an embedded subtitle track. */
  selectSubtitle(number: number | undefined): void {
    if (number === this.snapshot.activeSubtitle) return;
    this.fillAbort?.abort();
    const track = number === undefined ? undefined : this.subtitleTracks.get(number);
    const supported = track && subtitleFormat(track);
    if (number !== undefined && !supported) {
      this.update({ activeSubtitle: undefined, cues: [], subtitleStatus: "idle" });
      return;
    }
    this.update({
      activeSubtitle: number,
      cues: number === undefined ? [] : this.merged(number),
      subtitleStatus: number === undefined ? "idle" : "loading",
    });
    if (number !== undefined) {
      this.retryAt = 0;
      void this.pump();
    }
  }

  /** The player reports its position; reading continues ahead of it. */
  setPlayhead(time: number): void {
    const jumped = Math.abs(time - this.playhead) > SEEK_JUMP;
    this.playhead = time;
    if (this.snapshot.activeSubtitle === undefined) return;
    if (jumped) this.fillAbort?.abort();
    if (!this.pumping && Date.now() >= this.retryAt) void this.pump();
  }

  private merged(number: number): TextCue[] {
    return mergeOverlapping(this.cues.get(number)?.raw ?? []);
  }

  /** Only while a track is selected, and never over an error. */
  private setStatus(status: "loading" | "ready"): void {
    const current = this.snapshot;
    if (current.activeSubtitle === undefined || current.subtitleStatus === "error") return;
    if (current.subtitleStatus !== status) this.update({ subtitleStatus: status });
  }

  private publish(): void {
    if (this.publishTimer) return;
    this.publishTimer = setTimeout(() => {
      this.publishTimer = undefined;
      const number = this.snapshot.activeSubtitle;
      if (number !== undefined) this.update({ cues: this.merged(number) });
    }, 250);
  }

  private async pump(): Promise<void> {
    if (this.pumping || !this.mkv) return;
    this.pumping = true;
    try {
      for (;;) {
        const number = this.snapshot.activeSubtitle;
        if (number === undefined || this.disposed) break;
        const stored = this.cues.get(number) ?? {
          raw: [],
          seen: new Set<string>(),
          covered: [],
          backTried: new Set<number>(),
        };
        this.cues.set(number, stored);
        const forwardFrom = Math.max(0, this.playhead - FORWARD_START);
        // 1. What is about to be shown. Reading what is on screen is "loading"; topping up is not.
        const near = firstGap(stored.covered, forwardFrom, this.playhead + NEAR_AHEAD);
        if (near !== undefined) {
          if (near <= this.playhead + READY_AHEAD) this.setStatus("loading");
          // If this is abandoned for a seek or a new selection, the loop looks again.
          await this.fill(number, stored, near, { until: this.playhead + NEAR_AHEAD });
          continue;
        }
        // 2. The captions that began just before the playhead and are still on screen.
        const backGap = firstGap(
          stored.covered,
          Math.max(0, this.playhead - MAX_CUE_SECONDS),
          forwardFrom,
        );
        if (backGap !== undefined && !stored.backTried.has(Math.floor(backGap))) {
          stored.backTried.add(Math.floor(backGap));
          const end = nextCoveredStart(stored.covered, backGap);
          await this.fill(number, stored, backGap, { until: end, quiet: true, stopBefore: true });
          continue;
        }
        // 3. The rest of the lookahead.
        const far = firstGap(stored.covered, forwardFrom, this.playhead + LOOKAHEAD / 2);
        if (far === undefined) break;
        await this.fill(number, stored, far, { until: this.playhead + LOOKAHEAD, quiet: true });
      }
      if (this.snapshot.activeSubtitle !== undefined && this.snapshot.subtitleStatus !== "error") {
        this.update({ subtitleStatus: "ready", cues: this.merged(this.snapshot.activeSubtitle) });
      }
    } catch (error) {
      if (!this.disposed) {
        console.warn("[teldrive] could not read subtitles:", error);
        this.retryAt = Date.now() + RETRY_AFTER_ERROR_MS;
        this.update({ subtitleStatus: "error" });
      }
    } finally {
      this.pumping = false;
    }
  }

  /**
   * Reads clusters from about `from` while their time is within `until` (before it, with
   * `stopBefore`). `quiet` is for reading behind the playhead: no status change, no read-ahead.
   * False if abandoned.
   */
  private async fill(
    number: number,
    stored: TrackCues,
    from: number,
    {
      until,
      quiet = false,
      stopBefore = false,
    }: { until: number; quiet?: boolean; stopBefore?: boolean },
  ): Promise<boolean> {
    const mkv = this.mkv;
    const track = this.subtitleTracks.get(number);
    const format = track && subtitleFormat(track);
    if (!mkv || !track || !format) return true;
    const controller = new AbortController();
    this.fillAbort = controller;
    const offset = await mkv.clusterOffsetFor(from);
    if (offset === undefined) return true;
    if (!quiet) mkv.prefetch(offset, FIRST_READ_BYTES);
    let firstCluster: number | undefined;
    let lastCluster = from;
    try {
      const result = await mkv.scan(offset, new Set([number]), {
        signal: controller.signal,
        onCluster: (time) => {
          firstCluster ??= time;
          lastCluster = time;
          if (!quiet && time > this.playhead + READY_AHEAD) this.setStatus("ready");
          return stopBefore ? time < until : time <= until;
        },
        onBlock: (block) => {
          const cue = blockToCue(block, format);
          if (!cue) return;
          const key = `${cue.start}|${cue.end}|${cue.text}`;
          if (stored.seen.has(key)) return;
          stored.seen.add(key);
          stored.raw.push(cue);
          this.publish();
        },
      });
      // Whatever was read counts as covered, so the same part is never read again. No clusters
      // at all means there is nothing at or after this point.
      if (firstCluster === undefined) addCovered(stored.covered, from, Number.POSITIVE_INFINITY);
      else
        addCovered(
          stored.covered,
          firstCluster,
          result.reachedEnd ? Number.POSITIVE_INFINITY : lastCluster,
        );
      return true;
    } catch (error) {
      if (controller.signal.aborted) return false;
      throw error;
    }
  }

  // ── Lifecycle ─────────────────────────────────────────────

  dispose(): void {
    this.disposed = true;
    this.fillAbort?.abort();
    clearTimeout(this.publishTimer);
    this.session?.dispose();
    this.session = undefined;
    this.listeners.clear();
    this.fallbackListeners.clear();
  }
}

export function createEmbeddedTracks(options: EmbeddedTracksOptions): EmbeddedTracks {
  return new EmbeddedTracks(options);
}
