import type { TextTrackHandle } from "@videojs/react";
import { usePlayer } from "@videojs/react/video";
import { useEffect, useRef, useState } from "react";
import type { EmbeddedTracks, TracksSnapshot } from "./embedded-tracks";
import { I18n } from "./i18n";
import { readPlaybackPreferences } from "./preferences";

/** Optional container reader/remuxer. Video.js remains the only player and track store. */
export function useEmbeddedMedia({
  src,
  type,
  enabled,
  locale,
  video,
}: {
  src: string;
  type?: string;
  enabled: boolean;
  locale: string;
  video: HTMLVideoElement | null;
}) {
  const player = usePlayer();
  const selected = usePlayer(
    (state) => state.textTrackList.find((track) => track.mode === "showing")?.id,
  );
  const handles = useRef(new Map<number, { track: TextTrackHandle; cues: Set<string> }>());
  const restoredSubtitles = useRef(false);
  const [source, setSource] = useState<{ src: string }>();
  const [controller, setController] = useState<EmbeddedTracks>();
  const [snapshot, setSnapshot] = useState<TracksSnapshot>();
  const matroska = /\.(mkv|mka|webm)(?:[?#]|$)/i.test(src) || /(?:matroska|webm)/i.test(type ?? "");

  useEffect(() => {
    if (!enabled || !matroska || !video) return;
    const abort = new AbortController();
    let tracks: EmbeddedTracks | undefined;
    let unsubscribe: (() => void) | undefined;
    let removeFallback: (() => void) | undefined;
    setSource(undefined);
    setSnapshot(undefined);
    void import("./embedded-tracks")
      .then(async ({ createEmbeddedTracks }) => {
        if (abort.signal.aborted) return;
        tracks = createEmbeddedTracks({
          url: src,
          locale,
          trackName: (number) => new I18n(locale).t("trackNumber", undefined, { number }),
          preferredAudioLanguage: readPlaybackPreferences().audioLanguage,
        });
        setController(tracks);
        unsubscribe = tracks.subscribe(() => setSnapshot(tracks?.getSnapshot()));
        removeFallback = tracks.onFallback((next) => {
          setSource(next);
          const resumeAt = tracks?.takeResumeTime();
          if (resumeAt !== undefined) {
            video.addEventListener(
              "loadedmetadata",
              () => {
                video.currentTime = resumeAt;
              },
              {
                once: true,
                signal: abort.signal,
              },
            );
          }
        });
        const next = await tracks.load(abort.signal);
        if (abort.signal.aborted) return;
        tracks.attachVideo(video);
        setSource(next);
        setSnapshot(tracks.getSnapshot());
      })
      .catch(() => {
        if (!abort.signal.aborted) setSource({ src });
      });
    const updateTime = () => tracks?.setPlayhead(video.currentTime);
    video.addEventListener("timeupdate", updateTime);
    video.addEventListener("seeking", updateTime);
    return () => {
      abort.abort();
      unsubscribe?.();
      removeFallback?.();
      tracks?.dispose();
      video.removeEventListener("timeupdate", updateTime);
      video.removeEventListener("seeking", updateTime);
      for (const { track } of handles.current.values()) track.remove();
      handles.current.clear();
      restoredSubtitles.current = false;
      setController(undefined);
      setSnapshot(undefined);
    };
  }, [enabled, matroska, src, locale, video]);

  useEffect(() => {
    for (const choice of snapshot?.subtitles ?? []) {
      if (!choice.supported || handles.current.has(choice.number)) continue;
      handles.current.set(choice.number, {
        track: player.addTextTrack({
          kind: "subtitles",
          label: choice.label,
          language: choice.language,
        }),
        cues: new Set(),
      });
    }
    if (snapshot?.subtitles.length && !restoredSubtitles.current) {
      restoredSubtitles.current = true;
      const language = readPlaybackPreferences().subtitleLanguage;
      if (language === null) player.selectSubtitlesTrack(null);
      else if (language) {
        const choice = snapshot.subtitles.find(
          (track) => track.supported && track.language === language,
        );
        const entry = choice && handles.current.get(choice.number);
        if (entry) player.selectSubtitlesTrack(entry.track.id);
      }
    }
    if (snapshot?.activeSubtitle === undefined) return;
    const entry = handles.current.get(snapshot.activeSubtitle);
    if (!entry) return;
    let changed = false;
    const next = new Set(snapshot.cues.map((cue) => `${cue.start}:${cue.end}:${cue.text}`));
    for (const id of entry.cues) {
      if (next.has(id)) continue;
      entry.track.removeCue(id);
      entry.cues.delete(id);
      changed = true;
    }
    for (const cue of snapshot.cues) {
      const id = `${cue.start}:${cue.end}:${cue.text}`;
      if (entry.cues.has(id)) continue;
      entry.track.addCue({ id, startTime: cue.start, endTime: cue.end, text: cue.text });
      entry.cues.add(id);
      changed = true;
    }
    // Native tracks do not emit an event when cues are added or removed.
    // Apply timing settings on actual embedded-cue updates, not every timeupdate.
    if (changed) video?.dispatchEvent(new Event("teldrive:subtitle-cues-change"));
  }, [player, snapshot, video]);

  useEffect(() => {
    const number = [...handles.current].find(([, entry]) => entry.track.id === selected)?.[0];
    controller?.selectSubtitle(number);
  }, [controller, selected]);

  return {
    source: enabled && matroska ? source?.src : src,
    controller,
    snapshot,
  };
}
