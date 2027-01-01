import { Suspense, use } from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { VideoPlayer } from "../../../src/components/video-player";
import { DEFAULT_CAPTION_SETTINGS } from "../../../src/lib/media/subtitle-parser";

let root: Root;
let container: HTMLDivElement;
let release: () => void;

function PendingSibling({ pending }: { pending: Promise<void> }) {
  use(pending);
  return null;
}

export function mount(src: string) {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  flushSync(() =>
    root.render(
      <Suspense fallback={<div data-suspended-player>Loading</div>}>
        <VideoPlayer
          src={src}
          title="Suspended video"
          autoPlay
          lang="en"
          captionSettings={DEFAULT_CAPTION_SETTINGS}
          embeddedTracks={false}
        />
        <PendingSibling pending={pending} />
      </Suspense>,
    ),
  );
}

export function reveal() {
  release();
}

export function unmount() {
  flushSync(() => root.unmount());
  container.remove();
}
