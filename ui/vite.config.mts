import path from "node:path";
import { readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import type { Plugin } from "vite";
import babel from "@rolldown/plugin-babel";
import tailwindcss from "@tailwindcss/vite";
import { tanstackRouter } from "@tanstack/router-plugin/vite";
import react, { reactCompilerPreset } from "@vitejs/plugin-react";
import Icons from "unplugin-icons/vite";
import { defineConfig } from "vite";

function foliatePatches() {
  return {
    name: "foliate-patches",
    enforce: "pre" as const,
    transform(code: string, id: string) {
      if (id.includes("/foliate-js/view.js")) {
        return code.replace(
          `    else if (await isPDF(file)) {
        const { makePDF } = await import('./pdf.js')
        book = await makePDF(file)
    }`,
          `    else if (await isPDF(file)) {
        throw new UnsupportedTypeError('PDF files use the Teldrive PDF reader')
    }`,
        );
      }
      if (id.includes("/foliate-js/paginator.js")) {
        let patched = code.replace(
          "#observer = new ResizeObserver(() => this.expand())",
          "#observer = new ResizeObserver(entries => { if (entries.some(entry => entry.target.isConnected)) this.expand() })",
        );
        patched = patched.replace(
          "#observer = new ResizeObserver(() => this.render())",
          "#observer = new ResizeObserver(entries => { if (entries.some(entry => entry.target.isConnected)) this.render() })",
        );
        patched = patched.replace(
          "    render(layout) {\n        if (!layout) return",
          "    render(layout) {\n        if (!layout || !this.document) return",
        );
        patched = patched.replace(
          "    render() {\n        if (!this.#view) return",
          "    render() {\n        if (!this.#view?.document) return",
        );
        return patched;
      }
    },
  };
}

function pdfAssets(): Plugin {
  const require = createRequire(import.meta.url);
  const root = path.dirname(require.resolve("pdfjs-dist/package.json"));
  const { version } = require("pdfjs-dist/package.json") as { version: string };
  const dirs = ["cmaps", "standard_fonts", "wasm", "iccs", "web/images"];
  const assets = new Map<string, string>();
  for (const dir of dirs) {
    for (const name of readdirSync(path.join(root, dir), { withFileTypes: true })) {
      if (name.isFile())
        assets.set(
          `pdf-assets/${version}/${dir.replace("web/", "")}/${name.name}`,
          path.join(root, dir, name.name),
        );
    }
  }
  return {
    name: "local-pdf-assets",
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const asset = assets.get((req.url || "").split("?")[0].slice(1));
        if (!asset) return next();
        res.setHeader(
          "Content-Type",
          asset.endsWith(".wasm")
            ? "application/wasm"
            : asset.endsWith(".svg")
              ? "image/svg+xml"
              : "application/octet-stream",
        );
        res.end(readFileSync(asset));
      });
    },
    generateBundle() {
      for (const [fileName, asset] of assets)
        this.emitFile({ type: "asset", fileName, source: readFileSync(asset) });
    },
  };
}
export default defineConfig(() => {
  const backendAddress = process.env.TELDRIVE_HTTP_ADDRESS ?? "127.0.0.1:8080";
  const backendHost = backendAddress.startsWith("0.0.0.0:")
    ? `127.0.0.1:${backendAddress.slice("0.0.0.0:".length)}`
    : backendAddress;

  return {
    define: {
      "import.meta.env.VITE_APP_VERSION": JSON.stringify(process.env.VERSION?.trim() || "dev"),
    },
    plugins: [
      foliatePatches(),
      pdfAssets(),
      tanstackRouter(),
      react(),
      babel({ presets: [reactCompilerPreset()] }),
      tailwindcss(),
      Icons({
        compiler: "jsx",
        jsx: "react",
        autoInstall: true,
        iconCustomizer(_1, _2, props) {
          props.width = "1.25rem";
          props.height = "1.25rem";
          props.className = "pointer-events-none";
        },
      }),
    ],
    resolve: {
      dedupe: ["react", "react-dom"],
      alias: {
        "@": path.resolve(import.meta.dirname, "./src"),
      },
    },
    optimizeDeps: {
      exclude: ["foliate-js"],
      // Prebundle lazy preview dependencies to avoid a development-server reload on first use.
      include: [
        "mediabunny",
        "@mediabunny/ac3",
        "monaco-editor",
        "pdfjs-dist",
        "pdfjs-dist/web/pdf_viewer.mjs",
      ],
    },
    server: {
      cors: true,
      proxy: {
        "/api": {
          target: `http://${backendHost}`,
        },
      },
    },
  };
});
