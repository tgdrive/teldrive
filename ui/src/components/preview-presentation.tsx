import { Button } from "@heroui/react";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from "react";
import { useAppLocale } from "@/lib/locale";
import RestoreIcon from "~icons/gravity-ui/chevrons-collapse-up-right";
import ExpandIcon from "~icons/gravity-ui/chevrons-expand-up-right";

const chromeSelector = "[data-preview-chrome]";
const interactive =
  'button,a,input,textarea,select,video,audio,[role="button"],[role="slider"],[contenteditable="true"],.media-skin,[data-preview-chrome]';
const SCROLLBAR_GUTTER = 12;
const TAP_SLOP = 10;
type Point = { x: number; y: number };

function pointerPoint(event: PointerEvent): Point {
  let x = event.clientX;
  let y = event.clientY;
  // Foliate forwards pointer events from same-origin publication frames.
  let view = event.view;
  while (view && view !== window) {
    const frame = view.frameElement;
    if (!frame) break;
    const bounds = frame.getBoundingClientRect();
    x += bounds.left + frame.clientLeft;
    y += bounds.top + frame.clientTop;
    view = frame.ownerDocument.defaultView;
  }
  return { x, y };
}

function usePresentationState() {
  const root = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [visible, setVisible] = useState(true);
  const expandedRef = useRef(false);
  const visibleRef = useRef(true);
  const pointer = useRef<Point | undefined>(undefined);
  const touch = useRef<{ id: number; point: Point; visible: boolean } | undefined>(undefined);
  const keyboard = useRef(false);
  const touchInput = useRef(false);
  // Explicit hiding requires a new entry into a reveal region, not a
  // pointer event retargeted by the disappearing overlay.
  const reenter = useRef(false);

  const show = useCallback((value: boolean) => {
    if (visibleRef.current === value) return;
    visibleRef.current = value;
    setVisible(value);
  }, []);

  const overChrome = useCallback((point: Point) => {
    const element = root.current;
    if (!element) return false;
    const bounds = element.getBoundingClientRect();
    if (point.x >= bounds.right - SCROLLBAR_GUTTER) return false;
    for (const chrome of element.querySelectorAll(chromeSelector)) {
      const rect = chrome.getBoundingClientRect();
      if (
        point.x >= rect.left &&
        point.x < rect.right &&
        point.y >= rect.top &&
        point.y < rect.bottom
      )
        return true;
    }
    return false;
  }, []);

  const hasOverlay = useCallback(() => {
    const element = root.current;
    if (!element) return false;
    if (
      element.querySelector(
        '[data-preview-chrome] [aria-expanded="true"],[data-pdf-findbar],.monaco-editor .find-widget.visible',
      )
    )
      return true;
    const active = document.activeElement;
    const dialog = active?.closest('[role="dialog"],[role="menu"],[role="listbox"]');
    return Boolean(
      dialog && dialog !== element && (element.contains(dialog) || !element.contains(active)),
    );
  }, []);

  const hide = useCallback(() => {
    keyboard.current = false;
    reenter.current = true;
    show(false);
  }, [show]);

  const activity = useCallback(() => {
    // Explicit keyboard requests are not equivalent to mouse activity.
    keyboard.current = true;
    reenter.current = false;
    show(true);
  }, [show]);

  const readingScroll = useCallback(() => {
    touch.current = undefined;
    if (expandedRef.current && !hasOverlay()) hide();
  }, [hasOverlay, hide]);

  const documentScrolled = useCallback(() => {
    if (!expandedRef.current || !visibleRef.current || keyboard.current) return;
    if (!pointer.current || !overChrome(pointer.current)) readingScroll();
  }, [overChrome, readingScroll]);

  const restore = useCallback(() => {
    if (!expandedRef.current) return false;
    expandedRef.current = false;
    setExpanded(false);
    keyboard.current = false;
    reenter.current = false;
    show(true);
    return true;
  }, [show]);

  const toggle = useCallback(() => {
    if (restore()) return;
    expandedRef.current = true;
    setExpanded(true);
    hide();
  }, [hide, restore]);

  const pointerDown = useCallback(
    (event: PointerEvent) => {
      if (!expandedRef.current) return;
      const point = pointerPoint(event);
      pointer.current = point;
      keyboard.current = false;
      touchInput.current = event.pointerType === "touch";
      if (event.pointerType === "touch") {
        if (!event.isPrimary) {
          touch.current = undefined;
          return;
        }
        touch.current = { id: event.pointerId, point, visible: visibleRef.current };
      } else if (!overChrome(point) && !hasOverlay()) hide();
    },
    [hasOverlay, hide, overChrome],
  );

  const pointerMove = useCallback(
    (event: PointerEvent) => {
      if (!expandedRef.current) return;
      const point = pointerPoint(event);
      if (event.pointerType === "touch") {
        const start = touch.current;
        if (start && Math.hypot(point.x - start.point.x, point.y - start.point.y) >= TAP_SLOP)
          readingScroll();
        return;
      }
      touchInput.current = false;
      const previous = pointer.current;
      pointer.current = point;
      if (previous?.x === point.x && previous.y === point.y) return;
      if (event.buttons !== 0 || hasOverlay()) return;
      keyboard.current = false;
      if (!overChrome(point)) {
        reenter.current = false;
        show(false);
      } else if (!reenter.current || (previous && !overChrome(previous))) {
        reenter.current = false;
        show(true);
      }
    },
    [hasOverlay, overChrome, readingScroll, show],
  );

  const pointerCancel = useCallback(() => {
    touch.current = undefined;
  }, []);

  const pointerUp = useCallback(
    (event: PointerEvent) => {
      const start = touch.current;
      touch.current = undefined;
      if (
        !expandedRef.current ||
        event.pointerType !== "touch" ||
        !start ||
        start.id !== event.pointerId
      )
        return;
      const point = pointerPoint(event);
      if (
        Math.hypot(point.x - start.point.x, point.y - start.point.y) >= TAP_SLOP ||
        ((event.target as Element | null)?.closest?.(interactive) &&
          (start.visible || !overChrome(point))) ||
        hasOverlay()
      )
        return;
      if (start.visible) hide();
      else {
        reenter.current = false;
        show(true);
      }
    },
    [hasOverlay, hide, overChrome, show],
  );

  useEffect(() => {
    function keydown(event: KeyboardEvent) {
      if (!expandedRef.current || event.defaultPrevented || document.fullscreenElement) return;
      if (event.key === "Escape") {
        if (hasOverlay()) return;
        event.preventDefault();
        event.stopImmediatePropagation();
        restore();
        return;
      }
      if (
        event.key === "Tab" ||
        ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "f")
      ) {
        activity();
      } else if (
        !event.altKey &&
        !event.ctrlKey &&
        !event.metaKey &&
        ["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(event.key) &&
        !(event.target instanceof Element && event.target.closest(interactive))
      ) {
        readingScroll();
      }
    }
    window.addEventListener("keydown", keydown, true);
    return () => window.removeEventListener("keydown", keydown, true);
  }, [activity, hasOverlay, readingScroll, restore]);

  return {
    expanded,
    toggle,
    restore,
    activity,
    readingScroll,
    pointerDown,
    pointerMove,
    pointerUp,
    pointerCancel,
    rootProps: {
      ref: root,
      "data-preview-shell": "",
      "data-preview-expanded": expanded,
      "data-preview-controls": visible || !expanded,
      onPointerMoveCapture: (event: React.PointerEvent) => pointerMove(event.nativeEvent),
      onPointerEnter: (event: React.PointerEvent) => pointerMove(event.nativeEvent),
      onPointerLeave: (event: React.PointerEvent) => {
        if (
          event.pointerType !== "touch" &&
          expandedRef.current &&
          !keyboard.current &&
          !hasOverlay()
        ) {
          pointer.current = undefined;
          reenter.current = false;
          show(false);
        }
      },
      onPointerDownCapture: (event: React.PointerEvent) => pointerDown(event.nativeEvent),
      onPointerUpCapture: (event: React.PointerEvent) => pointerUp(event.nativeEvent),
      onPointerCancelCapture: pointerCancel,
      onWheelCapture: (event: React.WheelEvent) => {
        if (
          root.current?.contains(event.target as Node) &&
          !(event.target as Element).closest(chromeSelector)
        )
          readingScroll();
      },
      onScrollCapture: (event: React.UIEvent) => {
        if (
          root.current?.contains(event.target as Node) &&
          !(event.target as Element).closest(chromeSelector)
        )
          documentScrolled();
      },
      onFocusCapture: (event: React.FocusEvent) => {
        if (!expandedRef.current || hasOverlay()) return;
        if (keyboard.current && event.target.closest(chromeSelector)) show(true);
        else if (
          visibleRef.current &&
          !keyboard.current &&
          !touchInput.current &&
          pointer.current &&
          !overChrome(pointer.current)
        )
          show(false);
      },
    },
  };
}

