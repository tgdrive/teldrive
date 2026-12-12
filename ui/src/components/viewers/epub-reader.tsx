import {
  Button,
  cn,
  Drawer,
  ListBox,
  Popover,
  Slider,
  Spinner,
  Tabs,
  useOverlayState,
} from "@heroui/react";
import { useCallback, useEffect, useRef, useState } from "react";

import type { FileEntry } from "@/api/types";
import { PreviewExpandButton, usePreviewPresentation } from "@/components/preview-presentation";
import { loadDocumentContent } from "@/features/files/document-cache";
import { startFileDownload } from "@/features/files/download";
import {
  applyPublicationAppearance,
  closePublication,
  openPublication,
  type ReaderPreferences,
} from "@/features/files/foliate-reader";
import { useFormatBytes } from "@/lib/format";
import { useAppLocale } from "@/lib/locale";
import DownloadIcon from "~icons/gravity-ui/arrow-down-to-line";
import MenuIcon from "~icons/gravity-ui/bars";
import LeftIcon from "~icons/gravity-ui/chevron-left";
import RightIcon from "~icons/gravity-ui/chevron-right";
import CloseIcon from "~icons/gravity-ui/xmark";

export type EpubReaderProps = {
  file: FileEntry;
  url: string;
  /** Download URL for the toolbar button; defaults to the signed-in file download. */
  downloadUrl?: string;
  onClose: () => void;
};

type TocItem = {
  id: string;
  label: string;
  href: string;
  depth: number;
};

type Location = { current?: number; total?: number };

