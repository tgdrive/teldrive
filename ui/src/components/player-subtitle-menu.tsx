import { Input } from "@heroui/react";
import { Menu, useCaptionsOptions } from "@videojs/react";
import { CaptionsOffIcon, CheckIcon, ChevronIcon } from "@videojs/react/icons";
import { usePlayer } from "@videojs/react/video";
import { useRef, useState } from "react";
import { useAppLocale } from "@/lib/locale";
import type { SubtitleChoice } from "@/lib/media/embedded-tracks";
import { I18n } from "@/lib/media/i18n";
import { savePlaybackPreferences } from "@/lib/media/preferences";
import { parseSubtitles } from "@/lib/media/subtitle-parser";

export function PlayerSubtitleMenu({
  video,
  unsupported = [],
}: {
  video: HTMLVideoElement | null;
  unsupported?: SubtitleChoice[];
}) {
  const tracks = usePlayer((state) => state.textTrackList);
  const captions = useCaptionsOptions();
  const { locale } = useAppLocale();
  const labels = new I18n(locale).getPlayerLabels();
  const inputRef = useRef<HTMLInputElement>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string>();

  async function loadSubtitle(file: File) {
    setLoading(true);
    setError(undefined);
    try {
      const parsed = parseSubtitles(await file.text(), {
        fileName: file.name,
        mimeType: file.type,
      });
      if (!parsed.ok || parsed.cues.length === 0) {
        setError(labels.subtitleLoadError);
        return;
      }
      if (!video) throw new Error("Video element unavailable");
      // Native tracks repaint reliably after Off → On, unlike copied app tracks.
      const track = video.addTextTrack("subtitles", file.name.replace(/\.(srt|vtt)$/i, ""), "");
      for (const { start, end, text } of parsed.cues) {
        track.addCue(new VTTCue(start, end, text));
      }
      for (const other of video.textTracks) {
        if (other.kind !== "captions" && other.kind !== "subtitles") continue;
        other.mode = other === track ? "showing" : "disabled";
      }
    } catch {
      setError(labels.subtitleLoadError);
    } finally {
      setLoading(false);
    }
  }

  return (
    <Menu.Root>
      <Menu.Trigger className="media-menu-trigger-item">
        <CaptionsOffIcon className="media-menu-trigger-item-icon" />
        <span>{labels.subtitles}</span>
        <span className="media-menu-hint">
          <span className="media-menu-hint-label">{captions?.selectedLabel ?? labels.off}</span>
          <ChevronIcon className="media-menu-forward-chevron" />
        </span>
      </Menu.Trigger>
      <Menu.Content className="media-menu-content">
        <Menu.Item className="media-menu-back-item">
          <ChevronIcon className="media-menu-back-chevron" />
          {labels.subtitles}
        </Menu.Item>
        <Menu.Separator className="media-menu-separator" />
        {captions && (
          <Menu.RadioGroup
            className="media-menu-radio-group"
            aria-label={labels.subtitles}
            value={captions.value}
            onValueChange={(value) => {
              captions.setValue(value);
              const track = tracks.find((track) => track.id === value);
              savePlaybackPreferences({ subtitleLanguage: track ? track.language : null });
            }}
          >
            {captions.options.map((option) => (
              <Menu.RadioItem
                key={option.value}
                value={option.value}
                className="media-menu-radio-item"
              >
                <span>{option.label}</span>
                <Menu.ItemIndicator forceMount className="media-menu-item-indicator">
                  <CheckIcon className="media-menu-radio-item-icon" />
                </Menu.ItemIndicator>
              </Menu.RadioItem>
            ))}
            {unsupported.map((track) => (
              <Menu.RadioItem
                key={track.id}
                value={track.id}
                disabled
                className="media-menu-radio-item"
              >
                <span>{track.label}</span>
              </Menu.RadioItem>
            ))}
          </Menu.RadioGroup>
        )}
        <Menu.Separator className="media-menu-separator" />
        <Menu.Item
          className="media-menu-item"
          disabled={loading}
          onClick={(event) => {
            event.preventDefault();
            inputRef.current?.click();
          }}
        >
          {loading ? labels.loadingTracks : labels.loadSubtitleFile}
        </Menu.Item>
        {error && (
          <p role="alert" className="px-2 py-1 text-xs">
            {error}
          </p>
        )}
        <Input
          className="hidden"
          ref={inputRef}
          type="file"
          accept=".srt,.vtt,text/vtt,application/x-subrip"
          aria-label={labels.loadSubtitleFile}
          hidden
          onChange={(event) => {
            const file = event.currentTarget.files?.[0];
            event.currentTarget.value = "";
            if (file) void loadSubtitle(file);
          }}
        />
      </Menu.Content>
    </Menu.Root>
  );
}
