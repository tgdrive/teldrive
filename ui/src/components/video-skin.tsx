import {
  AirPlayButton,
  BufferingIndicator,
  CaptionsButton,
  Container,
  ContextMenu,
  Controls,
  ErrorDialog,
  FullscreenButton,
  Gesture,
  Hotkey,
  LoopButton,
  Menu,
  MuteButton,
  PiPButton,
  PlayButton,
  PlaybackRateRadioGroup,
  Poster,
  SeekButton,
  Slider,
  Time,
  TimeSlider,
  Title,
  VolumePopover,
  VolumeSlider,
} from "@videojs/react";
import {
  AirPlayEnterIcon,
  AirPlayExitIcon,
  CaptionsOffIcon,
  CaptionsOnIcon,
  CheckIcon,
  ChevronIcon,
  FullscreenEnterIcon,
  FullscreenExitIcon,
  GearIcon,
  LoopIcon,
  PauseIcon,
  PipEnterIcon,
  PipExitIcon,
  PlayIcon,
  RestartIcon,
  SeekIcon,
  SpeedIcon,
  SpinnerIcon,
  VolumeHighIcon,
  VolumeLowIcon,
  VolumeOffIcon,
} from "@videojs/react/icons";
import { usePlayer } from "@videojs/react/video";
import { type CSSProperties, type ReactNode, useEffect } from "react";
import type { CaptionPreferences } from "@/api/types";
import { useAppLocale } from "@/lib/locale";
import type { EmbeddedTracks, TracksSnapshot } from "@/lib/media/embedded-tracks";
import { I18n } from "@/lib/media/i18n";
import { savePlaybackPreferences } from "@/lib/media/preferences";
import { PlayerAudioMenu } from "./player-audio-menu";
import { PlayerSubtitleMenu } from "./player-subtitle-menu";

