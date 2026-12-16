import { readFileSync } from "node:fs";
import { expect, type Page, type Route, test } from "@playwright/test";
import { strToU8, zipSync } from "fflate";
import { installPreferencesApi } from "./fixtures/preferences";
import { makeLargePdf } from "./fixtures/viewers/large-pdf";

const now = "2026-08-01T12:00:00Z";
const pdfId = "71111111-1111-4111-8111-111111111111";
const epubId = "72222222-2222-4222-8222-222222222222";
const pdf = readFileSync(new URL("./fixtures/viewers/sample.pdf", import.meta.url));
const epub = makeEpub();
const files = [
  file(pdfId, "reader-sample.pdf", "application/pdf", pdf.byteLength),
  file(epubId, "reader-sample.epub", "application/epub+zip", epub.byteLength),
];
type StateWrite = { fileId: string; body: Record<string, unknown> };

function file(id: string, name: string, mimeType: string, size: number) {
  return {
    id,
    name,
    kind: "file",
    status: "active",
    generation: 1,
    mimeType,
    size,
    modTime: now,
    createdAt: now,
    updatedAt: now,
    encryption: true,
  };
}

function makeEpub() {
  const fixture = (path: string) =>
    readFileSync(new URL(`./fixtures/viewers/epub-src/${path}`, import.meta.url));
  return Buffer.from(
    zipSync({
      mimetype: [strToU8("application/epub+zip"), { level: 0 }],
      "META-INF/container.xml": fixture("META-INF/container.xml"),
      "OEBPS/content.opf": fixture("OEBPS/content.opf"),
      "OEBPS/nav.xhtml": fixture("OEBPS/nav.xhtml"),
      "OEBPS/chapter-one.xhtml": fixture("OEBPS/chapter-one.xhtml"),
      "OEBPS/chapter-two.xhtml": fixture("OEBPS/chapter-two.xhtml"),
    }),
  );
}

async function installViewerApi(page: Page, writes: StateWrite[]) {
  await page.route("**/api/v1/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace(/^\/api/, "");
    const method = request.method();
    if (path === "/v1/me")
      return route.fulfill({
        json: {
          userId: 1,
          displayName: "Reader",
          premium: true,
          role: "user",
          capabilities: ["files.read", "files.write", "files.share"],
          createdAt: now,
        },
      });
    if (path === "/v1/files" && method === "GET") return route.fulfill({ json: { items: files } });
    if (path === "/v1/files/statistics/drive")
      return route.fulfill({
        json: {
          totalFiles: 2,
          totalFolders: 0,
          totalBytes: pdf.byteLength + epub.byteLength,
          trashedFiles: 0,
          activeShares: 0,
          openUploads: 0,
        },
      });
    const content = path.match(/^\/v1\/files\/([^/]+)\/content(?:\/[^/]+)?$/)?.[1];
    if (content === pdfId)
      return route.fulfill({
        body: pdf,
        contentType: "application/pdf",
        headers: new URL(request.url()).searchParams.has("download")
          ? { "content-disposition": 'attachment; filename="reader-sample.pdf"' }
          : {},
      });
    if (content === epubId)
      return route.fulfill({ body: epub, contentType: "application/epub+zip" });
    const state = path.match(/^\/v1\/files\/([^/]+)\/view-state$/)?.[1];
    if (state && method === "GET") return route.fulfill({ status: 204 });
    if (state && method === "PUT") {
      const body = request.postDataJSON() as Record<string, unknown>;
      writes.push({ fileId: state, body });
      return route.fulfill({ json: { fileId: state, ...body, updatedAt: now } });
    }
    return route.fulfill({
      status: 404,
      json: { error: { code: "not_found", message: `${method} ${path}` } },
    });
  });
  await installPreferencesApi(page);
}

async function openFile(page: Page, name: string) {
  const row = page.getByRole("row", { name: new RegExp(name) });
  await expect(row).toBeVisible();
  await row.focus();
  await page.keyboard.press("Enter");
}

async function settleBrowserLayout(page: Page) {
  await page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
      }),
  );
}

async function openPdf(page: Page, theme: "light" | "dark" | "system" = "system") {
  await installViewerApi(page, []);
  await installPreferencesApi(page, { appearance: { theme } });
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.pdf");
  const dialog = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
  await expect(dialog.locator('.pdfViewer .page[data-page-number="1"] .textLayer')).toBeVisible({
    timeout: 45_000,
  });
  await expect(
    dialog.locator('.pdfViewer .page[data-page-number="1"] canvas').first(),
  ).toBeVisible();
  return dialog;
}

test("PDF.js opens a read-only reader with navigation, search, zoom and thumbnails", async ({
  page,
}, testInfo) => {
  const errors: string[] = [];
  const requests: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("request", (request) => requests.push(request.url()));
  const dialog = await openPdf(page);
  await expect(dialog.locator("iframe,[contenteditable=true]")).toHaveCount(0);
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  await expect(input).toHaveValue("1");
  await dialog.getByRole("button", { name: "Next PDF page", exact: true }).click();
  await expect(input).toHaveValue("2");
  await input.fill("1");
  await input.press("Enter");
  await expect(input).toHaveValue("1");
  const zoom = dialog.getByRole("button", { name: "PDF zoom options" });
  await zoom.click();
  await page.getByRole("menuitem", { name: "150%", exact: true }).click();
  await expect(zoom).toHaveText("150%");
  await zoom.click();
  await page.getByRole("menuitem", { name: "Fit width", exact: true }).click();
  await dialog.getByRole("button", { name: "Search in PDF", exact: true }).click();
  await dialog.getByRole("textbox", { name: "Find in PDF", exact: true }).fill("Second Page");
  await expect(dialog.locator("[data-pdf-findbar] output")).toHaveText("1 / 1", {
    timeout: 15_000,
  });
  await dialog.getByRole("button", { name: "Close PDF search", exact: true }).click();
  await dialog.getByRole("button", { name: "Toggle PDF sidebar", exact: true }).first().click();
  await dialog.getByRole("tab", { name: "Pages", exact: true }).click();
  await dialog.getByRole("button", { name: "Go to page 1", exact: true }).click();
  await expect(input).toHaveValue("1");
  await testInfo.attach("pdf-reader", {
    body: await dialog.screenshot({ path: testInfo.outputPath("pdf-reader.png") }),
    contentType: "image/png",
  });
  expect(requests.some((url) => url.includes("pdf.worker"))).toBe(true);
  expect(
    requests.filter(
      (url) => /^https?:/.test(url) && new URL(url).origin !== new URL(page.url()).origin,
    ),
  ).toEqual([]);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(errors).toEqual([]);
});

test("PDF defaults to fit page and remembers explicit zoom across reopening and reload", async ({
  page,
}) => {
  const dialog = await openPdf(page);
  const region = dialog.getByRole("region", { name: "PDF document", exact: true });
  const first = dialog.locator('.pdfViewer .page[data-page-number="1"]');
  const zoom = dialog.getByRole("button", { name: "PDF zoom options" });
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  const fits = () =>
    region.evaluate((node) => {
      const first = node.querySelector<HTMLElement>(".pdfViewer .page")!;
      // PDF.js adds transparent decorative page borders outside its fitted content.
      return (
        first.clientHeight <= node.clientHeight + 1 && first.clientWidth <= node.clientWidth + 1
      );
    });
  await expect.poll(fits).toBe(true);
  await zoom.click();
  await page.getByRole("menuitem", { name: "125%", exact: true }).click();
  await expect(zoom).toHaveText("125%");
  await dialog.getByRole("button", { name: "Next PDF page", exact: true }).click();
  await expect(input).toHaveValue("2");
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await openFile(page, "reader-sample.pdf");
  await expect(first.locator("canvas").first()).toBeVisible();
  await expect(zoom).toHaveText("125%");
  await expect(input).toHaveValue("1");
  await page.reload();
  await openFile(page, "reader-sample.pdf");
  await expect(first.locator("canvas").first()).toBeVisible();
  await expect(zoom).toHaveText("125%");
  await zoom.click();
  await page.getByRole("menuitem", { name: "Fit page", exact: true }).click();
  await expect.poll(fits).toBe(true);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await openFile(page, "reader-sample.pdf");
  await expect(first.locator("canvas").first()).toBeVisible();
  await expect.poll(fits).toBe(true);
});

