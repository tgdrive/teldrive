import { useEffect, useRef, useState } from "react";
import * as monaco from "monaco-editor";
import EditorWorker from "monaco-editor/editor/editor.worker.js?worker";
import JsonWorker from "monaco-editor/language/json/json.worker.js?worker";
import CssWorker from "monaco-editor/language/css/css.worker.js?worker";
import HtmlWorker from "monaco-editor/language/html/html.worker.js?worker";
import TsWorker from "monaco-editor/language/typescript/ts.worker.js?worker";
import { Spinner } from "@heroui/react";
import { useAppLocale } from "@/lib/locale";
import { useTheme } from "@/lib/theme";

const limit = 1_000_000;
const languages: Record<string, string> = {
  js: "javascript",
  jsx: "javascript",
  ts: "typescript",
  tsx: "typescript",
  py: "python",
  rs: "rust",
  sh: "shell",
  bash: "shell",
  yml: "yaml",
  md: "markdown",
  cs: "csharp",
  rb: "ruby",
  kt: "kotlin",
  kts: "kotlin",
  c: "c",
  h: "c",
  cc: "cpp",
  cpp: "cpp",
  hpp: "cpp",
  txt: "plaintext",
};

self.MonacoEnvironment = {
  getWorker: (_moduleId, label) => {
    if (label === "json") return new JsonWorker();
    if (label === "css" || label === "scss" || label === "less") return new CssWorker();
    if (label === "html" || label === "handlebars" || label === "razor") return new HtmlWorker();
    if (label === "typescript" || label === "javascript") return new TsWorker();
    return new EditorWorker();
  },
};

export function CodeReader({ url, name, size }: { url: string; name: string; size?: number }) {
  const { t } = useAppLocale();
  const { resolvedTheme } = useTheme();
  const container = useRef<HTMLDivElement>(null);
  const [error, setError] = useState(false);
  const [loading, setLoading] = useState(true);
  useEffect(() => {
    monaco.editor.setTheme(resolvedTheme === "dark" ? "vs-dark" : "vs");
  }, [resolvedTheme]);
  useEffect(() => {
    const controller = new AbortController();
    let editor: monaco.editor.IStandaloneCodeEditor | undefined;
    let model: monaco.editor.ITextModel | undefined;
    async function load() {
      const response = await fetch(url, {
        signal: controller.signal,
        headers: size === 0 ? undefined : { Range: `bytes=0-${limit - 1}` },
      });
      if (!response.ok) throw new Error(String(response.status));
      const reader = response.body?.getReader();
      if (!reader) throw new Error("Missing response body");
      const decoder = new TextDecoder();
      let value = "";
      let remaining = limit;
      try {
        while (remaining > 0) {
          const chunk = await reader.read();
          if (chunk.done) break;
          const bytes = chunk.value.subarray(0, remaining);
          remaining -= bytes.length;
          value += decoder.decode(bytes, { stream: true });
        }
        value += decoder.decode();
      } finally {
        await reader.cancel();
      }
      if (controller.signal.aborted || !container.current) return;
      const extension = name.toLowerCase().split(".").pop() || "";
      const language =
        languages[extension] ||
        monaco.languages.getLanguages().find((item) => item.extensions?.includes(`.${extension}`))
          ?.id ||
        "plaintext";
      model = monaco.editor.createModel(value, language);
      editor = monaco.editor.create(container.current, {
        model,
        readOnly: true,
        domReadOnly: true,
        automaticLayout: true,
        minimap: { enabled: false },
        fontSize: 14,
        scrollBeyondLastLine: false,
        wordWrap: language === "plaintext" ? "on" : "off",
        renderLineHighlight: "none",
        folding: true,
        glyphMargin: false,
        padding: { top: 12, bottom: 12 },
        links: false,
      });
      setLoading(false);
    }
    void load().catch(() => {
      if (!controller.signal.aborted) {
        setError(true);
        setLoading(false);
      }
    });
    return () => {
      controller.abort();
      editor?.dispose();
      model?.dispose();
    };
  }, [url, name, size]);
  return (
    <div className="relative flex h-full min-h-0 flex-col">
      {size !== undefined && size > limit && (
        <div className="shrink-0 border-b border-border px-4 py-2 text-xs text-muted">
          {t("preview.codeTruncated")}
        </div>
      )}
      <div ref={container} className="min-h-0 w-full flex-1" />
      {loading && (
        <div className="absolute inset-0 grid place-items-center bg-background">
          <Spinner aria-label={t("preview.loadingDoc")} />
        </div>
      )}
      {error && (
        <div role="alert" className="absolute inset-0 grid place-items-center bg-background">
          {t("preview.failed")}
        </div>
      )}
    </div>
  );
}