const PresentationContext = createContext<ReturnType<typeof usePresentationState> | null>(null);

type Navigation = { index: number; count: number; previous: () => void; next: () => void };
const NavigationContext = createContext<Navigation | undefined>(undefined);
export function PreviewPresentation({
  children,
  navigation,
}: {
  children: ReactNode;
  navigation?: Navigation;
}) {
  const value = usePresentationState();
  useEffect(() => {
    if (!navigation) return;
    function key(event: KeyboardEvent) {
      if (
        event.defaultPrevented ||
        !event.altKey ||
        event.ctrlKey ||
        event.metaKey ||
        event.shiftKey
      )
        return;
      if (
        event.target instanceof Element &&
        event.target.closest("input,textarea,select,[contenteditable=true],.monaco-editor")
      )
        return;
      if (event.key === "ArrowLeft" && navigation!.index > 0) {
        event.preventDefault();
        navigation!.previous();
      }
      if (event.key === "ArrowRight" && navigation!.index < navigation!.count - 1) {
        event.preventDefault();
        navigation!.next();
      }
    }
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [navigation]);
  return (
    <NavigationContext value={navigation}>
      <PresentationContext value={value}>{children}</PresentationContext>
    </NavigationContext>
  );
}
function PreviewNavigation() {
  const navigation = useContext(NavigationContext);
  const { t } = useAppLocale();
  if (!navigation || navigation.count < 2) return null;
  return (
    <div className="flex shrink-0 items-center gap-0.5">
      <Button
        isIconOnly
        size="sm"
        variant="ghost"
        aria-label={t("preview.previousFile")}
        isDisabled={navigation.index === 0}
        onPress={navigation.previous}
      >
        <span aria-hidden="true" className="text-xl leading-none">
          ‹
        </span>
      </Button>
      <span className="hidden text-xs tabular-nums text-muted sm:inline">
        {navigation.index + 1} / {navigation.count}
      </span>
      <Button
        isIconOnly
        size="sm"
        variant="ghost"
        aria-label={t("preview.nextFile")}
        isDisabled={navigation.index === navigation.count - 1}
        onPress={navigation.next}
      >
        <span aria-hidden="true" className="text-xl leading-none">
          ›
        </span>
      </Button>
    </div>
  );
}

export function usePreviewPresentation() {
  const value = useContext(PresentationContext);
  if (!value) throw new Error("PreviewPresentation is required");
  return value;
}

export function PreviewExpandButton() {
  const { t } = useAppLocale();
  const { expanded, toggle } = usePreviewPresentation();
  return (
    <>
      <PreviewNavigation />
      <Button
        isIconOnly
        size="sm"
        variant="ghost"
        aria-label={t(expanded ? "preview.restore" : "preview.expand")}
        aria-pressed={expanded}
        onPress={toggle}
      >
        {expanded ? <RestoreIcon className="size-4" /> : <ExpandIcon className="size-4" />}
      </Button>
    </>
  );
}
