import { I18nProvider } from "@videojs/react";
import { Video, VideoPlayer as VideoPlayerProvider } from "@videojs/react/video";
import { useEffect, useState } from "react";
import type { CaptionPreferences } from "@/api/types";
import { readPlaybackPreferences, savePlaybackPreferences } from "@/lib/media/preferences";
import { useEmbeddedMedia } from "@/lib/media/use-embedded-media";
import { VideoSkin } from "./video-skin";
import "../styles/player-poster.css";
import "../styles/player-surfaces.css";

export type VideoPlayerProps = {
  src: string;
  type?: string;
  title: string;
  autoPlay?: boolean;
  lang: string;
  captionSettings: CaptionPreferences;
  embeddedTracks: boolean;
  className?: string;
};

function PlayerMedia(props: VideoPlayerProps) {
  const [video, setVideo] = useState<HTMLVideoElement | null>(null);
  const [frameReady, setFrameReady] = useState(false);
  useEffect(() => {
    if (!video) return;
    const preferences = readPlaybackPreferences();
    if (preferences.volume !== undefined) video.volume = preferences.volume;
    if (preferences.muted !== undefined) video.muted = preferences.muted;
    if (preferences.rate !== undefined) video.playbackRate = preferences.rate;
    const save = () =>
      savePlaybackPreferences({
        volume: video.volume,
        muted: video.muted,
        rate: video.playbackRate,
      });
    video.addEventListener("volumechange", save);
    video.addEventListener("ratechange", save);
    return () => {
      video.removeEventListener("volumechange", save);
      video.removeEventListener("ratechange", save);
      // Own the element's lifetime, even after it leaves the DOM. Do not do
      // this in the callback ref: the player's composed refs can reattach
      // during an ordinary render without replacing the video.
      video.pause();
      video.removeAttribute("src");
      video.srcObject = null;
      video.load();
    };
  }, [video]);
  const { source, controller, snapshot } = useEmbeddedMedia({
    src: props.src,
    type: props.type,
    enabled: props.embeddedTracks,
    locale: props.lang,
    video,
  });
  return (
    <div
      data-frame-ready={frameReady ? "" : undefined}
      className={`video-player relative aspect-video bg-black ${props.className ?? ""}`}
    >
      <VideoSkin
        controller={controller}
        snapshot={snapshot}
        captionSettings={props.captionSettings}
        video={video}
      >
        {/* Suspense can discard a video before refs/effects run. A src plus
            autoPlay would start that orphan, so only source committed media. */}
        <Video
          ref={setVideo}
          src={video ? source : undefined}
          autoPlay={props.autoPlay}
          preload="metadata"
          playsInline
          onPlaying={() => setFrameReady(true)}
          onEmptied={() => setFrameReady(false)}
        />
      </VideoSkin>
    </div>
  );
}

export function VideoPlayer(props: VideoPlayerProps) {
  return (
    <I18nProvider locale={props.lang}>
      <VideoPlayerProvider key={props.src} title={props.title}>
        <PlayerMedia {...props} />
      </VideoPlayerProvider>
    </I18nProvider>
  );
}
