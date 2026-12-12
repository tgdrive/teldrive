import { Button, Dropdown, Input, Popover, Spinner, Tabs } from "@heroui/react";
import { buttonVariants } from "@heroui/styles";
import {
  AnnotationEditorType,
  AnnotationMode,
  getDocument,
  GlobalWorkerOptions,
  type PDFDocumentProxy,
  version,
} from "pdfjs-dist";
import workerUrl from "pdfjs-dist/build/pdf.worker.min.mjs?url";
import {
  EventBus,
  PDFFindController,
  PDFLinkService,
  PDFViewer,
} from "pdfjs-dist/web/pdf_viewer.mjs";
import "pdfjs-dist/web/pdf_viewer.css";
import { type CSSProperties, useEffect, useRef, useState } from "react";
import type { FileEntry } from "@/api/types";
import { PdfBrightnessSlider } from "@/components/pdf-brightness-slider";
import { PreviewExpandButton } from "@/components/preview-presentation";
import {
  getDocumentSettings,
  updateDocumentSettings,
  useDocumentSettings,
} from "@/lib/document-settings";
import { loadDocumentContent } from "@/features/files/document-cache";
import { useFormatBytes } from "@/lib/format";
import { useAppLocale } from "@/lib/locale";
import { useTheme } from "@/lib/theme";
import LeftIcon from "~icons/gravity-ui/chevron-left";
import RightIcon from "~icons/gravity-ui/chevron-right";
import CloseIcon from "~icons/gravity-ui/xmark";
import DownloadIcon from "~icons/gravity-ui/arrow-down-to-line";
import SearchIcon from "~icons/gravity-ui/magnifier";
import SidebarIcon from "~icons/gravity-ui/bars";
import ZoomInIcon from "~icons/gravity-ui/magnifier-plus";
import ZoomOutIcon from "~icons/gravity-ui/magnifier-minus";
import RotateIcon from "~icons/gravity-ui/arrow-rotate-right";
import SunIcon from "~icons/gravity-ui/sun";

GlobalWorkerOptions.workerSrc = workerUrl;
const assetsRoot = `/pdf-assets/${version}/`;
type Outline = NonNullable<Awaited<ReturnType<PDFDocumentProxy["getOutline"]>>>;
type Runtime = { viewer: PDFViewer; bus: EventBus; links: PDFLinkService };