test("preview navigates between PDF and read-only Monaco code without returning to files", async ({
  page,
}) => {
  await installViewerApi(page, []);
  const codeId = "73333333-3333-4333-8333-333333333333";
  const source = "const greeting: string = 'hello';\nconsole.log(greeting);";
  const code = file(codeId, "sample.ts", "text/typescript", source.length);
  await page.route("**/api/v1/files?**", (route) =>
    route.fulfill({ json: { items: [files[0], code, files[1]] } }),
  );
  const ranges: (string | undefined)[] = [];
  await page.route(`**/files/${codeId}/content/**`, (route) => {
    ranges.push(route.request().headers().range);
    return route.fulfill({ body: source, contentType: "text/plain" });
  });
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.pdf");
  const reader = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
  await expect(reader.locator(".pdfViewer canvas").first()).toBeVisible({ timeout: 45_000 });
  await expect(reader.getByRole("button", { name: "Previous file", exact: true })).toBeDisabled();
  await reader.getByRole("button", { name: "Next file", exact: true }).click();
  const editor = page.getByRole("dialog", { name: "sample.ts", exact: true });
  await expect(editor.locator(".monaco-editor .view-lines")).toContainText("greeting", {
    timeout: 45_000,
  });
  await expect(editor.locator(".monaco-editor")).toHaveCount(1);
  expect(ranges).toContain("bytes=0-999999");
  await editor.getByRole("textbox", { name: "Editor content" }).focus();
  await page.keyboard.type("not editable");
  await expect(editor.locator(".monaco-editor .view-lines")).not.toContainText("not editable");
  await editor.getByRole("button", { name: "Previous file", exact: true }).click();
  await expect(reader.locator(".pdfViewer canvas").first()).toBeVisible({ timeout: 45_000 });
});

for (const theme of ["light", "dark"] as const) {
  test(`PDF reader follows explicit ${theme} theme regardless of the OS`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme === "light" ? "dark" : "light" });
    const dialog = await openPdf(page, theme);
    await expect(dialog.locator("[data-pdf-reader]")).toHaveAttribute("data-reader-theme", theme);
    const colors = await dialog.locator("[data-pdf-header]").evaluate((element) => {
      const reference = document.createElement("span");
      reference.style.backgroundColor = "var(--surface)";
      element.append(reference);
      const surface = getComputedStyle(reference).backgroundColor;
      reference.remove();
      return { header: getComputedStyle(element).backgroundColor, surface };
    });
    expect(colors.header).toBe(colors.surface);
    await expect
      .poll(() =>
        dialog
          .locator(".pdfViewer .page canvas")
          .first()
          .evaluate((canvas: HTMLCanvasElement) =>
            Array.from(canvas.getContext("2d")!.getImageData(10, 10, 1, 1).data),
          ),
      )
      .toEqual([255, 255, 255, 255]);
  });
}

test("PDF reader changes System theme live without reopening or resetting the document", async ({
  page,
}) => {
  let contentRequests = 0;
  page.on("request", (request) => {
    if (request.url().includes(`/files/${pdfId}/content/`)) contentRequests += 1;
  });
  await page.emulateMedia({ colorScheme: "light" });
  const dialog = await openPdf(page);
  await dialog.getByRole("button", { name: "Next PDF page", exact: true }).click();
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  await expect(input).toHaveValue("2");
  const initialRequests = contentRequests;
  const header = dialog.locator("[data-pdf-header]");
  const light = await header.evaluate((element) => getComputedStyle(element).backgroundColor);
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(dialog.locator("[data-pdf-reader]")).toHaveAttribute("data-reader-theme", "dark");
  expect(await header.evaluate((element) => getComputedStyle(element).backgroundColor)).not.toBe(
    light,
  );
  await expect(input).toHaveValue("2");
  await page.emulateMedia({ colorScheme: "light" });
  await expect(dialog.locator("[data-pdf-reader]")).toHaveAttribute("data-reader-theme", "light");
  await expect(input).toHaveValue("2");
  expect(contentRequests).toBe(initialRequests);
});

test("PDF content errors are visible and retry recovers without a fallback", async ({ page }) => {
  await installViewerApi(page, []);
  let fail = true;
  await page.route(`**/files/${pdfId}/content/**`, (route) =>
    fail
      ? route.fulfill({ status: 503 })
      : route.fulfill({ body: pdf, contentType: "application/pdf" }),
  );
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.pdf");
  const dialog = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
  await expect(dialog.getByRole("alert")).toContainText("503", { timeout: 45_000 });
  fail = false;
  await dialog.getByRole("button", { name: "Try again", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Next PDF page", exact: true })).toBeEnabled({
    timeout: 45_000,
  });
  await expect(dialog.getByRole("alert")).toHaveCount(0);
});

test("PDF text can be selected and copied without enabling editing", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const dialog = await openPdf(page);
  const word = dialog
    .locator('.pdfViewer .page[data-page-number="1"] .textLayer')
    .getByText(/TelDrive PDF Reader/);
  const box = (await word.boundingBox())!;
  await page.mouse.dblclick(box.x + 10, box.y + box.height / 2);
  await page.keyboard.press("Control+c");
  await expect
    .poll(() => page.evaluate(() => navigator.clipboard.readText()))
    .toContain("TelDrive");
  await expect(dialog.locator('[contenteditable="true"]')).toHaveCount(0);
});