// The default Video.js skin markup/classes, composed from public components so
// the settings menu can include file subtitles and demuxed audio without a patch.
export function VideoSkin({
  children,
  controller,
  snapshot,
  captionSettings,
  video,
}: {
  children: ReactNode;
  controller?: EmbeddedTracks;
  snapshot?: TracksSnapshot;
  captionSettings: CaptionPreferences;
  video: HTMLVideoElement | null;
}) {
  const { locale } = useAppLocale();
  const labels = new I18n(locale).getPlayerLabels();
  const paused = usePlayer((state) => state.paused);
  const style = {
    colorScheme: "inherit",
    "--lightningcss-light": "inherit",
    "--lightningcss-dark": "inherit",
    "--media-border-radius": "0px",
    "--media-border-color": "transparent",
    "--media-object-fit": "contain",
    "--media-controls-before-start": "visible",
    "--player-caption-font": {
      sans: "ui-sans-serif, system-ui, sans-serif",
      serif: "Georgia, Cambria, serif",
      monospace: "ui-monospace, SFMono-Regular, monospace",
    }[captionSettings.fontFamily],
    "--player-caption-size": `${({ small: 0.8, medium: 1, large: 1.3 }[captionSettings.fontSize] * captionSettings.fontScale) / 100}em`,
    "--player-caption-color": `color-mix(in srgb, ${captionSettings.textColor} ${captionSettings.textOpacity * 100}%, transparent)`,
    "--player-caption-background": `color-mix(in srgb, ${captionSettings.backgroundColor} ${captionSettings.backgroundOpacity * 100}%, transparent)`,
    "--player-caption-line-height": captionSettings.lineHeight,
    "--player-caption-edge":
      captionSettings.edgeStyle === "none"
        ? "none"
        : captionSettings.edgeStyle === "shadow"
          ? `0 2px 3px ${captionSettings.edgeColor}`
          : `-1px -1px 0 ${captionSettings.edgeColor}, 1px -1px 0 ${captionSettings.edgeColor}, -1px 1px 0 ${captionSettings.edgeColor}, 1px 1px 0 ${captionSettings.edgeColor}`,
  } as CSSProperties;

  // Apply timing and vertical position to the browser's own cues. No parallel
  // caption renderer or stylesheet is involved.
  useEffect(() => {
    if (!video || (captionSettings.delay === 0 && captionSettings.position === 0)) return;
    const originals = new WeakMap<
      TextTrackCue,
      { start: number; end: number; line?: VTTCue["line"]; snapToLines?: boolean }
    >();
    const captionTracks = () =>
      Array.from(video.textTracks).filter(
        (track) => track.kind === "captions" || track.kind === "subtitles",
      );
    const apply = () => {
      for (const track of captionTracks()) {
        for (const cue of track.cues ?? []) {
          let original = originals.get(cue);
          if (!original) {
            original = { start: cue.startTime, end: cue.endTime };
            if (cue instanceof VTTCue) {
              original.line = cue.line;
              original.snapToLines = cue.snapToLines;
            }
            originals.set(cue, original);
          }
          const start = original.start + captionSettings.delay;
          const end = original.end + captionSettings.delay;
          if (cue.startTime !== start) cue.startTime = start;
          if (cue.endTime !== end) cue.endTime = end;
          if (captionSettings.position !== 0 && cue instanceof VTTCue) {
            if (cue.snapToLines) cue.snapToLines = false;
            const line = Math.max(0, Math.min(100, 90 - captionSettings.position));
            if (cue.line !== line) cue.line = line;
          }
        }
      }
    };
    apply();
    video.textTracks.addEventListener("change", apply);
    video.textTracks.addEventListener("addtrack", apply);
    video.addEventListener("loadedmetadata", apply);
    video.addEventListener("teldrive:subtitle-cues-change", apply);
    return () => {
      video.textTracks.removeEventListener("change", apply);
      video.textTracks.removeEventListener("addtrack", apply);
      video.removeEventListener("loadedmetadata", apply);
      video.removeEventListener("teldrive:subtitle-cues-change", apply);
      for (const track of captionTracks())
        for (const cue of track.cues ?? []) {
          const original = originals.get(cue);
          if (original) {
            if (cue.startTime !== original.start) cue.startTime = original.start;
            if (cue.endTime !== original.end) cue.endTime = original.end;
            if (cue instanceof VTTCue) {
              if (original.line !== undefined && cue.line !== original.line)
                cue.line = original.line;
              if (original.snapToLines !== undefined && cue.snapToLines !== original.snapToLines)
                cue.snapToLines = original.snapToLines;
            }
          }
        }
    };
  }, [video, captionSettings.delay, captionSettings.position]);

  return (
    <Container
      className="media-skin media-container video-skin absolute inset-0"
      data-theme="default"
      data-preset="video"
      style={style}
    >
      {children}
      <Poster.Root className="media-poster">
        <Poster.Image className="media-poster-image" />
      </Poster.Root>
      <BufferingIndicator className="media-buffering-indicator">
        <SpinnerIcon className="media-buffering-indicator-spinner-icon" />
      </BufferingIndicator>
      <ErrorDialog.Root>
        <ErrorDialog.Backdrop className="media-dialog-backdrop" />
        <ErrorDialog.Popup className="media-dialog-popup">
          <div className="media-dialog-content">
            <ErrorDialog.Title className="media-dialog-title" />
            <ErrorDialog.Description className="media-dialog-description" />
          </div>
          <div className="media-dialog-actions">
            <ErrorDialog.Close className="media-button media-dialog-close" />
          </div>
        </ErrorDialog.Popup>
      </ErrorDialog.Root>
      <Title className="media-title" />
      <Controls.Root>
        <BufferingIndicator className="video-controls-center-buffering">
          <Controls.Group className="video-controls-center">
            <SeekButton
              seconds={-10}
              className="media-button media-seek-button video-controls-center-button video-controls-center-seek"
            >
              <div className="media-seek-button-content">
                <SeekIcon className="media-button-icon media-seek-button-backward-icon" />
                <span className="media-seek-button-label media-seek-button-backward-label">10</span>
              </div>
            </SeekButton>
            <SeekButton
              seconds={10}
              className="media-button media-seek-button video-controls-center-button video-controls-center-seek"
            >
              <div className="media-seek-button-content">
                <SeekIcon className="media-button-icon" />
                <span className="media-seek-button-label media-seek-button-forward-label">10</span>
              </div>
            </SeekButton>
          </Controls.Group>
        </BufferingIndicator>
        <Controls.Backdrop className="video-controls-backdrop" />
        <Controls.Content className="video-controls video-controls-content">
          <Controls.Group className="video-controls-primary video-controls-compact-primary">
            <PlayButton className="media-button media-play-button">
              <RestartIcon className="media-button-icon media-play-button-restart-icon" />
              <PlayIcon className="media-button-icon media-play-button-play-icon" />
              <PauseIcon className="media-button-icon media-play-button-pause-icon" />
            </PlayButton>
            <VolumePopover.Root openOnHover delay={200} closeDelay={100} side="top">
              <VolumePopover.Trigger
                render={<MuteButton />}
                className="media-button media-mute-button video-controls-volume-button"
              >
                <VolumeOffIcon className="media-button-icon media-mute-button-off-icon" />
                <VolumeLowIcon className="media-button-icon media-mute-button-low-icon" />
                <VolumeHighIcon className="media-button-icon media-mute-button-high-icon" />
              </VolumePopover.Trigger>
              <VolumePopover.Popup className="media-popup media-popup-safe-area media-popup-transition media-popup-surface media-volume-popover">
                <VolumeSlider.Root
                  thumbAlignment="edge"
                  orientation="vertical"
                  className="media-slider media-volume-slider"
                >
                  <VolumeSlider.Track className="media-slider-track">
                    <VolumeSlider.Fill className="media-slider-fill" />
                  </VolumeSlider.Track>
                  <VolumeSlider.Thumb className="media-slider-thumb media-volume-slider-thumb" />
                </VolumeSlider.Root>
              </VolumePopover.Popup>
            </VolumePopover.Root>
            <Controls.Group className="video-time-slider-group">
              <Time.Value
                className="media-time-value video-controls-current-time-value"
                type="current"
              />
              <TimeSlider.Root className="media-slider media-time-slider video-controls-time-slider">
                <TimeSlider.Track className="media-slider-track">
                  <TimeSlider.Buffer className="media-slider-buffer" />
                  <TimeSlider.Fill className="media-slider-fill" />
                </TimeSlider.Track>
                <TimeSlider.Thumb className="media-slider-thumb media-time-slider-thumb" />
                <TimeSlider.Preview className="media-slider-preview">
                  <Slider.Thumbnail.Root className="media-slider-preview-content media-popup-surface media-slider-thumbnail">
                    <Slider.Thumbnail.Image className="media-slider-thumbnail-image" />
                  </Slider.Thumbnail.Root>
                  <div className="media-slider-preview-content media-time-slider-preview-content">
                    <TimeSlider.ChapterTitle className="media-time-slider-chapter-title" />
                    <TimeSlider.Value className="media-time-slider-value" type="pointer" />
                  </div>
                </TimeSlider.Preview>
              </TimeSlider.Root>
              <Time.Value
                className="media-time-toggle video-controls-remaining-time-value"
                type="remaining"
                toggle
              />
            </Controls.Group>
            <CaptionsButton
              className="media-button media-captions-button video-controls-captions-button"
              onClick={() =>
                requestAnimationFrame(() => {
                  const active =
                    video && [...video.textTracks].find((track) => track.mode === "showing");
                  savePlaybackPreferences({ subtitleLanguage: active ? active.language : null });
                })
              }
            >
              <CaptionsOffIcon className="media-button-icon media-captions-button-off-icon" />
              <CaptionsOnIcon className="media-button-icon media-captions-button-on-icon" />
            </CaptionsButton>
            <Menu.Root side="top" align="center">
              <Menu.Trigger
                aria-label={labels.settings}
                className="media-button media-settings-menu-trigger video-controls-settings-button"
              >
                <GearIcon className="media-button-icon-base media-settings-menu-trigger-icon" />
                <span className="media-settings-menu-trigger-label">{labels.settings}</span>
              </Menu.Trigger>
              <Menu.Popup
                keepMounted
                className="media-popup media-popup-surface media-menu-popup media-menu-resizable-popup"
              >
                <Menu.Content className="media-menu-content">
                  <PlayerAudioMenu controller={controller} snapshot={snapshot} />
                  <Menu.Root>
                    <PlaybackRateRadioGroup.Root>
                      <Menu.Trigger className="media-menu-trigger-item">
                        <SpeedIcon className="media-menu-trigger-item-icon" />
                        <span>{labels.speed}</span>
                        <span className="media-menu-hint">
                          <PlaybackRateRadioGroup.Value className="media-menu-hint-label" />
                          <ChevronIcon className="media-menu-forward-chevron" />
                        </span>
                      </Menu.Trigger>
                      <Menu.Content className="media-menu-content">
                        <Menu.Item className="media-menu-back-item">
                          <ChevronIcon className="media-menu-back-chevron" />
                          {labels.speed}
                        </Menu.Item>
                        <Menu.Separator className="media-menu-separator" />
                        <PlaybackRateRadioGroup.Options
                          className="media-menu-radio-group"
                          renderItem={(props, item) => (
                            <Menu.RadioItem {...props} className="media-menu-radio-item">
                              <span>{item.label}</span>
                              <Menu.ItemIndicator forceMount className="media-menu-item-indicator">
                                <CheckIcon className="media-menu-radio-item-icon" />
                              </Menu.ItemIndicator>
                            </Menu.RadioItem>
                          )}
                        />
                      </Menu.Content>
                    </PlaybackRateRadioGroup.Root>
                  </Menu.Root>
                  <PlayerSubtitleMenu
                    video={video}
                    unsupported={snapshot?.subtitles.filter((track) => !track.supported)}
                  />
                </Menu.Content>
              </Menu.Popup>
            </Menu.Root>
          </Controls.Group>
          <Controls.Group className="video-controls-secondary video-controls-top-controls">
            <AirPlayButton className="media-button media-airplay-button">
              <AirPlayEnterIcon className="media-button-icon media-airplay-button-enter-icon" />
              <AirPlayExitIcon className="media-button-icon media-airplay-button-exit-icon" />
            </AirPlayButton>
            <PiPButton className="media-button media-pip-button">
              <PipEnterIcon className="media-button-icon media-pip-button-enter-icon" />
              <PipExitIcon className="media-button-icon media-pip-button-exit-icon" />
            </PiPButton>
            <FullscreenButton className="media-button media-fullscreen-button">
              <FullscreenEnterIcon className="media-button-icon media-fullscreen-button-enter-icon" />
              <FullscreenExitIcon className="media-button-icon media-fullscreen-button-exit-icon" />
            </FullscreenButton>
          </Controls.Group>
        </Controls.Content>
      </Controls.Root>
      <ContextMenu.Root>
        <ContextMenu.Popup
          keepMounted
          className="media-popup media-popup-surface media-menu-popup media-context-menu-popup"
        >
          <ContextMenu.Content className="media-menu-content media-context-menu-content">
            <PlayButton role="menuitem" className="media-menu-item media-context-menu-item">
              {paused ? labels.play : labels.pause}
            </PlayButton>
            <LoopButton
              role="menuitemcheckbox"
              className="media-menu-checkbox-item media-context-menu-item"
            >
              <LoopIcon className="media-context-menu-icon" />
              {labels.loop}
              <ContextMenu.ItemIndicator forceMount className="media-menu-checkbox-item-indicator">
                <CheckIcon className="media-menu-checkbox-item-icon" />
              </ContextMenu.ItemIndicator>
            </LoopButton>
          </ContextMenu.Content>
        </ContextMenu.Popup>
      </ContextMenu.Root>
      {(
        [
          ["Space", "togglePaused"],
          ["k", "togglePaused"],
          ["m", "toggleMuted"],
          ["ArrowRight", "seekStep"],
          ["ArrowLeft", "seekStep"],
          ["l", "seekStep"],
          ["j", "seekStep"],
          ["ArrowUp", "volumeStep"],
          ["ArrowDown", "volumeStep"],
          ["0-9", "seekToPercent"],
          [">", "speedUp"],
          ["<", "speedDown"],
          ["f", "toggleFullscreen"],
          ["c", "toggleSubtitles"],
          ["i", "togglePictureInPicture"],
        ] as const
      ).map(([keys, action]) => (
        <Hotkey key={keys} keys={keys} action={action} />
      ))}
      <Hotkey keys="Home" action="seekToPercent" value={0} />
      <Hotkey keys="End" action="seekToPercent" value={100} />
      <Gesture type="tap" action="togglePaused" pointer="mouse" region="center" />
      <Gesture type="tap" action="toggleControls" pointer="touch" />
      <Gesture type="doubletap" action="seekStep" region="left" />
      <Gesture type="doubletap" action="toggleFullscreen" region="center" />
      <Gesture type="doubletap" action="seekStep" region="right" />
    </Container>
  );
}
