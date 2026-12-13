import { Menu } from "@videojs/react";
import { CheckIcon, ChevronIcon } from "@videojs/react/icons";
import { useAppLocale } from "@/lib/locale";
import type { EmbeddedTracks, TracksSnapshot } from "@/lib/media/embedded-tracks";
import { I18n } from "@/lib/media/i18n";
import { savePlaybackPreferences } from "@/lib/media/preferences";

export function PlayerAudioMenu({
  controller,
  snapshot,
}: {
  controller?: EmbeddedTracks;
  snapshot?: TracksSnapshot;
}) {
  const { locale } = useAppLocale();
  const labels = new I18n(locale).getPlayerLabels();
  const tracks = snapshot?.audio ?? [];
  const active = snapshot?.activeAudio;
  if (tracks.length < 2) return null;
  return (
    <Menu.Root>
      <Menu.Trigger className="media-menu-trigger-item">
        <span>{labels.audio}</span>
        <span className="media-menu-hint">
          <span className="media-menu-hint-label">
            {tracks.find((track) => track.id === active)?.label}
          </span>
          <ChevronIcon className="media-menu-forward-chevron" />
        </span>
      </Menu.Trigger>
      <Menu.Content className="media-menu-content">
        <Menu.Item className="media-menu-back-item">
          <ChevronIcon className="media-menu-back-chevron" />
          {labels.audio}
        </Menu.Item>
        <Menu.Separator className="media-menu-separator" />
        <Menu.RadioGroup
          className="media-menu-radio-group"
          aria-label={labels.audio}
          value={String(active)}
          onValueChange={(id) => {
            const track = tracks.find((track) => track.id === Number(id));
            void controller?.selectAudio(Number(id)).then((selected) => {
              if (selected && track?.language)
                savePlaybackPreferences({ audioLanguage: track.language });
            });
          }}
        >
          {tracks.map((track) => (
            <Menu.RadioItem
              key={track.id}
              value={String(track.id)}
              disabled={track.mode === "unsupported" || snapshot?.audioBusy}
              className="media-menu-radio-item"
            >
              <span>{track.label}</span>
              <Menu.ItemIndicator forceMount className="media-menu-item-indicator">
                <CheckIcon className="media-menu-radio-item-icon" />
              </Menu.ItemIndicator>
            </Menu.RadioItem>
          ))}
        </Menu.RadioGroup>
      </Menu.Content>
    </Menu.Root>
  );
}