test("PDF thumbnails and main pages stay virtualized in a long document", async ({ page }) => {
  await installViewerApi(page, []);
  await page.route(`**/files/${pdfId}/content/**`, (route) =>
    route.fulfill({ body: makeLargePdf(240), contentType: "application/pdf" }),
  );
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.pdf");
  const dialog = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  await expect(dialog.getByRole("button", { name: "Next PDF page", exact: true })).toBeEnabled({
    timeout: 45_000,
  });
  await input.fill("240");
  await input.press("Enter");
  await expect(input).toHaveValue("240");
  // The full page number must fit inside the input's content box.
  expect(
    await input.evaluate((element: HTMLInputElement) => {
      const css = getComputedStyle(element);
      const canvas = document.createElement("canvas");
      const context = canvas.getContext("2d")!;
      context.font = css.font;
      const available =
        element.clientWidth - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight);
      return available - context.measureText(element.value).width;
    }),
  ).toBeGreaterThanOrEqual(2);
  await expect(
    dialog.locator('.pdfViewer .page[data-page-number="240"] canvas').first(),
  ).toBeVisible({
    timeout: 20_000,
  });
  expect(await dialog.locator(".pdfViewer .page canvas").count()).toBeLessThan(15);
  await dialog.getByRole("button", { name: "Toggle PDF sidebar", exact: true }).first().click();
  await dialog.getByRole("tab", { name: "Pages", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Go to page 240", exact: true })).toBeVisible();
  expect(await dialog.getByRole("button", { name: /^Go to page/ }).count()).toBeLessThan(20);
});

test("PDF keyboard navigation works in reading and presentation modes without stealing input keys", async ({
  page,
}) => {
  const dialog = await openPdf(page);
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  const region = dialog.getByRole("region", { name: "PDF document", exact: true });
  await region.focus();
  await page.keyboard.press("ArrowRight");
  await expect(input).toHaveValue("2");
  await page.keyboard.press("ArrowDown");
  await expect(input).toHaveValue("2");
  await page.keyboard.press("ArrowLeft");
  await expect(input).toHaveValue("1");
  await page.keyboard.press("ArrowUp");
  await expect(input).toHaveValue("1");
  await input.focus();
  await input.press("ArrowRight");
  await expect(input).toHaveValue("1");
  await input.press("Enter");
  await expect(region).toBeFocused();
  await page.keyboard.press("PageDown");
  await expect(input).toHaveValue("2");
  await dialog.getByRole("button", { name: "Search in PDF", exact: true }).click();
  const search = dialog.getByRole("textbox", { name: "Find in PDF", exact: true });
  await search.fill("not a matching query");
  await search.press("ArrowLeft");
  await expect(input).toHaveValue("2");
  await dialog.getByRole("button", { name: "Close PDF search", exact: true }).click();
  await dialog.getByRole("button", { name: "Expand preview", exact: true }).click();
  await region.focus();
  await page.keyboard.press("ArrowUp");
  await expect(input).toHaveValue("1");
  await page.keyboard.press("ArrowDown");
  await expect(input).toHaveValue("2");
  await expect(dialog).toHaveAttribute("data-preview-controls", "false");
});
test("native PDF outline expands sections and navigates without replacing thumbnails", async ({
  page,
}) => {
  await installViewerApi(page, []);
  const outlinePdf = readFileSync(new URL("./fixtures/viewers/outline.pdf", import.meta.url));
  let downloads = 0;
  await page.route(`**/files/${pdfId}/content/**`, (route) => {
    downloads++;
    return route.fulfill({ body: outlinePdf, contentType: "application/pdf" });
  });
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.pdf");
  const dialog = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  await expect(input).toHaveValue("1", { timeout: 45_000 });
  const toggle = dialog.getByRole("button", { name: "Toggle PDF sidebar", exact: true }).first();
  await toggle.click();
  const sidebar = dialog.getByRole("complementary");
  const tabs = sidebar.getByRole("tab");
  await expect(tabs).toHaveText(["Outline", "Pages"]);
  await expect(tabs.first()).toHaveAttribute("aria-selected", "true");
  const outlineBox = await sidebar.boundingBox();
  expect(outlineBox).not.toBeNull();
  await expect(sidebar).toBeVisible();
  expect(await sidebar.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(
    true,
  );
  for (const tab of await tabs.all()) {
    const box = (await tab.boundingBox())!;
    expect(box.x).toBeGreaterThanOrEqual(outlineBox!.x);
    expect(box.x + box.width).toBeLessThanOrEqual(outlineBox!.x + outlineBox!.width);
  }
  await expect(dialog.getByRole("button", { name: "Section 1.2", exact: true })).toBeVisible();
  const chapter = dialog.getByRole("button", { name: "Chapter 1", exact: true });
  const section = dialog.getByRole("button", { name: "Section 1.2", exact: true });
  const chapterRow = chapter.locator("..");
  const sectionRow = section.locator("..");
  await expect(chapterRow).toHaveAttribute("data-depth", "0");
  await expect(sectionRow).toHaveAttribute("data-depth", "1");
  expect((await section.boundingBox())!.x).toBeGreaterThan((await chapter.boundingBox())!.x);
  await expect(section).toHaveCSS("height", "32px");
  await expect(section).toHaveCSS("border-radius", "4px");
  await dialog.getByRole("button", { name: "Collapse Chapter 1", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Section 1.2", exact: true })).toHaveCount(0);
  await dialog.getByRole("button", { name: "Expand Chapter 1", exact: true }).click();
  await dialog.getByRole("button", { name: "Section 1.2", exact: true }).click();
  await expect(input).toHaveValue("2");
  // PDF.js may transfer focus to the destination page's text layer once rendered.
  await expect
    .poll(() =>
      dialog
        .getByRole("region", { name: "PDF document", exact: true })
        .evaluate((element) => element.contains(document.activeElement)),
    )
    .toBe(true);
  await page.keyboard.press("ArrowLeft");
  await expect(input).toHaveValue("1");
  await page.keyboard.press("ArrowRight");
  await expect(input).toHaveValue("2");
  if ((page.viewportSize()?.width ?? 0) < 640) {
    await expect(dialog.getByRole("tab", { name: "Outline", exact: true })).toHaveCount(0);
    await toggle.click();
  }
  await expect(
    dialog.getByRole("button", { name: "Section 1.2", exact: true }).locator(".."),
  ).toHaveAttribute("data-selected", "true");
  await dialog.getByRole("tab", { name: "Pages", exact: true }).click();
  expect((await sidebar.boundingBox())!.width).toBe(outlineBox!.width);
  expect(await sidebar.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(
    true,
  );
  await expect(dialog.getByRole("button", { name: "Go to page 2", exact: true })).toBeVisible();
  expect(downloads).toBe(1);
});

test("native PDF outline shows an empty state without blocking the reader", async ({ page }) => {
  const dialog = await openPdf(page);
  await dialog.getByRole("button", { name: "Toggle PDF sidebar", exact: true }).first().click();
  await dialog.getByRole("tab", { name: "Outline", exact: true }).click();
  await expect(dialog.getByText("This PDF has no outline", { exact: true })).toBeVisible();
  await dialog.getByRole("tab", { name: "Pages", exact: true }).click();
  await expect(dialog.getByRole("button", { name: "Go to page 1", exact: true })).toBeVisible();
});

test.describe("PDF sharpness and presentation", () => {
  test.use({
    viewport: { width: 800, height: 600 },
    screen: { width: 800, height: 600 },
    deviceScaleFactor: 1,
  });

  test("zoomed pages retain native pixel resolution even on a small display", async ({ page }) => {
    const dialog = await openPdf(page);
    await dialog.getByRole("button", { name: "PDF zoom options" }).click();
    await page.getByRole("menuitem", { name: "125%", exact: true }).click();
    await expect(dialog.getByRole("button", { name: "PDF zoom options" })).toHaveText("125%");
    await dialog.getByRole("button", { name: "PDF zoom options" }).click();
    await page.getByRole("menuitem", { name: "150%", exact: true }).click();
    const canvas = dialog
      .locator('.pdfViewer .page[data-page-number="1"] .canvasWrapper canvas:not(.detailView)')
      .first();
    await expect
      .poll(() =>
        canvas.evaluate((node: HTMLCanvasElement) => {
          const box = node.getBoundingClientRect();
          return Math.max(
            Math.abs(node.width - box.width * devicePixelRatio),
            Math.abs(node.height - box.height * devicePixelRatio),
          );
        }),
      )
      .toBeLessThanOrEqual(1);
    await expect(dialog.locator('.pdfViewer .page[data-page-number="1"]')).toHaveCSS(
      "box-sizing",
      "content-box",
    );
  });

  test("expanded PDF hides immediately and stays hidden during wheel scrolling", async ({
    page,
  }) => {
    await page.emulateMedia({ reducedMotion: "no-preference" });
    const dialog = await openPdf(page);
    await dialog.getByRole("button", { name: "Expand preview", exact: true }).click();
    const header = dialog.locator("[data-pdf-header]");
    expect(await header.evaluate((node) => getComputedStyle(node).opacity)).toBe("0");
    const stage = dialog.locator(".pdf-stage");
    await stage.hover({ position: { x: 20, y: 250 } });
    await expect(dialog).toHaveAttribute("data-preview-controls", "false");
    await page.mouse.move(795, 80);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false");
    await page.mouse.move(40, 80);
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await page.waitForTimeout(2700);
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await page.mouse.move(40, 250);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 500 });
    await page.keyboard.press("Tab");
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    const scroll = stage.locator("div.overflow-auto").first();
    const before = await scroll.evaluate((node) => node.scrollTop);
    await page.mouse.wheel(0, 350);
    await expect.poll(() => scroll.evaluate((node) => node.scrollTop)).toBeGreaterThan(before);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 500 });
    await page.mouse.wheel(0, 100);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false");
    await page.mouse.move(40, 250);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false");
    await page.mouse.move(40, 80);
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await dialog.getByRole("button", { name: "Restore preview", exact: true }).click();
    await expect(dialog).toHaveAttribute("data-preview-expanded", "false");
  });
});

test.describe("PDF rendering on a fractional DPI display", () => {
  test.use({
    viewport: { width: 1440, height: 900 },
    screen: { width: 1440, height: 900 },
    deviceScaleFactor: 1.25,
  });
  test("PDF canvas matches the physical pixel dimensions at 150% zoom", async ({ page }) => {
    const dialog = await openPdf(page);
    await dialog.getByRole("button", { name: "PDF zoom options" }).click();
    await page.getByRole("menuitem", { name: "150%", exact: true }).click();
    const canvas = dialog
      .locator('.pdfViewer .page[data-page-number="1"] .canvasWrapper canvas:not(.detailView)')
      .first();
    await expect
      .poll(() =>
        canvas.evaluate((node: HTMLCanvasElement) => {
          const box = node.getBoundingClientRect();
          return Math.max(
            Math.abs(node.width - box.width * devicePixelRatio),
            Math.abs(node.height - box.height * devicePixelRatio),
          );
        }),
      )
      .toBeLessThanOrEqual(1);
  });
});

test("expanded PDF reuses its toolbar, preserves the page, and reveals controls without shifting content", async ({
  page,
}, testInfo) => {
  const dialog = await openPdf(page);
  await dialog.getByRole("button", { name: "Next PDF page", exact: true }).click();
  const input = dialog.getByRole("textbox", { name: "PDF page number", exact: true });
  await expect(input).toHaveValue("2");
  await dialog.getByRole("button", { name: "Expand preview", exact: true }).click();
  await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 500 });
  await expect(dialog.locator("[data-pdf-header]")).toHaveCSS("opacity", "0");
  await expect(dialog.locator("[data-pdf-toolbar]")).toHaveCSS("opacity", "0");
  await expect(dialog).toHaveAttribute("data-preview-expanded", "true");
  await expect(dialog.locator("[data-pdf-header]")).toHaveCount(1);
  await expect(dialog.locator("[data-pdf-toolbar]")).toHaveCount(1);
  expect(await page.evaluate(() => document.fullscreenElement === null)).toBe(true);
  const stage = dialog.locator(".pdf-stage");
  await stage.hover({ position: { x: 20, y: 200 } });
  await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 6000 });
  const hiddenBox = await stage.boundingBox();
  await expect(dialog.locator("[data-pdf-header]")).toHaveCSS("opacity", "0");
  await page.mouse.move(40, 10);
  await expect(dialog).toHaveAttribute("data-preview-controls", "true");
  await expect(dialog.locator("[data-pdf-header]")).toHaveCSS("top", "0px");
  await expect(dialog.locator("[data-pdf-toolbar]")).toHaveCSS("top", "64px");
  expect(await stage.boundingBox()).toEqual(hiddenBox);
  await expect(input).toHaveValue("2");
  await testInfo.attach("expanded-preview", {
    body: await dialog.screenshot(),
    contentType: "image/png",
  });
  await dialog.getByRole("button", { name: "Search in PDF", exact: true }).click();
  await expect(dialog.locator("[data-pdf-findbar]")).toHaveCSS("top", "112px");
  await expect(dialog.locator("[data-pdf-findbar]")).toHaveCSS("opacity", "1");
  expect(await stage.boundingBox()).toEqual(hiddenBox);
  await dialog.getByRole("button", { name: "Close PDF search", exact: true }).click();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveAttribute("data-preview-expanded", "false");
  await expect(dialog).toBeVisible();
  await expect(input).toHaveValue("2");
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
});