export function EpubReader({ file, url, downloadUrl, onClose }: EpubReaderProps) {
  const { activity, restore, readingScroll, pointerDown, pointerMove, pointerUp, pointerCancel } =
    usePreviewPresentation();
  const hostRef = useRef<HTMLDivElement>(null);
  const viewRef = useRef<FoliateViewElement | undefined>(undefined);
  const activeRef = useRef(true);
  const navigationTasksRef = useRef(new Set<Promise<unknown>>());
  const preferencesRef = useRef<ReaderPreferences | undefined>(undefined);
  const onCloseRef = useRef(onClose);
  const requestCloseRef = useRef<() => void>(() => {});
  const openingRef = useRef<Promise<void> | undefined>(undefined);
  const loadedDocumentsRef = useRef(new Set<Document>());
  const closingRef = useRef(false);
  const closedRef = useRef(false);
  onCloseRef.current = onClose;
  const isDesktop = useMediaQuery("(min-width: 1024px)");
  const drawerState = useOverlayState();
  const [settingsOpen, setSettingsOpen] = useState(false);

  const [ready, setReady] = useState(false);
  const [error, setError] = useState<string>();
  const [closing, setClosing] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [toc, setToc] = useState<TocItem[]>([]);
  const [title, setTitle] = useState(file.name);
  const [chapter, setChapter] = useState<string>();
  const [progress, setProgress] = useState(0);
  const [location, setLocation] = useState<Location>({});
  const [theme, setTheme] = useState("auto");
  const [flow, setFlow] = useState("paginated");
  const [font, setFont] = useState("publisher");
  const [fontSize, setFontSize] = useState(100);
  const [lineHeight, setLineHeight] = useState(1.55);
  const [margin, setMargin] = useState(48);
  const [columns, setColumns] = useState(2);
  const [brightness, setBrightness] = useState(100);
  const { t } = useAppLocale();
  const prefersDark = useMediaQuery("(prefers-color-scheme: dark)");
  const resolvedTheme = theme === "auto" ? (prefersDark ? "night" : "paper") : theme;

  const preferences: ReaderPreferences = {
    theme: resolvedTheme,
    flow,
    font,
    fontSize,
    lineHeight,
    margin,
    columns,
  };
  preferencesRef.current = preferences;

  const trackNavigation = useCallback((task: Promise<unknown>) => {
    const tracked = Promise.resolve(task).catch(() => undefined);
    navigationTasksRef.current.add(tracked);
    void tracked.finally(() => navigationTasksRef.current.delete(tracked));
  }, []);

  const navigate = useCallback(
    (direction: "previous" | "next") => {
      const view = viewRef.current;
      if (!ready || !view?.book) return;
      trackNavigation(direction === "previous" ? view.goLeft() : view.goRight());
    },
    [ready, trackNavigation],
  );

  const goTo = useCallback(
    (href: string) => {
      const view = viewRef.current;
      if (!ready || !view?.book) return;
      trackNavigation(view.goTo(href));
      drawerState.close();
    },
    [drawerState, ready, trackNavigation],
  );

  const toggleNavigation = () => {
    if (isDesktop) setSidebarOpen((value) => !value);
    else drawerState.open();
  };

  useEffect(() => {
    activeRef.current = true;
    const controller = new AbortController();
    const host = hostRef.current;
    if (!host) return;

    let element: FoliateViewElement | undefined;
    const loadedDocuments = loadedDocumentsRef.current;

    const onReaderKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Tab") activity();
      if (event.key === "Escape") {
        const restored = restore();
        if (restored || !isEditableTarget(event.target)) {
          event.preventDefault();
          event.stopPropagation();
          if (!restored) requestCloseRef.current();
        }
        return;
      }
      if (isEditableTarget(event.target)) return;
      if (event.key === "ArrowLeft" || event.key === "PageUp") {
        readingScroll();
        event.preventDefault();
        const view = viewRef.current;
        if (view?.book) trackNavigation(view.goLeft());
      } else if (event.key === "ArrowRight" || event.key === "PageDown" || event.key === " ") {
        readingScroll();
        event.preventDefault();
        const view = viewRef.current;
        if (view?.book) trackNavigation(view.goRight());
      }
    };

    const onLoad = (event: CustomEvent<{ doc: Document }>) => {
      if (!activeRef.current) return;
      const doc = event.detail.doc;
      loadedDocuments.add(doc);
      doc.addEventListener("keydown", onReaderKeyDown);
      doc.addEventListener("pointerdown", pointerDown);
      doc.addEventListener("pointermove", pointerMove);
      doc.addEventListener("pointerup", pointerUp);
      doc.addEventListener("pointercancel", pointerCancel);
      doc.addEventListener("wheel", readingScroll, { passive: true });
      const updateRenderedContent = () => {
        const text = doc.body?.textContent?.trim();
        const imageLabel = doc.querySelector("img")?.getAttribute("alt");
        if (text || imageLabel) element!.dataset.renderedContent = text || imageLabel || "";
        return Boolean(text || imageLabel);
      };
      if (!updateRenderedContent() && doc.body) {
        const observer = new MutationObserver(() => {
          if (!activeRef.current || updateRenderedContent()) observer.disconnect();
        });
        observer.observe(doc.body, { childList: true, subtree: true });
      }
    };

    const onRelocate = (event: CustomEvent<FoliateRelocateDetail>) => {
      if (!activeRef.current) return;
      const fraction = event.detail.fraction || 0;
      setProgress(fraction);
      setChapter(event.detail.tocItem?.label);
      setLocation(event.detail.location || {});
    };

    const open = async () => {
      setReady(false);
      setError(undefined);
      await import("foliate-js/view.js");
      if (!activeRef.current) return;

      element = document.createElement("foliate-view");
      element.className = "block h-full min-h-0 w-full";
      host.replaceChildren(element);
      viewRef.current = element;

      const content = await loadDocumentContent(file, url, controller.signal);
      const bookFile = new File([content], file.name, { type: file.mimeType });
      if (!activeRef.current) return;

      await openPublication({
        element,
        file: bookFile,
        preferences: preferencesRef.current!,
        onLoad,
        onRelocate,
      });
      if (!activeRef.current) return;

      const metadata = element.book?.metadata || {};
      const metadataTitle = typeof metadata.title === "string" ? metadata.title.trim() : "";
      if (metadataTitle) setTitle(metadataTitle);
      setToc(flattenToc(element.book?.toc || []));
      setReady(true);
    };

    openingRef.current = open().catch((reason: unknown) => {
      if (activeRef.current) {
        setError(reason instanceof Error ? reason.message : t("reader.openFailed"));
      }
    });

    return () => {
      controller.abort();
      activeRef.current = false;
      const current = element;
      for (const doc of loadedDocuments) {
        doc.removeEventListener("keydown", onReaderKeyDown);
        doc.removeEventListener("pointerdown", pointerDown);
        doc.removeEventListener("pointermove", pointerMove);
        doc.removeEventListener("pointerup", pointerUp);
        doc.removeEventListener("pointercancel", pointerCancel);
        doc.removeEventListener("wheel", readingScroll);
      }
      current?.removeEventListener("load", onLoad as EventListener);
      current?.removeEventListener("relocate", onRelocate as EventListener);
      if (closedRef.current) current?.remove();
    };
  }, [
    file.id,
    file.mimeType,
    file.name,
    trackNavigation,
    url,
    activity,
    readingScroll,
    restore,
    pointerDown,
    pointerMove,
    pointerUp,
    pointerCancel,
  ]);

  const requestClose = useCallback(() => {
    if (closingRef.current) return;
    closingRef.current = true;
    activeRef.current = false;
    setClosing(true);
    setReady(false);
    setSettingsOpen(false);
    drawerState.close();

    const finishClose = async () => {
      try {
        const pending = [...navigationTasksRef.current];
        if (openingRef.current) pending.push(openingRef.current);
        await settleSoon(pending);

        const fontLoads = [...loadedDocumentsRef.current].flatMap((doc) =>
          doc.fonts?.ready ? [doc.fonts.ready.catch(() => undefined)] : [],
        );
        await settleSoon(fontLoads);
        await nextAnimationFrame();
        await nextAnimationFrame();

        const current = viewRef.current;
        if (current && !closedRef.current) {
          try {
            await closePublication(current);
          } catch {
            // Best effort: a reader teardown failure must never trap the dialog open.
          } finally {
            closedRef.current = true;
            viewRef.current = undefined;
          }
        }

        await nextAnimationFrame();
      } finally {
        onCloseRef.current();
      }
    };

    void finishClose();
  }, [drawerState]);
  requestCloseRef.current = requestClose;

  useEffect(() => {
    const view = viewRef.current;
    if (view) applyPublicationAppearance(view, preferences);
  }, [columns, flow, font, fontSize, lineHeight, margin, resolvedTheme]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (isEditableTarget(event.target)) return;
      if (event.key === "ArrowLeft" || event.key === "PageUp") navigate("previous");
      else if (event.key === "ArrowRight" || event.key === "PageDown") navigate("next");
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [navigate]);

  // Escape is handled on capture: the reader modal is not keyboard-dismissable,
  // so a bubble listener would never fire. Nested settings/drawer close first,
  // and portalled overlays (role=dialog outside the reader root) own Escape.
  useEffect(() => {
    const onEscape = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.key !== "Escape" || isEditableTarget(event.target))
        return;
      const overlay =
        event.target instanceof HTMLElement ? event.target.closest('[role="dialog"]') : null;
      if (overlay && !overlay.querySelector("[data-epub-reader]")) return;
      event.preventDefault();
      event.stopPropagation();
      if (settingsOpen) setSettingsOpen(false);
      else if (drawerState.isOpen) drawerState.close();
      else if (restore()) return;
      else requestClose();
    };
    window.addEventListener("keydown", onEscape, true);
    return () => window.removeEventListener("keydown", onEscape, true);
  }, [drawerState, requestClose, settingsOpen, restore]);

  const navigation = (
    <EpubNavigation file={file} toc={toc} activeChapter={chapter} onNavigate={goTo} />
  );

  const locationText = locationLabel(location, progress, t);

  return (
    <div
      data-epub-reader
      data-reader-theme={resolvedTheme}
      className="reader-shell flex h-dvh min-h-0 flex-col overflow-hidden"
    >
      <header
        data-preview-chrome="top"
        data-epub-header
        className="reader-chrome z-20 flex h-14 shrink-0 items-center gap-2 border-b px-2 sm:h-16 sm:px-3"
      >
        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label={t("reader.nav")}
          onPress={toggleNavigation}
        >
          <MenuIcon className="size-5" />
        </Button>

        <div className="min-w-0 flex-1 px-1 sm:px-2">
          <p className="truncate text-sm font-semibold tracking-[-0.01em]">{title}</p>
          <p className="truncate text-[11px] text-(--reader-muted)">
            {chapter || t("reader.appName")}
          </p>
        </div>

        <PreviewExpandButton />
        <div className="hidden min-w-28 text-center text-[11px] text-(--reader-muted) md:block">
          {locationText}
        </div>

        <EpubSettings
          isOpen={settingsOpen}
          onOpenChange={setSettingsOpen}
          theme={theme}
          flow={flow}
          font={font}
          fontSize={fontSize}
          lineHeight={lineHeight}
          margin={margin}
          columns={columns}
          brightness={brightness}
          onTheme={setTheme}
          onFlow={setFlow}
          onFont={setFont}
          onFontSize={setFontSize}
          onLineHeight={setLineHeight}
          onMargin={setMargin}
          onColumns={setColumns}
          onBrightness={setBrightness}
        />

        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label={t("reader.download")}
          className="hidden sm:inline-flex"
          onPress={() => startFileDownload(file, downloadUrl)}
        >
          <DownloadIcon className="size-4" />
        </Button>
        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label={t("reader.close")}
          onPress={requestClose}
        >
          <CloseIcon className="size-5" />
        </Button>
      </header>

      <div className="flex min-h-0 flex-1">
        {isDesktop && sidebarOpen ? (
          <aside
            data-epub-sidebar
            className="reader-chrome hidden w-72 shrink-0 border-r lg:block xl:w-80"
          >
            {navigation}
          </aside>
        ) : null}

        <main
          data-epub-canvas
          className="relative min-w-0 flex-1 overflow-hidden bg-(--reader-canvas)"
        >
          {!ready && !error && !closing ? (
            <div className="absolute inset-0 z-10 grid place-items-center bg-(--reader-canvas)/90">
              <div className="text-center">
                <Spinner size="lg" aria-label={t("reader.loading")} />
                <p className="mt-3 text-xs text-(--reader-muted)">{t("reader.opening")}</p>
              </div>
            </div>
          ) : null}
          {error ? (
            <div className="absolute inset-0 z-10 grid place-items-center p-6 text-center">
              <div className="max-w-lg">
                <p className="font-semibold">{t("reader.unable")}</p>
                <p className="mt-2 text-sm text-(--reader-muted)">{error}</p>
              </div>
            </div>
          ) : null}
          <div className="mx-auto h-full min-h-0 w-full max-w-[1680px] px-0 sm:px-2 lg:px-4">
            <div
              ref={hostRef}
              className="reader-page h-full min-h-0 w-full overflow-hidden"
              data-page-brightness={brightness}
              style={brightness === 100 ? undefined : { filter: `brightness(${brightness / 100})` }}
            />
          </div>
        </main>
      </div>

      <footer
        data-preview-chrome="bottom"
        data-epub-footer
        className="reader-chrome z-20 grid h-12 shrink-0 grid-cols-[1fr_auto_1fr] items-center border-t px-2 sm:px-4"
      >
        <Button
          size="sm"
          variant="ghost"
          aria-label={t("reader.prev")}
          className="justify-self-start"
          isDisabled={!ready}
          onPress={() => navigate("previous")}
        >
          <LeftIcon className="size-4" />
          <span className="hidden sm:inline">{t("reader.prevShort")}</span>
        </Button>
        <div className="max-w-[52vw] text-center text-[10px] tabular-nums text-(--reader-muted) sm:text-[11px]">
          <p className="truncate">
            {chapter ? `${chapter} · ` : ""}
            {locationText}
          </p>
        </div>
        <Button
          size="sm"
          variant="ghost"
          aria-label={t("reader.next")}
          className="justify-self-end"
          isDisabled={!ready}
          onPress={() => navigate("next")}
        >
          <span className="hidden sm:inline">{t("reader.nextShort")}</span>
          <RightIcon className="size-4" />
        </Button>
      </footer>

      {!isDesktop ? (
        <Drawer state={drawerState}>
          <Drawer.Backdrop variant="blur">
            <Drawer.Content placement="left" className="w-[min(88vw,22rem)]">
              <Drawer.Dialog data-reader-theme={resolvedTheme} className="reader-chrome">
                <Drawer.Header className="border-b border-(--reader-border)">
                  <Drawer.Heading>{t("reader.bookNav")}</Drawer.Heading>
                  <Drawer.CloseTrigger />
                </Drawer.Header>
                <Drawer.Body className="p-0">{navigation}</Drawer.Body>
              </Drawer.Dialog>
            </Drawer.Content>
          </Drawer.Backdrop>
        </Drawer>
      ) : null}
    </div>
  );
}

