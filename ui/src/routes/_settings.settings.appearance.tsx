import { Button, Label, NumberField, Switch } from "@heroui/react";
import { createFileRoute } from "@tanstack/react-router";
import { SettingsPageHeader, SettingsRow, SettingsSection } from "@/components/settings-layout";
import { APP_LOCALES, useAppLocale } from "@/lib/locale";
import { useTheme } from "@/lib/theme";
import { usePreferences, useUpdatePreferences } from "@/lib/preferences";
import MoonIcon from "~icons/gravity-ui/moon";
import SunIcon from "~icons/gravity-ui/sun";

export const Route = createFileRoute("/_settings/settings/appearance")({
  component: AppearanceSettings,
});

function AppearanceSettings() {
  const { theme, setTheme } = useTheme();
  const { locale, setLocale, t } = useAppLocale();
  const files = usePreferences()?.files;
  const { mutate: updatePreferences } = useUpdatePreferences();
  return (
    <div className="space-y-6">
      <SettingsPageHeader title={t("appearance.title")} description={t("appearance.description")} />
      <SettingsSection
        title={t("appearance.themeTitle")}
        description={t("appearance.themeDescription")}
      >
        <SettingsRow label={t("appearance.themeLabel")} description={t("appearance.themeHint")}>
          <div className="grid grid-cols-3 gap-2">
            <Button
              variant={theme === "system" ? "primary" : "secondary"}
              onPress={() => setTheme("system")}
            >
              {t("appearance.system")}
            </Button>
            <Button
              variant={theme === "light" ? "primary" : "secondary"}
              onPress={() => setTheme("light")}
            >
              <SunIcon className="size-4" />
              {t("appearance.light")}
            </Button>
            <Button
              variant={theme === "dark" ? "primary" : "secondary"}
              onPress={() => setTheme("dark")}
            >
              <MoonIcon className="size-4" />
              {t("appearance.dark")}
            </Button>
          </div>
        </SettingsRow>
      </SettingsSection>
      <SettingsSection
        title={t("appearance.languageTitle")}
        description={t("appearance.languageDescription")}
      >
        <SettingsRow
          label={t("appearance.languageLabel")}
          description={t("appearance.languageHint")}
        >
          <div className="grid grid-cols-2 gap-2">
            {APP_LOCALES.map((entry) => (
              <Button
                key={entry.code}
                variant={locale === entry.code ? "primary" : "secondary"}
                onPress={() => setLocale(entry.code)}
              >
                {entry.nativeLabel}
              </Button>
            ))}
          </div>
        </SettingsRow>
      </SettingsSection>
      <SettingsSection
        title={t("appearance.thumbnailsTitle")}
        description={t("appearance.thumbnailsDescription")}
      >
        <SettingsRow label={t("appearance.thumbnailsLabel")}>
          <Switch
            aria-label={t("appearance.thumbnailsLabel")}
            isSelected={files?.thumbnails ?? true}
            onChange={(thumbnails) => updatePreferences({ files: { thumbnails } })}
          >
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
              <Label>{t("appearance.thumbnailsLabel")}</Label>
            </Switch.Content>
          </Switch>
        </SettingsRow>
        <SettingsRow
          label={t("appearance.thumbnailWidth")}
          description={t("appearance.thumbnailWidthHint")}
        >
          <NumberField
            value={files?.thumbnailWidth ?? 208}
            minValue={64}
            maxValue={1024}
            step={16}
            isDisabled={files?.thumbnails === false}
            onChange={(value) => {
              if (value != null && Number.isFinite(value)) {
                updatePreferences({
                  files: { thumbnailWidth: Math.max(64, Math.min(1024, Math.round(value))) },
                });
              }
            }}
          >
            <Label className="sr-only">{t("appearance.thumbnailWidth")}</Label>
            <NumberField.Group>
              <NumberField.DecrementButton />
              <NumberField.Input />
              <NumberField.IncrementButton />
            </NumberField.Group>
          </NumberField>
        </SettingsRow>
      </SettingsSection>
      <SettingsSection
        title={t("appearance.encryptionTitle")}
        description={t("appearance.encryptionDescription")}
      >
        <SettingsRow label={t("appearance.encryptionLabel")}>
          <Switch
            aria-label={t("appearance.encryptionLabel")}
            isSelected={files?.showEncryptionIndicator ?? true}
            onChange={(showEncryptionIndicator) =>
              updatePreferences({ files: { showEncryptionIndicator } })
            }
          >
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
              <Label>{t("appearance.encryptionLabel")}</Label>
            </Switch.Content>
          </Switch>
        </SettingsRow>
      </SettingsSection>
    </div>
  );
}