test("expanded preview keeps controls for open menus and keyboard focus", async ({ page }) => {
  const dialog = await openPdf(page);
  await dialog.getByRole("button", { name: "Expand preview", exact: true }).click();
  await page.mouse.move(30, 300);
  await page.mouse.move(30, 10);
  await expect(dialog).toHaveAttribute("data-preview-controls", "true");
  await dialog.getByRole("button", { name: "Brightness", exact: true }).click();
  const popover = page
    .getByRole("dialog")
    .filter({ has: page.getByRole("heading", { name: "PDF page brightness" }) });
  await expect(popover).toBeVisible();
  await page.mouse.move(30, 300);
  await page.waitForTimeout(3000);
  await expect(dialog).toHaveAttribute("data-preview-controls", "true");
  await page.keyboard.press("Escape");
  await expect(popover).toBeHidden();
  await expect(dialog).toHaveAttribute("data-preview-expanded", "true");
  await page.mouse.move(40, 320);
  await expect(dialog).toHaveAttribute("data-preview-controls", "false");
  await page.keyboard.press("Tab");
  await dialog.getByRole("button", { name: "Restore preview", exact: true }).focus();
  await page.waitForTimeout(3000);
  await expect(dialog).toHaveAttribute("data-preview-controls", "true");
  await page.keyboard.press("Enter");
  await expect(dialog).toHaveAttribute("data-preview-expanded", "false");
});

test("expanded ebook reuses header and footer without reopening the publication", async ({
  page,
}, testInfo) => {
  await installViewerApi(page, []);
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.epub");
  const dialog = page.getByRole("dialog", { name: "reader-sample.epub" });
  const foliate = dialog.locator("foliate-view");
  await expect(foliate).toHaveAttribute("data-rendered-content", /A Quiet Beginning/);
  await foliate.evaluate((element) => {
    element.dataset.expansionProbe = "same-publication";
  });
  await dialog.getByRole("button", { name: "Expand preview", exact: true }).click();
  await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 500 });
  await expect(dialog.locator("[data-epub-header]")).toHaveCSS("opacity", "0");
  await expect(dialog.locator("[data-epub-footer]")).toHaveCSS("opacity", "0");
  await expect(dialog).toHaveAttribute("data-preview-expanded", "true");
  await expect(dialog.locator("[data-epub-header]")).toHaveCount(1);
  await expect(dialog.locator("[data-epub-footer]")).toHaveCount(1);
  await page.mouse.move(10, 300);
  await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 6000 });
  // Foliate's paginator has a closed shadow root; browser frames remain
  // addressable even though a DOM iframe locator cannot cross that root.
  const bookFrame = page.frames().find((frame) => frame.url().startsWith("blob:"));
  expect(bookFrame).toBeTruthy();
  const bookBody = bookFrame!.locator("body");
  if (testInfo.project.name === "mobile") {
    await bookBody.tap({ position: { x: 20, y: 100 } });
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await bookBody.tap({ position: { x: 20, y: 100 } });
    await expect(dialog).toHaveAttribute("data-preview-controls", "false");
  }
  await bookBody.press("Tab");
  await expect(dialog).toHaveAttribute("data-preview-controls", "true");
  await bookBody.press("Escape");
  await expect(dialog).toHaveAttribute("data-preview-expanded", "false");
  await expect(foliate).toHaveAttribute("data-expansion-probe", "same-publication");
  await expect(foliate).toHaveAttribute("data-rendered-content", /A Quiet Beginning/);
  await bookBody.press("Escape");
  await expect(dialog).toBeHidden();
});

for (const [extension, mime] of [
  ["svg", "image/svg+xml"],
  ["txt", "text/plain"],
  ["wav", "audio/wav"],
  ["webm", "video/webm"],
] as const) {
  test(`expanded ${extension} preview shares auto-hide and restore behavior`, async ({
    page,
  }, testInfo) => {
    const name = `expanded.${extension}`;
    const wav = Buffer.alloc(46);
    wav.write("RIFF");
    wav.writeUInt32LE(38, 4);
    wav.write("WAVEfmt ", 8);
    wav.writeUInt32LE(16, 16);
    wav.writeUInt16LE(1, 20);
    wav.writeUInt16LE(1, 22);
    wav.writeUInt32LE(8000, 24);
    wav.writeUInt32LE(16000, 28);
    wav.writeUInt16LE(2, 32);
    wav.writeUInt16LE(16, 34);
    wav.write("data", 36);
    wav.writeUInt32LE(2, 40);
    const body =
      extension === "svg"
        ? Buffer.from(
            '<svg xmlns="http://www.w3.org/2000/svg" width="400" height="300"><rect width="400" height="300" fill="teal"/></svg>',
          )
        : extension === "txt"
          ? Buffer.from("Expanded text preview")
          : extension === "wav"
            ? wav
            : readFileSync(new URL("./fixtures/viewers/sample.webm", import.meta.url));
    await installViewerApi(page, []);
    await page.route("**/api/v1/files?**", (route) =>
      route.fulfill({ json: { items: [file(pdfId, name, mime, body.length)] } }),
    );
    await page.route(`**/files/${pdfId}/content/**`, (route) =>
      route.fulfill({ body, contentType: mime }),
    );
    await page.goto("/files?view=list");
    await openFile(page, name);
    const dialog = page.getByRole("dialog", { name, exact: true });
    await dialog.getByRole("button", { name: "Expand preview", exact: true }).click();
    await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 500 });
    await expect(dialog.locator('[data-preview-chrome="top"]')).toHaveCSS("opacity", "0");
    await page.mouse.move(10, 300);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false", { timeout: 6000 });
    const header = dialog.locator('[data-preview-chrome="top"]');
    const headerBox = (await header.boundingBox())!;
    await page.mouse.move(headerBox.x + 20, headerBox.y + 20);
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await page.waitForTimeout(2700);
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await page.mouse.move(10, 300);
    await expect(dialog).toHaveAttribute("data-preview-controls", "false");
    if (extension === "svg") {
      const floating = (await dialog.locator('[data-preview-chrome="floating"]').boundingBox())!;
      await page.mouse.move(floating.x + floating.width / 2, floating.y + floating.height / 2);
      await expect(dialog).toHaveAttribute("data-preview-controls", "true");
      await page.mouse.move(10, 300);
      await expect(dialog).toHaveAttribute("data-preview-controls", "false");
    }
    if (testInfo.project.name === "mobile") {
      const x = extension === "webm" ? headerBox.x + 20 : 10;
      const y = extension === "webm" ? headerBox.y + 20 : 300;
      await page.touchscreen.tap(x, y);
      await expect(dialog).toHaveAttribute("data-preview-controls", "true");
      if (extension !== "webm") {
        await page.touchscreen.tap(x, y);
        await expect(dialog).toHaveAttribute("data-preview-controls", "false");
      }
    }
    await page.keyboard.press("Tab");
    await expect(dialog).toHaveAttribute("data-preview-controls", "true");
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveAttribute("data-preview-expanded", "false");
    await expect(dialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
  });
}