function EpubNavigation({
  file,
  toc,
  activeChapter,
  onNavigate,
}: {
  file: FileEntry;
  toc: TocItem[];
  activeChapter?: string;
  onNavigate: (href: string) => void;
}) {
  const { t } = useAppLocale();
  const formatBytes = useFormatBytes();
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="border-b border-(--reader-border) px-5 py-4">
        <p className="text-[10px] font-semibold uppercase tracking-[0.18em] text-(--reader-muted)">
          {t("reader.library")}
        </p>
        <p className="mt-1 truncate text-sm font-semibold">{file.name}</p>
      </div>
      <Tabs defaultSelectedKey="contents" className="flex min-h-0 flex-1 flex-col px-3 pt-3">
        <Tabs.ListContainer>
          <Tabs.List aria-label={t("reader.ebookNav")} className="w-full">
            <Tabs.Tab id="contents" className="flex-1">
              {t("reader.contents")}
            </Tabs.Tab>
            <Tabs.Tab id="details" className="flex-1">
              {t("reader.details")}
            </Tabs.Tab>
          </Tabs.List>
        </Tabs.ListContainer>
        <Tabs.Panel id="contents" className="min-h-0 flex-1 overflow-y-auto py-3">
          {toc.length ? (
            <ListBox
              aria-label={t("reader.toc")}
              selectionMode="none"
              className="w-full gap-1 p-0"
              onAction={(key) => {
                const item = toc.find((candidate) => candidate.id === String(key));
                if (item) onNavigate(item.href);
              }}
            >
              {toc.map((item) => (
                <ListBox.Item
                  key={item.id}
                  id={item.id}
                  textValue={item.label}
                  className={cn(
                    "text-sm",
                    activeChapter === item.label && "bg-default/60 font-medium",
                  )}
                  style={{ paddingInlineStart: `${12 + item.depth * 18}px` }}
                >
                  {item.label}
                </ListBox.Item>
              ))}
            </ListBox>
          ) : (
            <p className="px-2 py-4 text-xs text-(--reader-muted)">{t("reader.noToc")}</p>
          )}
        </Tabs.Panel>
        <Tabs.Panel id="details" className="space-y-4 overflow-y-auto px-2 py-5 text-sm">
          <Detail label={t("reader.detailTitle")} value={file.name} />
          <Detail label={t("reader.detailFormat")} value="EPUB" />
          <Detail label={t("reader.detailSize")} value={formatBytes(file.size || 0)} />
        </Tabs.Panel>
      </Tabs>
    </div>
  );
}