export function PdfReader({
  file,
  url,
  downloadUrl = url,
  onClose,
}: {
  file: FileEntry;
  url: string;
  downloadUrl?: string;
  onClose: () => void;
}) {
  const { t } = useAppLocale();
  const { resolvedTheme } = useTheme();
  const { pdfBrightness } = useDocumentSettings();
  const formatBytes = useFormatBytes();
  const container = useRef<HTMLDivElement>(null);
  const pages = useRef<HTMLDivElement>(null);
  const runtime = useRef<Runtime | null>(null);
  const [doc, setDoc] = useState<PDFDocumentProxy>();
  const [outline, setOutline] = useState<Outline>([]);
  const [selectedOutline, setSelectedOutline] = useState<string>();
  const [page, setPage] = useState(1);
  const [pageInput, setPageInput] = useState("1");
  const [scale, setScale] = useState(1);
  const [sidebar, setSidebar] = useState(false);
  const [tab, setTab] = useState("outline");
  const [find, setFind] = useState(false);
  const [query, setQuery] = useState("");
  const [matches, setMatches] = useState({ current: 0, total: 0 });
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [password, setPassword] = useState("");
  const [unlock, setUnlock] = useState<{ submit: (value: string) => void; incorrect: boolean }>();
  useEffect(() => {
    if (!container.current || !pages.current) return;
    let active = true;
    const controller = new AbortController();
    let task: ReturnType<typeof getDocument> | undefined;
    setDoc(undefined);
    setError("");
    setUnlock(undefined);
    setOutline([]);
    setSelectedOutline(undefined);
    const bus = new EventBus();
    const links = new PDFLinkService({ eventBus: bus, externalLinkTarget: 2 });
    const finder = new PDFFindController({ eventBus: bus, linkService: links });
    const viewer = new PDFViewer({
      ...{ abortSignal: controller.signal },
      enablePermissions: true,
      enableAutoLinking: false,
      container: container.current,
      viewer: pages.current,
      eventBus: bus,
      linkService: links,
      findController: finder,
      annotationMode: AnnotationMode.ENABLE,
      annotationEditorMode: AnnotationEditorType.DISABLE,
      maxCanvasPixels: 16_777_216,
      // Do not downsample ordinary pages just because they extend beyond the display.
      // The absolute pixel limit still bounds large pages and extreme zoom levels.
      capCanvasAreaFactor: -1,
      enableDetailCanvas: true,
      imageResourcesPath: `${assetsRoot}images/`,
    });
    links.setViewer(viewer);
    runtime.current = { viewer, bus, links };
    bus.on("pagesinit", () => {
      viewer.currentScaleValue = getDocumentSettings().pdfZoom;
    });
    bus.on("pagechanging", ({ pageNumber }: { pageNumber: number }) => {
      setPage(pageNumber);
      setPageInput(String(pageNumber));
    });
    bus.on("scalechanging", ({ scale }: { scale: number }) => setScale(scale));
    const updateMatches = ({
      matchesCount,
    }: {
      matchesCount: { current: number; total: number };
    }) => {
      if (matchesCount) setMatches(matchesCount);
    };
    bus.on("updatefindmatchescount", updateMatches);
    bus.on("updatefindcontrolstate", updateMatches);
    async function openDocument() {
      // The opt-in persistent cache revalidates the document before returning its bytes.
      // Otherwise use range requests so opening a large PDF need not download it all.
      const useCache =
        getDocumentSettings().cacheEnabled &&
        new URL(url, location.origin).pathname.startsWith("/api/v1/files/");
      const source = useCache
        ? {
            data: new Uint8Array(
              await (await loadDocumentContent(file, url, controller.signal)).arrayBuffer(),
            ),
          }
        : { url, disableStream: true, disableAutoFetch: true, rangeChunkSize: 262144 };
      if (!active) return;
      task = getDocument({
        ...source,
        cMapUrl: `${assetsRoot}cmaps/`,
        cMapPacked: true,
        standardFontDataUrl: `${assetsRoot}standard_fonts/`,
        wasmUrl: `${assetsRoot}wasm/`,
        iccUrl: `${assetsRoot}iccs/`,
      });
      task.onPassword = (submit: (value: string) => void, reason: number) => {
        if (active) setUnlock({ submit, incorrect: reason === 2 });
      };
      const document = await task.promise;
      if (!active) return;
      setUnlock(undefined);
      links.setDocument(document);
      viewer.setDocument(document);
      setDoc(document);
      void document
        .getOutline()
        .then((items) => {
          if (active) setOutline(items || []);
        })
        .catch(() => {});
    }
    void openDocument().catch((reason: unknown) => {
      if (active) setError(reason instanceof Error ? reason.message : t("pdf.openFailed"));
    });
    return () => {
      active = false;
      runtime.current = null;
      viewer.setDocument(null);
      controller.abort();
      void task?.destroy().catch(() => {});
    };
  }, [url, attempt]);
  function goTo(value: number) {
    if (!doc || !runtime.current) return;
    if (Number.isInteger(value) && value >= 1 && value <= doc.numPages)
      runtime.current.viewer.currentPageNumber = value;
    else setPageInput(String(page));
  }
  function zoom(value: string) {
    if (!runtime.current || !doc) return;
    runtime.current.viewer.currentScaleValue = value;
    // Save explicit user choices, not transient scale changes from resizing or PDF destinations.
    updateDocumentSettings({ pdfZoom: value });
  }
  function rotate() {
    if (runtime.current && doc)
      runtime.current.viewer.pagesRotation = (runtime.current.viewer.pagesRotation + 90) % 360;
  }
  function search(value: string, again = false, previous = false) {
    runtime.current?.bus.dispatch("find", {
      source: null,
      type: again ? "again" : "",
      query: value,
      caseSensitive: false,
      entireWord: false,
      highlightAll: true,
      findPrevious: previous,
      matchDiacritics: false,
    });
  }
  useEffect(() => {
    function key(event: KeyboardEvent) {
      if (
        event.defaultPrevented ||
        (event.target instanceof Element &&
          event.target.closest('[data-slot="popover-dialog"],[role="menu"],[role="listbox"]'))
      )
        return;
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "f") {
        event.preventDefault();
        setFind(true);
      } else if (event.key === "Escape") {
        event.preventDefault();
        if (find) {
          setFind(false);
          runtime.current?.bus.dispatch("findbarclose", { source: null });
        } else if (sidebar) setSidebar(false);
        else onClose();
      } else if (
        !event.altKey &&
        !event.ctrlKey &&
        !event.metaKey &&
        !event.shiftKey &&
        ["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "PageUp", "PageDown"].includes(
          event.key,
        )
      ) {
        const target = event.target;
        const shell = container.current?.closest("[data-preview-shell]");
        if (
          !(target instanceof Element) ||
          !shell?.contains(target) ||
          target.closest(
            'input,textarea,select,[contenteditable="true"],[role="textbox"],[role="slider"],[role="tablist"],aside',
          )
        )
          return;
        const viewer = runtime.current?.viewer;
        if (!viewer?.pagesCount) return;
        event.preventDefault();
        if (["ArrowLeft", "ArrowUp", "PageUp"].includes(event.key)) viewer.previousPage();
        else viewer.nextPage();
      }
    }
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [find, sidebar, onClose]);
  return (
    <div
      data-pdf-reader
      data-reader-theme={resolvedTheme}
      data-pdf-brightness={pdfBrightness}
      className="pdf-reader flex h-full min-h-0 flex-col bg-background text-foreground"
      style={{ "--pdf-brightness": pdfBrightness / 100 } as CSSProperties}
    >
      <header
        data-pdf-header
        data-preview-chrome="top"
        className="flex h-16 shrink-0 items-center gap-2 border-b border-border bg-surface px-3 sm:px-5"
      >
        <Button isIconOnly variant="ghost" size="sm" aria-label={t("pdf.close")} onPress={onClose}>
          <CloseIcon />
        </Button>
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-semibold">{file.name}</p>
          <p className="text-xs text-muted">PDF · {formatBytes(file.size || 0)}</p>
        </div>
        <PreviewExpandButton />
        <Popover>
          <Button isIconOnly size="sm" variant="ghost" aria-label={t("pdf.brightness")}>
            <SunIcon />
          </Button>
          <Popover.Content placement="bottom end" className="w-64">
            <Popover.Dialog>
              <Popover.Heading>{t("pdf.brightnessAria")}</Popover.Heading>
              <PdfBrightnessSlider />
            </Popover.Dialog>
          </Popover.Content>
        </Popover>
        <a
          href={downloadUrl}
          download={file.name}
          aria-label={t("pdf.downloadOriginal")}
          className={buttonVariants({ variant: "ghost", size: "sm", isIconOnly: true })}
        >
          <DownloadIcon />
        </a>
      </header>
      <div
        data-pdf-toolbar
        data-preview-chrome="top"
        style={{ "--preview-chrome-offset": "4rem" } as CSSProperties}
        className="flex h-12 shrink-0 items-center justify-between gap-1 border-b border-border bg-surface px-1 sm:px-4"
      >
        <div className="flex items-center">
          <Button
            isIconOnly
            size="sm"
            variant={sidebar ? "secondary" : "ghost"}
            aria-label={t("pdf.toggleSidebar")}
            aria-pressed={sidebar}
            onPress={() => setSidebar(!sidebar)}
          >
            <SidebarIcon />
          </Button>
          <Button
            isIconOnly
            size="sm"
            variant={find ? "secondary" : "ghost"}
            aria-label={t("pdf.search")}
            onPress={() => setFind(!find)}
          >
            <SearchIcon />
          </Button>
        </div>
        <div className="flex items-center gap-1 text-xs tabular-nums">
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.prevPage")}
            isDisabled={page <= 1}
            onPress={() => goTo(page - 1)}
          >
            <LeftIcon />
          </Button>
          <Input
            aria-label={t("pdf.pageNumber")}
            inputMode="numeric"
            value={pageInput}
            onChange={(event) => setPageInput(event.target.value)}
            onBlur={() => goTo(Number(pageInput))}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                goTo(Number(pageInput));
                container.current?.focus({ preventScroll: true });
              }
            }}
            className="h-7 min-w-0 shrink-0 rounded-md px-1.5 py-0 text-center text-sm tabular-nums"
            style={{ width: `calc(${Math.max(2, String(doc?.numPages ?? 0).length)}ch + 1.5rem)` }}
          />
          <span className="shrink-0 whitespace-nowrap text-muted">/ {doc?.numPages || 0}</span>
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.nextPage")}
            isDisabled={!doc || page >= doc.numPages}
            onPress={() => goTo(page + 1)}
          >
            <RightIcon />
          </Button>
        </div>
        <div className="flex items-center">
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.zoomOut")}
            onPress={() => zoom(String(Math.max(0.25, scale / 1.2)))}
          >
            <ZoomOutIcon />
          </Button>
          <Dropdown>
            <Button size="sm" variant="ghost" aria-label={t("pdf.zoomOptions")}>
              {Math.round(scale * 100)}%
            </Button>
            <Dropdown.Popover>
              <Dropdown.Menu
                aria-label={t("pdf.zoomOptions")}
                onAction={(key) => (key === "rotate" ? rotate() : zoom(String(key)))}
              >
                <Dropdown.Item id="page-width">{t("pdf.fitWidth")}</Dropdown.Item>
                <Dropdown.Item id="page-fit">{t("pdf.fitPage")}</Dropdown.Item>
                {[0.5, 1, 1.25, 1.5, 2, 3].map((value) => (
                  <Dropdown.Item key={value} id={String(value)}>
                    {value * 100}%
                  </Dropdown.Item>
                ))}
                <Dropdown.Item id="rotate">{t("pdf.rotate")}</Dropdown.Item>
              </Dropdown.Menu>
            </Dropdown.Popover>
          </Dropdown>
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.zoomIn")}
            onPress={() => zoom(String(Math.min(8, scale * 1.2)))}
          >
            <ZoomInIcon />
          </Button>
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            className="hidden sm:flex"
            aria-label={t("pdf.rotate")}
            onPress={rotate}
          >
            <RotateIcon />
          </Button>
        </div>
      </div>
      {find && (
        <div
          data-pdf-findbar
          data-preview-chrome="top"
          style={{ "--preview-chrome-offset": "7rem" } as CSSProperties}
          className="flex shrink-0 items-center gap-1 border-b border-border bg-surface p-2"
        >
          <Input
            autoFocus
            aria-label={t("pdf.find")}
            placeholder={t("pdf.findPlaceholder")}
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              search(event.target.value);
            }}
            onKeyDown={(event) => {
              if (event.key === "Enter") search(query, true, event.shiftKey);
            }}
            className="max-w-sm"
          />
          <output className="whitespace-nowrap text-xs">
            {matches.current} / {matches.total}
          </output>
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.prevResult")}
            onPress={() => search(query, true, true)}
          >
            <LeftIcon />
          </Button>
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.nextResult")}
            onPress={() => search(query, true)}
          >
            <RightIcon />
          </Button>
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            aria-label={t("pdf.closeSearch")}
            onPress={() => {
              setFind(false);
              runtime.current?.bus.dispatch("findbarclose", { source: null });
            }}
          >
            <CloseIcon />
          </Button>
        </div>
      )}
      <div className="relative flex min-h-0 flex-1">
        {sidebar && doc && (
          <aside
            className="absolute inset-y-0 left-0 z-20 flex w-[min(19rem,85vw)] flex-col border-r border-border bg-surface sm:relative sm:shrink-0"
            aria-label={t("pdf.docNav")}
          >
            <Tabs
              selectedKey={tab}
              onSelectionChange={(key) => setTab(String(key))}
              className="flex min-h-0 flex-1 flex-col"
            >
              <Tabs.ListContainer className="shrink-0 border-b border-border px-3 py-2">
                <Tabs.List aria-label={t("pdf.sidebarAria")} className="w-full rounded-md">
                  <Tabs.Tab id="outline">{t("pdf.tabOutline")}</Tabs.Tab>
                  <Tabs.Tab id="pages">{t("pdf.tabPages")}</Tabs.Tab>
                </Tabs.List>
              </Tabs.ListContainer>
              <Tabs.Panel id="outline" className="min-h-0 flex-1 overflow-auto px-2 py-2">
                {outline.length ? (
                  <OutlineItems
                    items={outline}
                    selected={selectedOutline}
                    navigate={(dest, id) => {
                      setSelectedOutline(id);
                      void runtime.current?.links.goToDestination(dest);
                      if (window.innerWidth < 640) setSidebar(false);
                      container.current?.focus({ preventScroll: true });
                    }}
                  />
                ) : (
                  <p className="p-4 text-xs text-muted">{t("pdf.noOutline")}</p>
                )}
              </Tabs.Panel>
              <Tabs.Panel id="pages" className="min-h-0 flex-1 overflow-hidden">
                {tab === "pages" && (
                  <ThumbnailList
                    doc={doc}
                    page={page}
                    navigate={(number) => {
                      goTo(number);
                      if (window.innerWidth < 640) setSidebar(false);
                      container.current?.focus({ preventScroll: true });
                    }}
                  />
                )}
              </Tabs.Panel>
            </Tabs>
          </aside>
        )}
        <div className="pdf-stage relative min-w-0 flex-1 bg-muted-background">
          {/* biome-ignore lint/a11y/useSemanticElements: PDF.js requires a DIV scroll container */}
          <div
            ref={container}
            className="absolute inset-0 overflow-auto"
            role="region"
            aria-label={t("pdf.docAria")}
            // biome-ignore lint/a11y/noNoninteractiveTabindex: keyboard-accessible document scroll region
            tabIndex={0}
          >
            <div ref={pages} className="pdfViewer" data-pdf-page-content />
          </div>
          {!doc && (
            <div className="absolute inset-0 grid place-items-center bg-background">
              {unlock ? (
                <form
                  className="flex w-72 flex-col gap-3"
                  onSubmit={(event) => {
                    event.preventDefault();
                    unlock.submit(password);
                    setPassword("");
                  }}
                >
                  <h2 className="font-semibold">{t("pdf.protected")}</h2>
                  <p className="text-sm text-muted">
                    {t(unlock.incorrect ? "pdf.badPassword" : "pdf.needPassword")}
                  </p>
                  <Input
                    type="password"
                    aria-label={t("pdf.passwordAria")}
                    value={password}
                    onChange={(event) => setPassword(event.target.value)}
                  />
                  <Button type="submit">{t("pdf.unlock")}</Button>
                </form>
              ) : error ? (
                <div role="alert" className="text-center">
                  <p>{t("pdf.unable")}</p>
                  <p className="text-sm text-muted">{error}</p>
                  <Button onPress={() => setAttempt((value) => value + 1)}>{t("pdf.retry")}</Button>
                </div>
              ) : (
                <Spinner aria-label={t("pdf.loadingPdf")} />
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

type OutlineNavigate = (dest: NonNullable<Outline[number]["dest"]>, id: string) => void;

function OutlineItems({
  items,
  navigate,
  selected,
  depth = 0,
  prefix = "",
}: {
  items: Outline;
  navigate: OutlineNavigate;
  selected?: string;
  depth?: number;
  prefix?: string;
}) {
  return (
    <div className={depth > 0 && depth <= 5 ? "ml-3 border-l border-border/70 pl-1" : "min-w-0"}>
      {items.map((item, i) => {
        const id = `${prefix}/${i}`;
        return (
          <OutlineItem
            key={id}
            id={id}
            item={item}
            navigate={navigate}
            selected={selected}
            depth={depth}
          />
        );
      })}
    </div>
  );
}

function OutlineItem({
  id,
  item,
  navigate,
  selected,
  depth,
}: {
  id: string;
  item: Outline[number];
  navigate: OutlineNavigate;
  selected?: string;
  depth: number;
}) {
  const { t } = useAppLocale();
  const [expanded, setExpanded] = useState(true);
  const hasChildren = item.items.length > 0;
  const title = item.title || t("pdf.untitled");
  return (
    <div className="min-w-0">
      <div
        data-pdf-outline-row
        data-depth={depth}
        data-selected={selected === id}
        className="pdf-outline-row"
      >
        {hasChildren ? (
          <Button
            isIconOnly
            size="sm"
            variant="ghost"
            className="pdf-outline-toggle"
            aria-expanded={expanded}
            aria-label={t(expanded ? "pdf.collapseSection" : "pdf.expandSection", { title })}
            onPress={() => setExpanded((value) => !value)}
          >
            <RightIcon className={expanded ? "rotate-90" : ""} />
          </Button>
        ) : (
          <span aria-hidden="true" className="w-6 shrink-0" />
        )}
        <Button
          variant="ghost"
          size="sm"
          className="pdf-outline-label"
          isDisabled={!item.dest && !hasChildren}
          onPress={() => {
            if (item.dest) navigate(item.dest, id);
            else if (hasChildren) setExpanded((value) => !value);
          }}
        >
          <span className="min-w-0 truncate" title={title}>
            {title}
          </span>
        </Button>
      </div>
      {expanded && hasChildren && (
        <OutlineItems
          items={item.items}
          navigate={navigate}
          selected={selected}
          depth={depth + 1}
          prefix={id}
        />
      )}
    </div>
  );
}

const THUMBNAIL_HEIGHT = 200;
function ThumbnailList({
  doc,
  page,
  navigate,
}: {
  doc: PDFDocumentProxy;
  page: number;
  navigate: (page: number) => void;
}) {
  const { t } = useAppLocale();
  const scroll = useRef<HTMLDivElement>(null);
  const [viewport, setViewport] = useState({ top: (page - 1) * THUMBNAIL_HEIGHT, height: 600 });
  useEffect(() => {
    const element = scroll.current;
    if (!element) return;
    const measure = () => setViewport({ top: element.scrollTop, height: element.clientHeight });
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    measure();
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    const element = scroll.current;
    if (!element) return;
    const top = (page - 1) * THUMBNAIL_HEIGHT;
    if (
      top < element.scrollTop ||
      top + THUMBNAIL_HEIGHT > element.scrollTop + element.clientHeight
    ) {
      element.scrollTop = Math.max(0, top - (element.clientHeight - THUMBNAIL_HEIGHT) / 2);
    }
    setViewport({ top: element.scrollTop, height: element.clientHeight });
  }, [page]);
  const start = Math.max(0, Math.floor(viewport.top / THUMBNAIL_HEIGHT) - 2);
  const end = Math.min(
    doc.numPages,
    Math.ceil((viewport.top + viewport.height) / THUMBNAIL_HEIGHT) + 2,
  );
  return (
    <div
      ref={scroll}
      className="h-full overflow-auto"
      onScroll={(event) =>
        setViewport({
          top: event.currentTarget.scrollTop,
          height: event.currentTarget.clientHeight,
        })
      }
    >
      <div className="relative" style={{ height: doc.numPages * THUMBNAIL_HEIGHT }}>
        <div className="absolute inset-x-0" style={{ top: start * THUMBNAIL_HEIGHT }}>
          {Array.from({ length: Math.max(0, end - start) }, (_, index) => start + index + 1).map(
            (number) => (
              <Thumbnail
                key={number}
                doc={doc}
                page={number}
                selected={page === number}
                label={t("pdf.goToPage", { page: number })}
                onPress={() => navigate(number)}
              />
            ),
          )}
        </div>
      </div>
    </div>
  );
}

function Thumbnail({
  doc,
  page,
  selected,
  label,
  onPress,
}: {
  doc: PDFDocumentProxy;
  page: number;
  selected: boolean;
  label: string;
  onPress: () => void;
}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const node = canvas.current;
    if (!node) return;
    let active = true;
    let visible = false;
    let generation = 0;
    let task: ReturnType<Awaited<ReturnType<PDFDocumentProxy["getPage"]>>["render"]> | undefined;
    const observer = new IntersectionObserver(
      (entries) => {
        visible = entries.some((entry) => entry.isIntersecting);
        const request = ++generation;
        if (!visible) {
          task?.cancel();
          task = undefined;
          node.width = 0;
          node.height = 0;
          return;
        }
        void doc
          .getPage(page)
          .then((pdfPage) => {
            if (!active || !visible || request !== generation || task || !node.isConnected) return;
            const viewport = pdfPage.getViewport({ scale: 1 });
            const small = pdfPage.getViewport({
              scale: Math.min(120 / viewport.width, 152 / viewport.height),
            });
            node.width = Math.ceil(small.width);
            node.height = Math.ceil(small.height);
            task = pdfPage.render({ canvas: node, viewport: small });
            void task.promise.catch(() => {});
          })
          .catch(() => {});
      },
      { rootMargin: "200px" },
    );
    observer.observe(node);
    return () => {
      active = false;
      observer.disconnect();
      task?.cancel();
    };
  }, [doc, page]);
  return (
    <Button
      variant="ghost"
      aria-label={label}
      aria-current={selected ? "page" : undefined}
      onPress={onPress}
      className="flex h-[200px] w-full flex-col items-center justify-center gap-2 rounded-none p-2 text-xs"
    >
      <span
        className={
          "grid h-40 w-32 place-items-center rounded border bg-white " +
          (selected ? "border-accent ring-2 ring-accent" : "border-border")
        }
      >
        <canvas ref={canvas} className="max-h-[152px] max-w-[120px]" />
      </span>
      <span>{page}</span>
    </Button>
  );
}