test("the mouse cursor hides together with the video controls and returns on movement", async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name === "mobile", "touch screens have no mouse cursor");
  const videoId = "74444444-4444-4444-8444-444444444444";
  const name = "cursor-sample.webm";
  const clip = readFileSync(new URL("./fixtures/viewers/sample.webm", import.meta.url));
  await installViewerApi(page, []);
  await page.route("**/api/v1/files?**", (route) =>
    route.fulfill({ json: { items: [file(videoId, name, "video/webm", clip.length)] } }),
  );
  await page.route(`**/api/v1/files/${videoId}/content/**`, (route) =>
    route.fulfill({ body: clip, contentType: "video/webm" }),
  );
  await page.goto("/files?view=list");
  await openFile(page, name);
  const player = page.locator(".media-skin");
  const video = player.locator("video");
  await expect(video).toBeVisible({ timeout: 30_000 });
  // The clip is 3 s, shorter than the time the controls take to hide: keep it playing.
  await video.evaluate((el: HTMLVideoElement) => {
    el.loop = true;
    return el.play();
  });
  await expect.poll(() => video.evaluate((el: HTMLVideoElement) => !el.paused)).toBe(true);

  /** The cursor the browser shows for the element under the pointer: what the user actually sees. */
  const cursorUnderPointer = async (point: { x: number; y: number }) =>
    page.evaluate(({ x, y }) => {
      const element = document.elementFromPoint(x, y);
      return element ? getComputedStyle(element).cursor : "no element";
    }, point);
  const pointerInsidePlayer = async () => {
    const box = await player.boundingBox();
    if (!box) throw new Error("player has no box");
    return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  };

  async function expectCursorFollowsControls() {
    const point = await pointerInsidePlayer();
    await page.mouse.move(point.x, point.y);
    await page.mouse.move(point.x + 4, point.y + 4);
    await expect(player).toHaveAttribute("data-controls-visible", "");
    expect(await cursorUnderPointer(point)).not.toBe("none");

    // Same moment as the control bar: nothing else is needed for the cursor to disappear.
    await expect(player).not.toHaveAttribute("data-controls-visible", "", { timeout: 8000 });
    await expect.poll(() => cursorUnderPointer(point)).toBe("none");
    // And it stays hidden while the mouse is still.
    await page.waitForTimeout(1500);
    await expect(player).not.toHaveAttribute("data-controls-visible", "");
    expect(await cursorUnderPointer(point)).toBe("none");

    await page.mouse.move(point.x + 30, point.y + 10);
    await expect(player).toHaveAttribute("data-controls-visible", "");
    expect(await cursorUnderPointer(point)).not.toBe("none");
  }

  await expectCursorFollowsControls();

  // Full screen is the player's own container, so it must behave the same.
  await player.focus();
  await page.keyboard.press("f");
  await expect.poll(() => page.evaluate(() => Boolean(document.fullscreenElement))).toBe(true);
  await expectCursorFollowsControls();
  await page.evaluate(() => document.exitFullscreen());
  await expect.poll(() => page.evaluate(() => Boolean(document.fullscreenElement))).toBe(false);

  // Paused: the controls stay up, so the cursor must too.
  const point = await pointerInsidePlayer();
  await page.mouse.move(point.x, point.y);
  await video.evaluate((el: HTMLVideoElement) => el.pause());
  await page.waitForTimeout(4000);
  await expect(player).toHaveAttribute("data-controls-visible", "");
  expect(await cursorUnderPointer(point)).not.toBe("none");
});

test("PDF download link targets the untouched original and read-only interactions never upload", async ({
  page,
}) => {
  const mutations: string[] = [];
  page.on("request", (request) => {
    if (request.method() !== "GET") mutations.push(request.url());
  });
  const dialog = await openPdf(page);
  await expect(
    dialog.getByRole("button", { name: /highlight|add text|draw|save|edit/i }),
  ).toHaveCount(0);
  const download = dialog.getByRole("link", { name: "Download original PDF" });
  await expect(download).toHaveAttribute(
    "href",
    `/api/v1/files/${pdfId}/content/reader-sample.pdf?download=1`,
  );
  await expect(download).toHaveAttribute("download", "reader-sample.pdf");
  // Native Chromium downloads bypass page.route mocks. Fetch the actual anchor's
  // target through the mock API to verify that it serves the original bytes.
  const bytes = await download.evaluate(async (anchor: HTMLAnchorElement) => {
    const response = await fetch(anchor.href);
    return [...new Uint8Array(await response.arrayBuffer())];
  });
  expect(Buffer.from(bytes)).toEqual(pdf);
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  expect(mutations).toEqual([]);
});