function Detail({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <p className="text-[10px] uppercase tracking-wider text-(--reader-muted)">{label}</p>
      <p className="mt-1 wrap-break-word font-medium">{value}</p>
    </div>
  );
}

function EpubSettings({
  isOpen,
  onOpenChange,
  theme,
  flow,
  font,
  fontSize,
  lineHeight,
  margin,
  columns,
  brightness,
  onTheme,
  onFlow,
  onFont,
  onFontSize,
  onLineHeight,
  onMargin,
  onColumns,
  onBrightness,
}: ReaderPreferences & {
  brightness: number;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onTheme: (value: string) => void;
  onFlow: (value: string) => void;
  onFont: (value: string) => void;
  onFontSize: (value: number) => void;
  onLineHeight: (value: number) => void;
  onMargin: (value: number) => void;
  onColumns: (value: number) => void;
  onBrightness: (value: number) => void;
}) {
  const { t } = useAppLocale();
  return (
    <Popover isOpen={isOpen} onOpenChange={onOpenChange}>
      <Button
        size="sm"
        variant="ghost"
        aria-label={t("reader.settings")}
        className="min-w-9 px-2 font-serif text-base"
      >
        Aa
      </Button>
      <Popover.Content placement="bottom end" offset={8} className="w-[min(92vw,22rem)]">
        <Popover.Dialog className="p-0">
          <div className="flex items-start justify-between gap-3 border-b border-border px-4 py-3">
            <div>
              <Popover.Heading className="text-sm font-semibold">
                {t("reader.appearance")}
              </Popover.Heading>
              <p className="mt-0.5 text-xs text-muted">{t("reader.appearanceHint")}</p>
            </div>
            <Button size="sm" variant="ghost" onPress={() => onOpenChange(false)}>
              {t("reader.done")}
            </Button>
          </div>
          <div className="max-h-[min(72vh,36rem)] space-y-5 overflow-y-auto p-4">
            <SettingButtons
              label={t("reader.theme")}
              value={theme}
              options={[
                [t("reader.themeAuto"), "auto"],
                [t("reader.themeWhite"), "white"],
                [t("reader.themePaper"), "paper"],
                [t("reader.themeGray"), "gray"],
                [t("reader.themeNight"), "night"],
              ]}
              onChange={onTheme}
            />
            <SettingSlider
              label={t("reader.brightness")}
              value={brightness}
              min={50}
              max={150}
              step={5}
              output={`${brightness}%`}
              onChange={onBrightness}
            />
            <SettingButtons
              label={t("reader.font")}
              value={font}
              options={[
                [t("reader.fontOriginal"), "publisher"],
                [t("reader.fontSerif"), "serif"],
                [t("reader.fontSans"), "sans"],
              ]}
              onChange={onFont}
            />
            <SettingSlider
              label={t("reader.textSize")}
              value={fontSize}
              min={80}
              max={180}
              step={5}
              output={`${fontSize}%`}
              onChange={onFontSize}
            />
            <SettingSlider
              label={t("reader.lineSpacing")}
              value={lineHeight}
              min={1.2}
              max={2}
              step={0.05}
              output={lineHeight.toFixed(2)}
              onChange={onLineHeight}
            />
            <SettingSlider
              label={t("reader.margins")}
              value={margin}
              min={16}
              max={96}
              step={4}
              output={`${margin}px`}
              onChange={onMargin}
            />
            <SettingButtons
              label={t("reader.layout")}
              value={flow}
              options={[
                [t("reader.layoutPages"), "paginated"],
                [t("reader.layoutScroll"), "scrolled"],
              ]}
              onChange={onFlow}
            />
            <SettingButtons
              label={t("reader.columns")}
              value={String(columns)}
              options={[
                [t("reader.colSingle"), "1"],
                [t("reader.colDouble"), "2"],
              ]}
              onChange={(value) => onColumns(Number(value))}
            />
          </div>
        </Popover.Dialog>
      </Popover.Content>
    </Popover>
  );
}

