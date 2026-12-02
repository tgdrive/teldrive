import { useEffect, useRef, useState } from "react";
import type { FileEntry } from "@/api/types";
import { fileContentUrl } from "./download";
import { FileTypeIcon } from "./file-type-icon";

export function supportsGridImage(file: FileEntry) {
  if (file.kind !== "file" || file.status !== "active") return false;
  const mime = file.mimeType?.toLowerCase().split(";", 1)[0];
  return (
    ["image/jpeg", "image/png", "image/webp", "image/heic", "image/heif"].includes(mime ?? "") ||
    /\.(jpe?g|png|webp|heic|heif)$/i.test(file.name)
  );
}

// The parent keys this component by content generation: recycled virtual rows
// must never retain another file's loaded or failed image state.
export function GridImage({ file, width }: { file: FileEntry; width: number }) {
  const container = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  const [failed, setFailed] = useState(false);
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    const element = container.current;
    if (!element) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setVisible(true);
          observer.disconnect();
        }
      },
      { root: element.closest("[data-file-collection]"), rootMargin: "160px 0px" },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const url = `${fileContentUrl(file)}?w=${width}&q=80&v=${file.generation}`;
  const highDpiUrl = `${fileContentUrl(file)}?w=${width * 2}&q=80&v=${file.generation}`;
  return (
    <div ref={container} className="relative flex size-full items-center justify-center">
      {!loaded && <FileTypeIcon file={file} className="size-12" />}
      {visible && !failed && (
        <img
          src={url}
          srcSet={`${url} 1x, ${highDpiUrl} 2x`}
          alt=""
          draggable={false}
          decoding="async"
          onLoad={() => setLoaded(true)}
          onError={() => {
            setFailed(true);
            setLoaded(false);
          }}
          className={`pointer-events-none absolute inset-0 size-full object-contain transition-opacity duration-200 ease-out motion-reduce:transition-none ${loaded ? "opacity-100" : "opacity-0"}`}
        />
      )}
    </div>
  );
}