test("caption settings save on the account and control the player instead of browser caption storage", async ({
  page,
}) => {
  await installViewerApi(page, []);
  const preferences = await installPreferencesApi(page, {
    captions: { delay: -0.25, position: 5 },
  });
  const videoId = "73333333-3333-4333-8333-333333333333";
  const clip = readFileSync(new URL("./fixtures/viewers/sample.webm", import.meta.url));
  await page.route("**/api/v1/files?**", (route) =>
    route.fulfill({
      json: { items: [file(videoId, "caption-sample.webm", "video/webm", clip.length)] },
    }),
  );
  await page.route(`**/api/v1/files/${videoId}/content/**`, (route) =>
    route.fulfill({ body: clip, contentType: "video/webm" }),
  );
  await page.addInitScript(() =>
    localStorage.setItem(
      "teldrive-player-caption-settings",
      JSON.stringify({ fontFamily: "monospace", fontScale: 180 }),
    ),
  );
  await page.goto("/settings/player");
  await page.getByRole("button", { name: / Font$/ }).click();
  await page.getByRole("option", { name: "Serif", exact: true }).click();
  await page.getByRole("button", { name: "Text color", exact: true }).click();
  const colorField = page.getByRole("textbox", { name: "Text color", exact: true });
  await colorField.fill("#00ff00");
  await colorField.press("Enter");
  await colorField.press("Escape");
  const scale = page.getByRole("slider", { name: "Scale", exact: true });
  await scale.focus();
  for (let i = 0; i < 5; i++) await scale.press("ArrowRight");
  await expect(scale).toHaveValue("125");
  await expect(page.locator("[data-caption-preview]")).toHaveCSS("font-family", "Georgia, serif");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect
    .poll(() => preferences.current().captions)
    .toMatchObject({ fontFamily: "serif", fontScale: 125, textColor: "#00ff00" });
  await page.reload();
  await expect(page.getByRole("button", { name: / Font$/ })).toContainText("Serif");
  await expect(scale).toHaveValue("125");
  await page.goto("/files?view=list");
  await openFile(page, "caption-sample.webm");
  const player = page.locator(".media-skin");
  await expect(player.locator("video")).toBeVisible({ timeout: 30_000 });
  await player.getByRole("button", { name: "Settings", exact: true }).click();
  await page.getByText("Subtitles", { exact: true }).click();
  await expect(page.getByText("Caption appearance", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Load subtitle file…", { exact: true })).toBeVisible();
  await player.locator('input[type="file"]').setInputFiles({
    name: "test.srt",
    mimeType: "application/x-subrip",
    buffer: Buffer.from("1\n00:00:00,000 --> 00:00:30,000\nAccount caption style"),
  });
  await expect
    .poll(() =>
      player
        .locator("video")
        .evaluate((video: HTMLVideoElement) =>
          [...video.textTracks].flatMap((track) =>
            [...(track.activeCues ?? [])].map((cue) => (cue as VTTCue).text),
          ),
        ),
    )
    .toContain("Account caption style");
  const cueTiming = () =>
    player.locator("video").evaluate((video: HTMLVideoElement) => {
      const cue = [...video.textTracks].find((track) => track.label === "test")?.cues?.[0] as
        | VTTCue
        | undefined;
      return (
        cue && { start: cue.startTime, end: cue.endTime, line: cue.line, snap: cue.snapToLines }
      );
    });
  await expect.poll(cueTiming).toEqual({ start: -0.25, end: 29.75, line: 85, snap: false });
  await player.locator("video").evaluate((video: HTMLVideoElement) => {
    const metadata = video.addTextTrack("metadata");
    metadata.addCue(new VTTCue(2, 3, "not a caption"));
    metadata.mode = "hidden";
    for (let i = 0; i < 10; i++) video.dispatchEvent(new Event("timeupdate"));
  });
  expect(await cueTiming()).toEqual({ start: -0.25, end: 29.75, line: 85, snap: false });
  await expect
    .poll(() =>
      player.locator("video").evaluate((video: HTMLVideoElement) => {
        const cue = [...video.textTracks].find((track) => track.kind === "metadata")?.cues?.[0];
        return cue && { start: cue.startTime, end: cue.endTime };
      }),
    )
    .toEqual({ start: 2, end: 3 });
  await player.locator("video").evaluate((video: HTMLVideoElement) => {
    const track = [...video.textTracks].find((track) => track.label === "test");
    track?.addCue(new VTTCue(5, 6, "Later cue"));
    video.dispatchEvent(new Event("teldrive:subtitle-cues-change"));
  });
  await expect
    .poll(() =>
      player.locator("video").evaluate((video: HTMLVideoElement) => {
        const cue = [...video.textTracks]
          .flatMap((track) => [...(track.cues ?? [])])
          .find((cue) => (cue as VTTCue).text === "Later cue") as VTTCue | undefined;
        return cue && { start: cue.startTime, end: cue.endTime, line: cue.line };
      }),
    )
    .toEqual({ start: 4.75, end: 5.75, line: 85 });
  await expect
    .poll(() =>
      player.evaluate((el) => (el as HTMLElement).style.getPropertyValue("--player-caption-font")),
    )
    .toBe("Georgia, Cambria, serif");
  await expect
    .poll(() =>
      player.evaluate((el) => (el as HTMLElement).style.getPropertyValue("--player-caption-size")),
    )
    .toBe("1.25em");
});

test("failed caption saves keep the account preferences unchanged and can be retried", async ({
  page,
}) => {
  await installViewerApi(page, []);
  const preferences = await installPreferencesApi(page);
  await page.route("**/api/v1/me/preferences", (route) =>
    route.request().method() === "PATCH"
      ? route.fulfill({
          status: 500,
          json: { error: { code: "internal", message: "Save failed" } },
        })
      : route.fallback(),
  );
  await page.goto("/settings/player");
  await page.getByRole("button", { name: / Font$/ }).click();
  await page.getByRole("option", { name: "Serif", exact: true }).click();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.locator('[data-sonner-toast][data-type="error"]')).toBeVisible();
  expect(preferences.current().captions.fontFamily).toBe("sans");
  await expect(page.getByRole("button", { name: "Save", exact: true })).toBeEnabled();
});

async function seedDocumentSettings(page: Page) {
  await page.addInitScript(() => {
    if (window === parent && !localStorage.getItem("teldrive.document-settings.v1")) {
      localStorage.setItem(
        "teldrive.document-settings.v1",
        JSON.stringify({ cacheEnabled: true, cacheLimitMiB: 32, pdfBrightness: 100 }),
      );
    }
  });
}

async function cachedDocuments(page: Page) {
  return page.evaluate(async () => {
    if (!(await indexedDB.databases()).some((db) => db.name === "teldrive-documents-v1")) return [];
    return new Promise<Array<{ key: string; etag: string; size: number }>>((resolve, reject) => {
      const request = indexedDB.open("teldrive-documents-v1", 1);
      request.onerror = () => reject(request.error);
      request.onsuccess = () => {
        const db = request.result;
        const tx = db.transaction("metadata");
        const entries = tx.objectStore("metadata").getAll();
        entries.onsuccess = () => resolve(entries.result);
        entries.onerror = () => reject(entries.error);
        tx.oncomplete = () => db.close();
      };
    });
  });
}

async function openPreparedPdf(page: Page) {
  await openFile(page, "reader-sample.pdf");
  const dialog = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
  await expect(dialog.getByRole("button", { name: "Next PDF page", exact: true })).toBeEnabled({
    timeout: 45_000,
  });
  return dialog;
}

test("PDF brightness dims only the page and persists without reopening the document", async ({
  page,
}) => {
  let downloads = 0;
  page.on("request", (request) => {
    if (request.url().includes(`/files/${pdfId}/content/`)) downloads++;
  });
  const dialog = await openPdf(page);
  const initialDownloads = downloads;
  await dialog.getByRole("button", { name: "Next PDF page", exact: true }).click();
  await dialog.getByRole("button", { name: "Brightness", exact: true }).click();
  const slider = page.getByRole("slider", { name: "PDF page brightness", exact: true });
  await slider.focus();
  await slider.press("Home");
  await expect(slider).toHaveValue("50");
  await expect(dialog.locator("[data-pdf-reader]")).toHaveAttribute("data-pdf-brightness", "50");
  await expect(dialog.locator(".pdfViewer .canvasWrapper").first()).toHaveCSS(
    "filter",
    "brightness(0.5)",
  );
  await expect(dialog.locator("[data-pdf-header]")).toHaveCSS("filter", "none");
  await expect(dialog.locator("[data-pdf-toolbar]")).toHaveCSS("filter", "none");
  await expect(dialog.getByRole("textbox", { name: "PDF page number", exact: true })).toHaveValue(
    "2",
  );
  expect(downloads).toBe(initialDownloads);
  await slider.press("Escape");
  await expect(slider).toBeHidden();
  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await page.reload();
  const reopened = await openPreparedPdf(page);
  await expect(reopened.locator("[data-pdf-reader]")).toHaveAttribute("data-pdf-brightness", "50");
});

test("document content cache follows settings despite HTTP no-store, revalidates and replaces stale bytes", async ({
  page,
}) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  let etag = '"v1"';
  let body = pdf;
  let downloads = 0;
  const conditionals: Array<string | undefined> = [];
  await page.route(`**/files/${pdfId}/content/**`, (route) => {
    const conditional = route.request().headers()["if-none-match"];
    conditionals.push(conditional);
    if (conditional === etag)
      return route.fulfill({
        status: 304,
        headers: { ETag: etag, "Cache-Control": "private, no-store" },
      });
    downloads++;
    return route.fulfill({
      body,
      contentType: "application/pdf",
      headers: { ETag: etag, "Cache-Control": "private, no-store" },
    });
  });
  await page.goto("/files?view=list");
  let dialog = await openPreparedPdf(page);
  expect(await cachedDocuments(page)).toHaveLength(1);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await page.reload();
  dialog = await openPreparedPdf(page);
  expect(downloads).toBe(1);
  expect(conditionals).toEqual([undefined, '"v1"']);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  // The file list deliberately still has its old generation. Server validation wins.
  etag = '"v2"';
  body = Buffer.from(pdf.toString().replace("TelDrive PDF Reader", "NewDrive PDF Reader"));
  dialog = await openPreparedPdf(page);
  expect(downloads).toBe(2);
  await dialog.getByRole("button", { name: "Search in PDF", exact: true }).click();
  await dialog.getByRole("textbox", { name: "Find in PDF", exact: true }).fill("NewDrive");
  await expect(dialog.locator("[data-pdf-findbar] output")).toHaveText("1 / 1");
  expect((await cachedDocuments(page))[0].etag).toBe('"v2"');
});