function SettingButtons({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: string;
  options: Array<[string, string]>;
  onChange: (value: string) => void;
}) {
  return (
    <div>
      <p className="mb-2 text-xs font-medium">{label}</p>
      <div className="grid grid-cols-2 gap-1.5">
        {options.map(([name, option]) => (
          <Button
            key={option}
            size="sm"
            variant={value === option ? "primary" : "secondary"}
            onPress={() => onChange(option)}
          >
            {name}
          </Button>
        ))}
      </div>
    </div>
  );
}

function SettingSlider({
  label,
  value,
  min,
  max,
  step,
  output,
  onChange,
}: {
  label: string;
  value: number;
  min: number;
  max: number;
  step: number;
  output: string;
  onChange: (value: number) => void;
}) {
  return (
    <Slider
      aria-label={label}
      value={value}
      minValue={min}
      maxValue={max}
      step={step}
      onChange={(next) => onChange(Number(next))}
    >
      <div className="mb-2 flex justify-between text-xs">
        <span>{label}</span>
        <span className="tabular-nums text-muted">{output}</span>
      </div>
      <Slider.Track>
        <Slider.Fill />
        <Slider.Thumb />
      </Slider.Track>
    </Slider>
  );
}

function flattenToc(
  items: Array<{ label: string; href: string; subitems?: unknown[] }>,
  depth = 0,
  parent = "root",
): TocItem[] {
  return items.flatMap((item) => {
    const id = `${parent}:${item.href}:${item.label}`;
    return [
      { id, label: item.label, href: item.href, depth },
      ...flattenToc(
        (item.subitems || []) as Array<{ label: string; href: string; subitems?: unknown[] }>,
        depth + 1,
        id,
      ),
    ];
  });
}

function locationLabel(
  location: Location,
  progress: number,
  t: (key: string, vars?: Record<string, string | number>) => string,
) {
  if (location.current !== undefined && location.total)
    return t("reader.pageOf", { current: location.current + 1, total: location.total });
  return `${Math.round(progress * 100)}%`;
}

function isEditableTarget(target: EventTarget | null) {
  return (
    target instanceof HTMLInputElement ||
    target instanceof HTMLTextAreaElement ||
    target instanceof HTMLSelectElement ||
    (target instanceof HTMLElement && target.isContentEditable)
  );
}

function nextAnimationFrame() {
  return new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
}

// Closing must be bounded: an unsettled navigation or font promise must never
// trap the reader open after the user asked to leave.
function settleSoon(tasks: Promise<unknown>[], ms = 1500) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, ms);
  });
  return Promise.race([Promise.allSettled(tasks).then(() => undefined), timeout]).finally(() =>
    clearTimeout(timer),
  );
}

function useMediaQuery(query: string) {
  const [matches, setMatches] = useState(() =>
    typeof window === "undefined" ? false : window.matchMedia(query).matches,
  );
  useEffect(() => {
    const media = window.matchMedia(query);
    const update = () => setMatches(media.matches);
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, [query]);
  return matches;
}