test("document content cache also reuses ebooks without redownloading them", async ({ page }) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  let downloads = 0;
  await page.route(`**/files/${epubId}/content/**`, (route) => {
    if (route.request().headers()["if-none-match"] === '"book-v1"')
      return route.fulfill({ status: 304, headers: { ETag: '"book-v1"' } });
    downloads++;
    return route.fulfill({
      body: epub,
      contentType: "application/epub+zip",
      headers: { ETag: '"book-v1"' },
    });
  });
  await page.goto("/files?view=list");
  for (let i = 0; i < 2; i++) {
    await openFile(page, "reader-sample.epub");
    const dialog = page.getByRole("dialog", { name: "reader-sample.epub", exact: true });
    await expect(dialog.locator("foliate-view")).toHaveAttribute(
      "data-rendered-content",
      /A Quiet Beginning/,
    );
    await dialog.getByRole("button", { name: "Close ebook reader", exact: true }).click();
    await expect(dialog).toBeHidden();
  }
  expect(downloads).toBe(1);
  expect(await cachedDocuments(page)).toHaveLength(1);
});

test("document cache never serves cached bytes after access is revoked", async ({ page }) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  let denied = false;
  await page.route(`**/files/${pdfId}/content/**`, (route) =>
    denied
      ? route.fulfill({ status: 403 })
      : route.fulfill({
          body: pdf,
          contentType: "application/pdf",
          headers: { ETag: '"private"' },
        }),
  );
  await page.goto("/files?view=list");
  const dialog = await openPreparedPdf(page);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  denied = true;
  await openFile(page, "reader-sample.pdf");
  await expect(page.getByRole("alert")).toContainText("HTTP 403");
  await expect(page.locator(".pdfViewer .page canvas")).toHaveCount(0);
  expect(await cachedDocuments(page)).toHaveLength(0);
});

test("documents still open when browser storage is unavailable", async ({ page }) => {
  await seedDocumentSettings(page);
  await page.addInitScript(() => {
    indexedDB.open = () => {
      throw new Error("Storage disabled");
    };
  });
  await installViewerApi(page, []);
  await page.route(`**/files/${pdfId}/content/**`, (route) =>
    route.fulfill({ body: pdf, contentType: "application/pdf", headers: { ETag: '"v1"' } }),
  );
  await page.goto("/files?view=list");
  const dialog = await openPreparedPdf(page);
  await expect(dialog.getByRole("alert")).toHaveCount(0);
});

test("documents still open when the browser document cache is full", async ({ page }) => {
  await seedDocumentSettings(page);
  await page.addInitScript(() => {
    const put = IDBObjectStore.prototype.put;
    IDBObjectStore.prototype.put = function (...args) {
      if (this.name === "content") throw new DOMException("Cache full", "QuotaExceededError");
      return put.apply(this, args);
    };
  });
  await installViewerApi(page, []);
  await page.route(`**/files/${pdfId}/content/**`, (route) =>
    route.fulfill({ body: pdf, contentType: "application/pdf", headers: { ETag: '"v1"' } }),
  );
  await page.goto("/files?view=list");
  const dialog = await openPreparedPdf(page);
  await expect(dialog.getByRole("alert")).toHaveCount(0);
  expect(await cachedDocuments(page)).toHaveLength(0);
});

test("document cache settings clear stored content and disabling stops caching", async ({
  page,
}) => {
  await installViewerApi(page, []);
  let downloads = 0;
  await page.route(`**/files/${pdfId}/content/**`, (route) => {
    downloads++;
    return route.fulfill({ body: pdf, contentType: "application/pdf", headers: { ETag: '"v1"' } });
  });
  await page.goto("/settings/reader");
  await expect(page.getByRole("slider", { name: "PDF page brightness", exact: true })).toHaveCount(
    0,
  );
  const toggle = page.getByRole("switch", { name: "Keep documents in this browser", exact: true });
  await expect(toggle).not.toBeChecked();
  await toggle.focus();
  await toggle.press("Space");
  await expect(toggle).toBeChecked();
  await page.getByRole("button", { name: /Document cache size$/ }).click();
  await page.getByRole("option", { name: "32.0 MB", exact: true }).click();
  await page.goto("/files?view=list");
  let dialog = await openPreparedPdf(page);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await page.goto("/settings/reader");
  await expect(page.getByLabel("Cached documents", { exact: true })).toContainText("1 documents");
  await page.getByRole("button", { name: "Clear document cache", exact: true }).click();
  await expect(page.getByLabel("Cached documents", { exact: true })).toContainText("0 documents");
  await expect(toggle).toBeEnabled();
  await toggle.focus();
  await toggle.press("Space");
  await expect(toggle).not.toBeChecked();
  await page.goto("/files?view=list");
  dialog = await openPreparedPdf(page);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await openPreparedPdf(page);
  expect(downloads).toBe(3);
  expect(await cachedDocuments(page)).toHaveLength(0);
});

test("clearing document cache in another tab prevents an in-flight fetch from restoring it", async ({
  page,
  context,
}) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  let capture!: (route: Route) => void;
  const pending = new Promise<Route>((resolve) => {
    capture = resolve;
  });
  await page.route(`**/files/${pdfId}/content/**`, (route) => {
    capture(route);
  });
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.pdf");
  const request = await pending;
  const settings = await context.newPage();
  await installViewerApi(settings, []);
  await settings.goto("/settings/reader");
  await settings.getByRole("button", { name: "Clear document cache", exact: true }).click();
  await expect(
    settings.getByRole("button", { name: "Clear document cache", exact: true }),
  ).toBeEnabled();
  await expect(settings.getByLabel("Cached documents", { exact: true })).toContainText(
    "0 documents",
  );
  await request.fulfill({ body: pdf, contentType: "application/pdf", headers: { ETag: '"v1"' } });
  await expect(page.getByRole("button", { name: "Next PDF page", exact: true })).toBeEnabled({
    timeout: 45_000,
  });
  expect(await cachedDocuments(page)).toHaveLength(0);
  await settings.close();
});

test("document cache partitions accounts and logout clears all cached bytes", async ({ page }) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  let userId = 1;
  let authenticated = true;
  const conditionals: Array<string | undefined> = [];
  await page.route("**/api/v1/me", (route) =>
    authenticated
      ? route.fulfill({
          json: {
            userId,
            displayName: "Reader",
            role: "user",
            premium: true,
            capabilities: ["files.read", "files.write"],
            createdAt: now,
          },
        })
      : route.fulfill({ status: 401 }),
  );
  await page.route("**/api/v1/auth/cookie/logout", (route) => {
    authenticated = false;
    return route.fulfill({ status: 204 });
  });
  await page.route(`**/files/${pdfId}/content/**`, (route) => {
    conditionals.push(route.request().headers()["if-none-match"]);
    return route.fulfill({ body: pdf, contentType: "application/pdf", headers: { ETag: '"v1"' } });
  });
  await page.goto("/files?view=list");
  let dialog = await openPreparedPdf(page);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  userId = 2;
  await page.reload();
  dialog = await openPreparedPdf(page);
  expect(conditionals).toEqual([undefined, undefined]);
  await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  await page.goto("/settings");
  await page.getByRole("button", { name: "Log out", exact: true }).click();
  await expect(page).toHaveURL(/\/login/);
  expect(await cachedDocuments(page)).toHaveLength(0);
});

test("document content without an ETag is not persisted", async ({ page }) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  const conditionals: Array<string | undefined> = [];
  await page.route(`**/files/${pdfId}/content/**`, (route) => {
    conditionals.push(route.request().headers()["if-none-match"]);
    return route.fulfill({ body: pdf, contentType: "application/pdf" });
  });
  await page.goto("/files?view=list");
  for (let i = 0; i < 2; i++) {
    const dialog = await openPreparedPdf(page);
    await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  }
  expect(conditionals).toEqual([undefined, undefined]);
  expect(await cachedDocuments(page)).toHaveLength(0);
});

test("document cache evicts least recently opened content when its size limit shrinks", async ({
  page,
}) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  await page.goto("/settings/reader");
  const limit = page.getByRole("button", { name: /Document cache size$/ });
  await limit.click();
  await page.getByRole("option", { name: "64.0 MB", exact: true }).click();
  await expect(limit).toBeEnabled();
  await page.evaluate(
    () =>
      new Promise<void>((resolve, reject) => {
        const request = indexedDB.open("teldrive-documents-v1", 1);
        request.onerror = () => reject(request.error);
        request.onsuccess = () => {
          const db = request.result;
          const tx = db.transaction(["metadata", "content"], "readwrite");
          const blob = new Blob([new Uint8Array(17 * 1024 * 1024)]);
          for (const [key, usedAt] of [
            ["old-document", 1],
            ["recent-document", 2],
          ] as const) {
            tx.objectStore("metadata").put({ key, etag: '"v1"', size: blob.size, usedAt });
            tx.objectStore("content").put(blob, key);
          }
          tx.oncomplete = () => {
            db.close();
            resolve();
          };
          tx.onerror = () => {
            db.close();
            reject(tx.error);
          };
        };
      }),
  );
  await limit.click();
  await page.getByRole("option", { name: "32.0 MB", exact: true }).click();
  await expect(limit).toBeEnabled();
  await expect
    .poll(async () => (await cachedDocuments(page)).map((entry) => entry.key))
    .toEqual(["recent-document"]);
});

test("public-share PDF content never enters the signed-in document cache", async ({ page }) => {
  await seedDocumentSettings(page);
  await installViewerApi(page, []);
  const token = "tds_cachePreview123";
  const prefix = `/api/v1/public/shares/${token}`;
  let downloads = 0;
  await page.route(`**${prefix}**`, (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === prefix)
      return route.fulfill({
        json: { id: pdfId, file: files[0], passwordProtected: false, permission: "read" },
      });
    if (path.includes("/content/")) {
      expect(route.request().headers()["if-none-match"]).toBeUndefined();
      downloads++;
      return route.fulfill({
        body: pdf,
        contentType: "application/pdf",
        headers: { ETag: '"share-v1"' },
      });
    }
    return route.fulfill({ status: 404 });
  });
  await page.goto(`/share/${token}`);
  for (let i = 0; i < 2; i++) {
    await page.getByTitle("reader-sample.pdf", { exact: true }).dblclick();
    const dialog = page.getByRole("dialog", { name: "reader-sample.pdf", exact: true });
    await expect(dialog.getByRole("button", { name: "Next PDF page", exact: true })).toBeEnabled({
      timeout: 45_000,
    });
    await dialog.getByRole("button", { name: "Close PDF reader", exact: true }).click();
  }
  expect(downloads).toBe(2);
  expect(await cachedDocuments(page)).toHaveLength(0);
});

test("EPUB brightness is display-only and Auto theme follows the system", async ({ page }) => {
  const writes: StateWrite[] = [];
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.stack || error.message));
  await installViewerApi(page, writes);
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.epub");
  const dialog = page.getByRole("dialog", { name: "reader-sample.epub" });
  const reader = dialog.locator("[data-epub-reader]");
  await expect(dialog.locator("foliate-view")).toHaveAttribute(
    "data-rendered-content",
    /A Quiet Beginning/,
  );
  await expect(reader).toHaveAttribute("data-reader-theme", "night");
  await dialog.getByRole("button", { name: "Reading settings", exact: true }).click();
  const appearance = page.getByRole("dialog", { name: "Reading appearance" });
  const brightness = appearance.getByRole("slider", { name: "Brightness", exact: true });
  await brightness.focus();
  await brightness.press("Home");
  for (let press = 0; press < 16; press += 1) await brightness.press("ArrowRight");
  await expect(brightness).toHaveValue("130");
  await expect(dialog.locator("[data-page-brightness='130']")).toHaveAttribute(
    "style",
    /brightness\(1\.3\)/,
  );
  await appearance.getByRole("button", { name: "Done" }).click();
  await expect(appearance).toBeHidden();
  await page.emulateMedia({ colorScheme: "light" });
  await expect(reader).toHaveAttribute("data-reader-theme", "paper");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(reader).toHaveAttribute("data-reader-theme", "night");
  await dialog.getByRole("button", { name: "Close ebook reader", exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(writes).toEqual([]);
  expect(errors).toEqual([]);
});

test("mobile EPUB navigation opens in a HeroUI drawer", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await installViewerApi(page, []);
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.epub");
  const dialog = page.getByRole("dialog", { name: "reader-sample.epub" });
  await expect(dialog.locator("[data-epub-reader]")).toBeVisible();
  await expect(dialog.locator("foliate-view")).toHaveAttribute(
    "data-rendered-content",
    /A Quiet Beginning/,
  );
  await dialog.getByRole("button", { name: "Open ebook navigation" }).click();
  const drawer = page.getByRole("dialog", { name: "Book navigation" });
  await expect(drawer).toBeVisible();
  await expect(drawer.getByRole("listbox", { name: "Table of contents" })).toBeVisible();
  await drawer.getByRole("option", { name: "Across the Cloud" }).click();
  await expect(drawer).toBeHidden();
  await expect(dialog.getByText("Across the Cloud").first()).toBeVisible();
});

test("EPUB renders in its dedicated reader, navigates without persisting, and closes cleanly", async ({
  page,
}) => {
  const writes: StateWrite[] = [];
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.stack || error.message));
  await installViewerApi(page, writes);
  await page.goto("/files?view=list");
  await openFile(page, "reader-sample.epub");
  const dialog = page.getByRole("dialog", { name: "reader-sample.epub" });
  await expect(dialog).toBeVisible();
  await expect(dialog.locator("[data-epub-reader]")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Open ebook navigation" })).toBeVisible();
  await expect(dialog.getByText("TelDrive Reader Fixture").first()).toBeVisible();
  const foliate = dialog.locator("foliate-view");
  await expect
    .poll(() =>
      foliate.evaluate(
        (element) =>
          `${String(element.book?.metadata?.title || "")}:${element.book?.sections?.length ?? 0}`,
      ),
    )
    .toBe("TelDrive Reader Fixture:2");
  await expect(foliate).toHaveAttribute("data-rendered-content", /A Quiet Beginning/);
  await expect
    .poll(() =>
      foliate.evaluate((element) => ({
        flow: element.renderer?.getAttribute("flow"),
        gap: element.renderer?.getAttribute("gap"),
        columns: element.renderer?.getAttribute("max-column-count"),
      })),
    )
    .toEqual({ flow: "paginated", gap: "6%", columns: "2" });
  const headerBox = await dialog.locator("[data-epub-header]").boundingBox();
  const canvasBox = await dialog.locator("[data-epub-canvas]").boundingBox();
  const footerBox = await dialog.locator("[data-epub-footer]").boundingBox();
  expect(headerBox && canvasBox && footerBox).toBeTruthy();
  expect(canvasBox!.y).toBeGreaterThanOrEqual(headerBox!.y + headerBox!.height);
  expect(canvasBox!.y + canvasBox!.height).toBeLessThanOrEqual(footerBox!.y);
  if ((page.viewportSize()?.width ?? 0) >= 1024) {
    const canvasBefore = await dialog.locator("[data-epub-canvas]").boundingBox();
    await dialog.getByRole("button", { name: "Open ebook navigation" }).click();
    const sidebar = dialog.locator("[data-epub-sidebar]");
    await expect(sidebar).toBeVisible();
    await expect(sidebar.getByRole("listbox", { name: "Table of contents" })).toBeVisible();
    const canvasAfter = await dialog.locator("[data-epub-canvas]").boundingBox();
    expect(canvasBefore && canvasAfter).toBeTruthy();
    expect(canvasAfter!.x).toBeGreaterThan(canvasBefore!.x);
    await sidebar.getByRole("option", { name: "Across the Cloud" }).click();
  }
  await settleBrowserLayout(page);
  expect(errors).toEqual([]);
  await dialog.getByRole("button", { name: "Reading settings" }).click();
  await page.getByRole("button", { name: "Night" }).click();
  await expect(dialog.locator("[data-epub-reader]")).toHaveAttribute("data-reader-theme", "night");
  const appearance = page.getByRole("dialog", { name: "Reading appearance" });
  await appearance.getByRole("button", { name: "Done" }).click();
  await expect(appearance).toBeHidden();
  await settleBrowserLayout(page);
  expect(errors).toEqual([]);
  await dialog.getByRole("button", { name: "Next page" }).click();
  expect(writes).toEqual([]);
  await settleBrowserLayout(page);
  expect(errors).toEqual([]);
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  expect(errors).toEqual([]);
});
