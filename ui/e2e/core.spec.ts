import { expect, type Page, test } from "@playwright/test";
import { installPreferencesApi } from "./fixtures/preferences";

const now = "2026-07-22T12:00:00Z";
const folderId = "11111111-1111-4111-8111-111111111111";
const fileId = "22222222-2222-4222-8222-222222222222";
const trashedId = "33333333-3333-4333-8333-333333333333";

const activeFiles = [
  {
    id: folderId,
    name: "Documents",
    kind: "folder",
    encryption: true,
    status: "active",
    modTime: now,
    generation: 1,
    createdAt: now,
    updatedAt: now,
  },
  {
    id: fileId,
    name: "fixture.txt",
    kind: "file",
    mimeType: "text/plain",
    size: 128,
    encryption: true,
    status: "active",
    modTime: now,
    generation: 1,
    createdAt: now,
    updatedAt: now,
  },
];

async function installApi(page: Page) {
  let uploaded = false;
  let jobState = "running";
  await page.route("**/api/v1/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api/, "");
    const method = request.method();

    if (path === "/v1/me/photo" && method === "GET") {
      return route.fulfill({
        contentType: "image/svg+xml",
        body: '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="40"><rect width="40" height="40" rx="20" fill="#416b8a"/><text x="20" y="25" text-anchor="middle" fill="white" font-size="14">FU</text></svg>',
      });
    }

    if (path === "/v1/me" && method === "GET") {
      return route.fulfill({
        json: {
          userId: 1,
          displayName: "Fixture User",
          username: "fixture",
          premium: true,
          role: "owner",
          capabilities: [
            "files.read",
            "files.write",
            "files.share",
            "system.manageUsers",
            "system.manageJobs",
            "system.manageQueues",
            "system.localImport",
            "system.maintenance",
            "system.owner",
          ],
          createdAt: now,
        },
      });
    }
    if (path === "/v1/files/statistics/drive" && method === "GET") {
      return route.fulfill({
        json: {
          totalFiles: 1,
          totalFolders: 1,
          totalBytes: 128,
          trashedFiles: 1,
          activeShares: 0,
          openUploads: 0,
        },
      });
    }
    if (path === "/v1/files" && method === "GET") {
      const status = url.searchParams.get("status");
      if (status === "trashed") {
        return route.fulfill({
          json: {
            items: [
              {
                id: trashedId,
                name: "deleted.txt",
                kind: "file",
                mimeType: "text/plain",
                size: 32,
                encryption: true,
                status: "trashed",
                modTime: now,
                generation: 1,
                createdAt: now,
                updatedAt: now,
              },
            ],
          },
        });
      }
      const search = url.searchParams.get("search")?.toLowerCase();
      if (search === "load-more") {
        const cursor = url.searchParams.get("cursor");
        if (cursor === "page-2") {
          return route.fulfill({
            json: {
              items: [
                {
                  ...activeFiles[1],
                  id: "99999999-9999-4999-8999-999999999999",
                  name: "loaded-second-page.txt",
                },
              ],
            },
          });
        }
        return route.fulfill({
          json: {
            items: Array.from({ length: 100 }, (_, index) => ({
              ...activeFiles[1],
              id: `88888888-8888-4888-8${String(index).padStart(3, "0")}-888888888888`,
              name: `load-more-${String(index + 1).padStart(3, "0")}.txt`,
            })),
            nextCursor: "page-2",
          },
        });
      }
      const items = search
        ? activeFiles.filter((file) => file.name.toLowerCase().includes(search))
        : activeFiles;
      const kind = url.searchParams.get("kind");
      return route.fulfill({
        json: { items: kind === "folder" ? items.filter((file) => file.kind === "folder") : items },
      });
    }
    if (path === `/v1/files/${fileId}/content/fixture.txt` && method === "GET") {
      return route.fulfill({ contentType: "text/plain", body: "fixture preview" });
    }
    if (path === "/v1/storage/stats" && method === "GET") {
      return route.fulfill({
        json: {
          summary: {
            logicalBytes: 2684354560,
            activeFiles: 184291,
            activeFolders: 1284,
            trashedFiles: 327,
            trashBytes: 927712935,
          },
          growth: Array.from({ length: 90 }, (_, index) => ({
            day: new Date(Date.UTC(2026, 4, 2 + index)).toISOString().slice(0, 10),
            addedBytes: 10485760 + index * 524288,
            logicalBytes: 2147483648 + index * 18874368,
          })),
          categories: [
            { category: "video", totalFiles: 92000, totalSize: 1900000000 },
            { category: "archive", totalFiles: 18000, totalSize: 380000000 },
            { category: "image", totalFiles: 52000, totalSize: 190000000 },
            { category: "document", totalFiles: 17000, totalSize: 110000000 },
            { category: "audio", totalFiles: 5000, totalSize: 80000000 },
            { category: "other", totalFiles: 291, totalSize: 24354560 },
          ],
          channels: [
            {
              channelId: 1001,
              name: "Main Storage",
              selected: true,
              health: "healthy",
              lastCheckedAt: now,
              partCount: 104292,
              storedBytes: 1524713390,
            },
            {
              channelId: 1002,
              name: "Archive Channel",
              selected: false,
              health: "healthy",
              lastCheckedAt: now,
              partCount: 48219,
              storedBytes: 765041049,
            },
            {
              channelId: 1003,
              name: "Overflow Channel",
              selected: false,
              health: "unknown",
              partCount: 11804,
              storedBytes: 126164665,
            },
          ],
          cleanup: {
            trashBytes: 927712935,
            staleUploadBytes: 105226699,
            staleUploads: 3,
            totalReclaimableBytes: 1032939634,
          },
          activity: [
            {
              id: 4,
              type: "file.purged",
              resourceType: "file",
              label: "archive-2024.tar.zst",
              occurredAt: now,
            },
            {
              id: 3,
              type: "file.restored",
              resourceType: "file",
              label: "report-final.pdf",
              occurredAt: now,
            },
            {
              id: 2,
              type: "channel.created",
              resourceType: "channel",
              label: "Overflow Channel",
              occurredAt: now,
            },
            {
              id: 1,
              type: "upload.completed",
              resourceType: "upload",
              label: "nature-documentary.mkv",
              occurredAt: now,
            },
          ],
        },
      });
    }
    const job = {
      id: "42",
      status: jobState,
      type: "teldrive_upload_cleanup",
      queue: "maintenance",
      description: "Clean stale uploads",
      message: jobState === "running" ? "Scanning stale uploads" : "Task cancelled",
      progress: jobState === "running" ? 35 : 35,
      attempt: 1,
      maxAttempts: 10,
      priority: 2,
      tags: ["teldrive", "maintenance"],
      args: { batchSize: 100 },
      metadata: { source: "fixture", path: "/uploads" },
      errors: [],
      attemptedBy: ["fixture-worker"],
      createdAt: now,
      scheduledAt: now,
      startedAt: now,
      completedAt: jobState === "cancelled" ? now : undefined,
    };
    if (path === "/v1/jobs/statistics" && method === "GET") {
      return route.fulfill({
        json: {
          available: 0,
          cancelled: jobState === "cancelled" ? 1 : 0,
          completed: 0,
          discarded: 0,
          pending: 0,
          retryable: 0,
          running: jobState === "running" ? 1 : 0,
          scheduled: 0,
        },
      });
    }
    if (path === "/v1/jobs/queues" && method === "GET") {
      return route.fulfill({
        json: {
          queues: [
            {
              name: "maintenance",
              paused: false,
              available: 0,
              running: 1,
              retryable: 0,
              scheduled: 0,
            },
          ],
        },
      });
    }
    if (path === "/v1/jobs" && method === "GET") {
      return route.fulfill({ json: { tasks: [job], meta: {} } });
    }
    if (path === "/v1/jobs" && method === "POST") {
      return route.fulfill({ status: 201, json: job });
    }
    if (path === "/v1/jobs/42" && method === "GET") {
      return route.fulfill({ json: job });
    }
    if (path === "/v1/jobs/42/cancel" && method === "POST") {
      jobState = "cancelled";
      return route.fulfill({ json: { ...job, status: jobState, completedAt: now } });
    }
    if (path === "/v1/jobs/42/retry" && method === "POST") {
      jobState = "available";
      return route.fulfill({ json: { ...job, status: jobState } });
    }
    if (path === "/v1/periodic-jobs" && method === "GET") {
      return route.fulfill({
        json: {
          jobs: [
            {
              id: "teldrive-upload-cleanup",
              kind: "teldrive_upload_cleanup",
              args: { batchSize: 100 },
              queue: "maintenance",
              priority: 2,
              maxAttempts: 10,
              tags: ["teldrive", "cleanup", "uploads"],
              cronExpression: "*/5 * * * *",
              cronTimezone: "UTC",
              nextRunAt: now,
              paused: false,
              createdAt: now,
              updatedAt: now,
            },
            {
              id: "custom-periodic-job",
              kind: "teldrive_upload_cleanup",
              args: { batchSize: 25 },
              queue: "maintenance",
              priority: 2,
              maxAttempts: 10,
              tags: [],
              cronExpression: "0 * * * *",
              cronTimezone: "UTC",
              nextRunAt: now,
              paused: false,
              createdAt: now,
              updatedAt: now,
            },
          ],
        },
      });
    }
    if (path === "/v1/periodic-jobs/catalog" && method === "GET") {
      return route.fulfill({
        json: {
          templates: [
            {
              kind: "teldrive_upload_cleanup",
              label: "Upload cleanup",
              description: "Clean stale multipart uploads.",
              defaultId: "teldrive-upload-cleanup",
              defaultArgs: { batchSize: 100 },
              defaultQueue: "maintenance",
              recommendedCron: "*/5 * * * *",
            },
            {
              kind: "teldrive_rollup_folder_sizes",
              label: "Folder size rollup",
              description: "Recompute cumulative folder sizes for the whole drive.",
              defaultId: "teldrive-folder-size-rollup",
              defaultArgs: {},
              defaultQueue: "maintenance",
              recommendedCron: "0 * * * *",
            },
          ],
        },
      });
    }
    if (path === "/v1/folders" && method === "POST") {
      const body = request.postDataJSON() as { name: string };
      return route.fulfill({
        status: 201,
        json: { ...activeFiles[0], id: "44444444-4444-4444-8444-444444444444", name: body.name },
      });
    }
    if (path === `/v1/files/${fileId}/shares` && method === "POST") {
      return route.fulfill({
        status: 201,
        json: {
          id: "55555555-5555-4555-8555-555555555555",
          fileId,
          token: "fixture-token",
          publicUrl: "https://files.example.test/v1/public/shares/fixture-token",
          passwordProtected: false,
          createdAt: now,
        },
      });
    }
    if (path === "/v1/uploads" && method === "POST") {
      return route.fulfill({
        status: 201,
        json: {
          id: "66666666-6666-4666-8666-666666666666",
          name: "dropped.txt",
          expectedSize: 12,
          mimeType: "text/plain",
          modTime: now,
          encryption: false,
          conflictPolicy: "rename",
          partSize: 16,
          state: "open",
          expiresAt: now,
          createdAt: now,
        },
      });
    }
    if (path === "/v1/uploads/66666666-6666-4666-8666-666666666666/parts" && method === "GET") {
      return route.fulfill({ json: { items: [] } });
    }
    if (path === "/v1/uploads/66666666-6666-4666-8666-666666666666/parts/1" && method === "PUT") {
      return route.fulfill({
        status: 201,
        json: {
          uploadId: "66666666-6666-4666-8666-666666666666",
          partNo: 1,
          state: "stored",
          plainSize: 12,
          createdAt: now,
          updatedAt: now,
        },
      });
    }
    if (path === "/v1/uploads/66666666-6666-4666-8666-666666666666/complete" && method === "POST") {
      uploaded = true;
      return route.fulfill({
        status: 201,
        json: {
          ...activeFiles[1],
          id: "77777777-7777-4777-8777-777777777777",
          name: "dropped.txt",
          size: 12,
        },
      });
    }
    if (path === "/v1/uploads" && method === "GET") {
      return route.fulfill({
        json: {
          items: uploaded
            ? [
                {
                  id: "66666666-6666-4666-8666-666666666666",
                  name: "dropped.txt",
                  expectedSize: 12,
                  modTime: now,
                  encryption: false,
                  conflictPolicy: "rename",
                  partSize: 16,
                  state: "completed",
                  expiresAt: now,
                  createdAt: now,
                },
              ]
            : [],
        },
      });
    }
    if (
      ["/v1/channels", "/v1/bots", "/v1/sessions", "/v1/api-keys"].includes(path) &&
      method === "GET"
    ) {
      return route.fulfill({ json: { items: [] } });
    }
    if (
      path.startsWith("/v1/files/") ||
      path === "/v1/folders" ||
      path === "/v1/files/bulk/trash"
    ) {
      return route.fulfill({
        status: method === "DELETE" ? 204 : 200,
        json: method === "DELETE" ? undefined : activeFiles[1],
      });
    }
    return route.fulfill({
      status: 404,
      json: { error: { code: "not_found", message: `Unhandled fixture ${method} ${path}` } },
    });
  });
  await installPreferencesApi(page);
}

function collectRuntimeErrors(page: Page) {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(`pageerror: ${error.message}`));
  page.on("console", (message) => {
    if (message.type() === "error")
      errors.push(`console: ${message.text()} (${message.location().url})`);
  });
  return errors;
}

test.beforeEach(async ({ page }) => installApi(page));

test("files renders, selects, previews, and exposes actions", async ({ page, isMobile }) => {
  test.skip(
    isMobile,
    "desktop virtualized interaction is covered separately from mobile navigation",
  );
  const errors = collectRuntimeErrors(page);
  await page.goto("/files");
  const file = page.getByRole("row", { name: "fixture.txt", exact: true });
  await expect(file).toBeVisible();
  await file.click();
  await expect(file).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("button", { name: "Download", exact: true })).toBeVisible();
  await file.dblclick();
  await expect(page.getByRole("heading", { name: "fixture.txt" })).toBeVisible();
  await expect(page.getByText("fixture preview")).toBeVisible();
  expect(errors).toEqual([]);
});

test("files loads additional cursor pages while virtualized", async ({ page, isMobile }) => {
  test.skip(isMobile, "desktop covers the scroll-driven virtualizer sentinel");
  await page.goto("/files?path=%2F&query=load-more&view=list");
  const list = page.getByRole("grid", { name: "Files and folders" });
  await expect(list).toBeVisible();
  await expect(page.getByText("load-more-001.txt", { exact: true })).toBeVisible();
  await list.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
    element.dispatchEvent(new Event("scroll", { bubbles: true }));
  });
  await expect(
    list.getByRole("row", { name: "loaded-second-page.txt", exact: true }),
  ).toBeVisible();
  expect(await list.getByRole("row").count()).toBeLessThan(100);
});
test("grid image previews stay bounded and stable while scrolling and switching views", async ({
  page,
}) => {
  const imageData = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 64;
    canvas.height = 32;
    const context = canvas.getContext("2d")!;
    context.fillStyle = "#4b8db8";
    context.fillRect(0, 0, 64, 32);
    return canvas.toDataURL("image/png").split(",")[1];
  });
  const files = Array.from({ length: 200 }, (_, index) => ({
    ...activeFiles[1],
    id: `aaaaaaaa-aaaa-4aaa-8aaa-${String(index).padStart(12, "0")}`,
    name: `photo-${String(index).padStart(3, "0")}.png`,
    mimeType: "image/png",
  }));
  const requested: URL[] = [];
  let releaseImages!: () => void;
  const imagesReady = new Promise<void>((resolve) => {
    releaseImages = resolve;
  });
  let secondPage = false;
  await page.route("**/api/v1/files?*", async (route) => {
    const url = new URL(route.request().url());
    const next = url.searchParams.has("cursor");
    secondPage ||= next;
    await route.fulfill({
      json: next
        ? { items: files.slice(100) }
        : { items: files.slice(0, 100), nextCursor: "photos-2" },
    });
  });
  await page.route("**/api/v1/files/*/content/*", async (route) => {
    const url = new URL(route.request().url());
    requested.push(url);
    await imagesReady;
    if (url.pathname.includes(files[0].id)) {
      await route.fulfill({ status: 415, json: { error: { code: "image_not_resizable" } } });
    } else {
      await route.fulfill({
        contentType: "image/png",
        body: Buffer.from(imageData, "base64"),
      });
    }
  });
  await page.goto("/files?view=list");
  const grid = page.getByRole("grid", { name: "Files and folders" });
  await expect(grid.getByText("photo-000.png", { exact: true })).toBeVisible();
  expect(requested).toHaveLength(0);
  await page.getByRole("button", { name: "Grid view", exact: true }).click();
  await expect.poll(() => requested.length).toBeGreaterThan(0);
  expect(requested.length).toBeLessThan(80);
  const firstPreview = grid
    .getByRole("row", { name: "photo-001.png", exact: true })
    .getByTestId("file-grid-preview");
  const before = await firstPreview.boundingBox();
  releaseImages();
  await expect
    .poll(() =>
      firstPreview.locator("img").evaluate((image: HTMLImageElement) => image.naturalWidth),
    )
    .toBeGreaterThan(0);
  await expect(firstPreview.locator("img")).toBeVisible();
  const after = await firstPreview.boundingBox();
  expect(after?.width).toBeCloseTo(before?.width ?? 0, 0);
  expect(after?.height).toBeCloseTo(before?.height ?? 0, 0);
  const failed = grid.getByRole("row", { name: "photo-000.png", exact: true });
  await expect(failed.locator("img")).toHaveCount(0);
  await expect(failed.getByTestId("file-grid-preview").locator("svg")).toBeVisible();
  await failed.hover();
  await failed.locator('[data-slot="checkbox-control"]').click();
  await expect(failed).toHaveAttribute("aria-selected", "true");
  await failed.focus();
  await page.keyboard.press("ArrowRight");
  await expect(grid.getByRole("row", { name: "photo-001.png", exact: true })).toBeFocused();
  for (const url of requested) {
    expect(["208", "416"]).toContain(url.searchParams.get("w"));
    expect(url.searchParams.has("h")).toBe(false);
    expect(url.searchParams.get("q")).toBe("80");
    expect(url.searchParams.get("v")).toBe("1");
  }
  await grid.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
  });
  await expect.poll(() => secondPage).toBe(true);
  await expect.poll(() => grid.getByRole("row").count()).toBeLessThan(100);
  await grid.evaluate((element) => {
    element.scrollTop = element.scrollHeight;
  });
  await expect(grid.getByText("photo-199.png", { exact: true })).toBeVisible();
  // Every recycled image must still point at its own row's file.
  for (const row of await grid.getByRole("row").all()) {
    const name = (await row.getAttribute("aria-label")) ?? (await row.innerText());
    const image = row.locator("img");
    if (await image.count()) {
      const source = await image.getAttribute("src");
      const photo = name.match(/photo-(\d+)\.png/);
      if (photo) expect(source).toContain(files[Number(photo[1])].id);
    }
  }
  await page.getByRole("button", { name: "List view", exact: true }).click();
  await expect(grid.locator("img")).toHaveCount(0);
  const requestsBeforeListScroll = requested.length;
  await grid.evaluate((element) => {
    element.scrollTop = 0;
  });
  await expect(grid.getByText("photo-000.png", { exact: true })).toBeVisible();
  expect(requested.length).toBe(requestsBeforeListScroll);
});

test("thumbnail preferences persist, resize grid requests, and disable image fetching", async ({
  page,
}) => {
  const preferences = await installPreferencesApi(page);
  const requested: URL[] = [];
  await page.route("**/api/v1/files?*", (route) =>
    route.fulfill({
      json: { items: [{ ...activeFiles[1], name: "photo.png", mimeType: "image/png" }] },
    }),
  );
  await page.route("**/api/v1/files/*/content/*", (route) => {
    requested.push(new URL(route.request().url()));
    return route.fulfill({ status: 415 });
  });
  await page.goto("/settings/appearance");
  const toggle = page.getByRole("switch", { name: "Show thumbnails", exact: true });
  const width = page.getByRole("textbox", { name: "Thumbnail width (pixels)", exact: true });
  await expect(toggle).toBeChecked();
  await expect(width).toHaveValue("208");
  await width.fill("320");
  await width.blur();
  await expect.poll(() => preferences.current().files.thumbnailWidth).toBe(320);
  await page.goto("/files?view=grid");
  await expect.poll(() => requested.length).toBeGreaterThan(0);
  expect(["320", "640"]).toContain(requested[0].searchParams.get("w"));
  expect(requested[0].searchParams.has("h")).toBe(false);
  await page.goto("/settings/appearance");
  await expect(width).toHaveValue("320");
  await toggle.press("Space");
  await expect.poll(() => preferences.current().files.thumbnails).toBe(false);
  await expect(width).toBeDisabled();
  requested.length = 0;
  await page.goto("/files?view=grid");
  const row = page.getByRole("row", { name: "photo.png", exact: true });
  await expect(row).toBeVisible();
  await expect(row.locator("img")).toHaveCount(0);
  expect(requested).toHaveLength(0);
  await page.reload();
  await expect(row).toBeVisible();
  expect(requested).toHaveLength(0);
  await page.goto("/settings/appearance");
  await expect(toggle).not.toBeChecked();
  await toggle.press("Space");
  await expect.poll(() => preferences.current().files.thumbnails).toBe(true);
  await expect(width).toHaveValue("320");
  await page.goto("/files?view=grid");
  await expect.poll(() => requested.length).toBeGreaterThan(0);
  expect(["320", "640"]).toContain(requested[0].searchParams.get("w"));
});

test("encrypted files show a lock indicator in list and grid views with preview status", async ({
  page,
}) => {
  await installPreferencesApi(page);
  const encrypted = {
    ...activeFiles[1],
    id: "77777777-7777-4777-8777-777777777777",
    name: "encrypted.txt",
    encryption: true,
  };
  const plain = {
    ...activeFiles[1],
    id: "88888888-8888-4888-8888-888888888888",
    name: "plain.txt",
    encryption: false,
  };
  await page.route("**/api/v1/files?*", (route) =>
    route.fulfill({ json: { items: [encrypted, plain] } }),
  );
  await page.route("**/api/v1/files/*/content/*", (route) =>
    route.fulfill({ contentType: "text/plain", body: "preview text" }),
  );
  await page.goto("/files");
  const encryptedRow = page.getByRole("row", { name: "encrypted.txt", exact: true });
  const plainRow = page.getByRole("row", { name: "plain.txt", exact: true });
  await expect(encryptedRow).toBeVisible();
  await expect(encryptedRow.getByTestId("encryption-indicator")).toBeVisible();
  await expect(encryptedRow.getByTestId("encryption-indicator")).toHaveAttribute(
    "title",
    "Encrypted",
  );
  await expect(plainRow.getByTestId("encryption-indicator")).toHaveCount(0);

  await page.goto("/files?view=grid");
  await expect(
    page
      .getByRole("row", { name: "encrypted.txt", exact: true })
      .getByTestId("encryption-indicator"),
  ).toBeVisible();
  await expect(
    page.getByRole("row", { name: "plain.txt", exact: true }).getByTestId("encryption-indicator"),
  ).toHaveCount(0);

  await page.goto("/files");
  await page.getByRole("row", { name: "encrypted.txt", exact: true }).dblclick();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("Encrypted");
  await expect(dialog.getByText(/Not encrypted/)).toHaveCount(0);
  await dialog.getByRole("button", { name: "Close viewer", exact: true }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole("row", { name: "plain.txt", exact: true }).dblclick();
  await expect(page.getByRole("dialog")).toContainText("Not encrypted");
});

test("encryption indicator appearance setting defaults on and can be turned off", async ({
  page,
}) => {
  const preferences = await installPreferencesApi(page);
  await page.goto("/settings/appearance");
  const toggle = page.getByRole("switch", { name: "Show encryption indicator", exact: true });
  await expect(toggle).toBeChecked();

  await page.goto("/files");
  const row = page.getByRole("row", { name: "fixture.txt", exact: true });
  await expect(row.getByTestId("encryption-indicator")).toBeVisible();
  await expect(
    page.getByRole("row", { name: "Documents", exact: true }).getByTestId("encryption-indicator"),
  ).toHaveCount(0);

  await page.goto("/settings/appearance");
  await expect(toggle).toBeChecked();
  await toggle.press("Space");
  await expect.poll(() => preferences.current().files.showEncryptionIndicator).toBe(false);
  expect(preferences.patches).toContainEqual({ files: { showEncryptionIndicator: false } });

  await page.goto("/files");
  await expect(row).toBeVisible();
  await expect(page.getByTestId("encryption-indicator")).toHaveCount(0);

  await page.goto("/settings/appearance");
  await expect(toggle).not.toBeChecked();
  await toggle.press("Space");
  await expect.poll(() => preferences.current().files.showEncryptionIndicator).toBe(true);

  await page.goto("/files");
  await expect(row.getByTestId("encryption-indicator")).toBeVisible();
});

test("tasks uses RiverPro job data", async ({ page }) => {
  await page.goto("/tasks");
  await expect(page.getByRole("heading", { name: "Tasks" })).toBeVisible();
  await expect(page.getByRole("link", { name: "teldrive_upload_cleanup #42" })).toBeVisible();
  await expect(page.getByText("maintenance queue", { exact: true })).toBeVisible();
});

test("storage dashboard shows usage, distribution, cleanup, and activity", async ({ page }) => {
  await page.goto("/storage");
  await expect(page.getByRole("heading", { name: "Storage", exact: true })).toBeVisible();
  await expect(page.getByText("Data added per day", { exact: true })).toBeVisible();
  await expect(page.getByText("Storage composition", { exact: true })).toBeVisible();
  await expect(page.getByText("Telegram channel distribution", { exact: true })).toBeVisible();
  await expect(page.getByText("Cleanup opportunities", { exact: true })).toBeVisible();
  await expect(page.getByText("Recent storage activity", { exact: true })).toBeVisible();
  await expect(page.getByText("Data health", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Upload health", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Largest items", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Maintenance jobs", { exact: true })).toHaveCount(0);
});

test("storage chart defaults to 60 days and supports 7, 30, and 90 days", async ({ page }) => {
  await page.goto("/storage");
  const ranges = page.getByRole("group", { name: "Chart date range", exact: true });
  await expect(ranges.getByRole("button", { name: "60 days", exact: true })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  for (const days of [60, 90, 30, 7]) {
    await ranges.getByRole("button", { name: `${days} days`, exact: true }).click();
    const chart = page.getByRole("group", {
      name: `Daily data added over the last ${days} days`,
      exact: true,
    });
    await expect(chart.getByRole("button")).toHaveCount(days);
    await expect(chart.getByRole("button").last()).toHaveAttribute("aria-label", /54\.5.*added/);
    await chart.getByRole("button").first().focus();
    await expect(chart.getByRole("button").first()).toHaveAttribute("aria-pressed", "true");
    await expect(chart.locator("text").first()).toHaveText("0 byte");
  }
});

for (const scenario of ["empty", "zero", "single"] as const) {
  test(`storage chart handles ${scenario} history`, async ({ page }) => {
    await page.route("**/v1/storage/stats", (route) =>
      route.fulfill({
        json: {
          summary: {
            logicalBytes: 0,
            activeFiles: 0,
            activeFolders: 0,
            trashedFiles: 0,
            trashBytes: 0,
          },
          growth: Array.from(
            { length: scenario === "empty" ? 0 : scenario === "single" ? 1 : 90 },
            (_, index) => ({
              day: new Date(Date.UTC(2026, 4, 2 + index)).toISOString().slice(0, 10),
              addedBytes: scenario === "single" ? 1024 : 0,
              logicalBytes: scenario === "single" ? 1024 : 0,
            }),
          ),
          categories: [],
          channels: [],
          activity: [],
          cleanup: {
            trashBytes: 0,
            staleUploadBytes: 0,
            staleUploads: 0,
            totalReclaimableBytes: 0,
          },
        },
      }),
    );
    await page.goto("/storage");
    if (scenario === "empty") {
      await expect(page.getByText("No storage history is available.")).toBeVisible();
      await page.getByRole("button", { name: "90 days", exact: true }).click();
      await expect(page.getByText("No storage history is available.")).toBeVisible();
    } else {
      const chart = page.getByRole("group", {
        name: "Daily data added over the last 60 days",
        exact: true,
      });
      await expect(chart.getByRole("button")).toHaveCount(scenario === "single" ? 1 : 60);
      await expect(chart.locator("path")).not.toHaveAttribute("d", /NaN|Infinity/);
      await chart.getByRole("button").last().click();
      await expect(chart.getByRole("button").last()).toHaveAttribute("aria-pressed", "true");
    }
  });
}

test("settings exposes all Teldrive areas", async ({ page, isMobile }) => {
  await page.goto("/settings");
  await expect(page.getByRole("heading", { name: "Account" })).toBeVisible();
  if (isMobile) await page.getByRole("button", { name: "Open settings navigation" }).click();
  const navigation = page.locator('nav[aria-label="Settings navigation"]:visible');
  await expect(navigation).toBeVisible();
  for (const label of [
    "Overview",
    "Channels",
    "Bots",
    "Sessions",
    "API keys",
    "Uploads",
    "Periodic Jobs",
    "Appearance",
  ]) {
    await expect(navigation.getByRole("link", { name: label, exact: true }).first()).toBeVisible();
  }
});

test("task detail is the exact detail surface", async ({ page }) => {
  await page.goto("/tasks/42");
  await expect(page.getByRole("heading", { name: "Clean stale uploads" })).toBeVisible();
  await expect(page.getByText("Arguments", { exact: true })).toBeVisible();
  await expect(page.getByText("Output", { exact: true })).toBeVisible();
  await expect(page.getByText("Attempts", { exact: true })).toBeVisible();
});

test("periodic jobs appears in settings with the editor", async ({ page }) => {
  await page.goto("/settings/periodic-jobs");
  await expect(page.locator("h1").filter({ hasText: "Periodic Jobs" })).toBeVisible();
  await page.getByRole("button", { name: "Add periodic job" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
});

test("periodic job template selection stays selected in the creator", async ({ page }) => {
  await page.goto("/settings/periodic-jobs");
  await page.getByRole("button", { name: "Add periodic job" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  const jobId = dialog.getByRole("textbox", { name: /Job ID/ });
  const kind = dialog.getByRole("textbox", { name: /Worker kind/ });
  const cron = dialog.getByRole("textbox", { name: /Cron expression/ });
  await expect(jobId).toHaveValue("teldrive-upload-cleanup");
  await expect(kind).toHaveValue("teldrive_upload_cleanup");

  await dialog.getByRole("button", { name: /Job template/ }).click();
  await page.getByRole("option", { name: /Folder size rollup/ }).click();
  await expect(jobId).toHaveValue("teldrive-folder-size-rollup");
  await expect(kind).toHaveValue("teldrive_rollup_folder_sizes");
  await expect(cron).toHaveValue("0 * * * *");
  await expect(dialog.getByRole("button", { name: /Job template/ })).toContainText(
    "Folder size rollup",
  );

  await dialog.getByRole("button", { name: /Job template/ }).click();
  await page.getByRole("option", { name: /Upload cleanup/ }).click();
  await expect(jobId).toHaveValue("teldrive-upload-cleanup");
  await expect(kind).toHaveValue("teldrive_upload_cleanup");
  await expect(cron).toHaveValue("*/5 * * * *");
});

test("periodic job controls are icon buttons with row-scoped pending state", async ({ page }) => {
  let paused = false;
  // Refetches after mutation must reflect the pause, not the static base fixture.
  await page.route("**/api/v1/periodic-jobs", (route) =>
    route.fulfill({
      json: {
        jobs: [
          { id: "teldrive-upload-cleanup", kind: "teldrive_upload_cleanup", paused },
          { id: "custom-periodic-job", kind: "teldrive_upload_cleanup", paused: false },
        ],
      },
    }),
  );
  let releasePause!: () => void;
  const pauseResponse = new Promise<void>((resolve) => {
    releasePause = resolve;
  });
  await page.route("**/api/v1/periodic-jobs/teldrive-upload-cleanup/pause", async (route) => {
    await pauseResponse;
    paused = true;
    await route.fulfill({
      json: {
        id: "teldrive-upload-cleanup",
        kind: "teldrive_upload_cleanup",
        args: { batchSize: 100 },
        queue: "maintenance",
        priority: 2,
        maxAttempts: 10,
        tags: ["teldrive", "cleanup", "uploads"],
        cronExpression: "*/5 * * * *",
        cronTimezone: "UTC",
        nextRunAt: new Date().toISOString(),
        paused: true,
        createdAt: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      },
    });
  });

  await page.goto("/settings/periodic-jobs");
  const firstPause = page.getByRole("button", { name: "Pause teldrive-upload-cleanup" });
  const secondPause = page.getByRole("button", { name: "Pause custom-periodic-job" });
  await expect(page.getByRole("button", { name: "Edit teldrive-upload-cleanup" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Delete teldrive-upload-cleanup" })).toBeVisible();

  await firstPause.click();
  await expect(firstPause).toBeDisabled();
  await expect(secondPause).toBeEnabled();
  releasePause();
  await expect(page.getByRole("button", { name: "Resume teldrive-upload-cleanup" })).toBeVisible();
});

test("periodic jobs can run now with row-scoped pending and retry after failure", async ({
  page,
}) => {
  let calls = 0;
  let release!: () => void;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route("**/api/v1/periodic-jobs/teldrive-upload-cleanup/run", async (route) => {
    expect(route.request().method()).toBe("POST");
    calls++;
    if (calls === 1) {
      await pending;
      await route.fulfill({
        status: 500,
        json: { error: { code: "internal", message: "Failed" } },
      });
    } else {
      await route.fulfill({ status: 201, json: { id: "42", status: "available" } });
    }
  });
  await page.goto("/settings/periodic-jobs");
  const card = page
    .locator('[data-slot="card"]')
    .filter({ has: page.getByRole("heading", { name: "teldrive-upload-cleanup", exact: true }) });
  const run = card.getByRole("button", { name: "Run now", exact: true });
  await expect(run.locator("svg")).toBeVisible();
  await expect(run).toHaveText("");
  await run.focus();
  await expect(page.getByRole("tooltip", { name: "Run now", exact: true })).toBeVisible();
  await run.click();
  await expect(run).toBeDisabled();
  await expect(page.getByRole("button", { name: "Run now", exact: true }).last()).toBeEnabled();
  release();
  await expect(page.getByText("Could not queue job", { exact: true })).toBeVisible();
  await expect(run).toBeEnabled();
  await run.click();
  await expect(page.getByText("Job queued", { exact: true })).toBeVisible();
  expect(calls).toBe(2);
  await expect(card.getByRole("button", { name: "Pause teldrive-upload-cleanup" })).toBeVisible();
});

test("tasks retain monitoring without a manual task launcher", async ({ page }) => {
  await page.goto("/tasks");
  await expect(page.getByRole("heading", { name: "Tasks", exact: true })).toBeVisible();
  await expect(page.getByText("Task activity", { exact: true })).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Search tasks" })).toBeVisible();
  await expect(page.getByRole("button", { name: /new task/i })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "New task", exact: true })).toHaveCount(0);
  await page.route("**/api/v1/jobs**", async (route) => {
    if (new URL(route.request().url()).pathname === "/api/v1/jobs") {
      return route.fulfill({ json: { tasks: [], meta: {} } });
    }
    return route.fallback();
  });
  await page.reload();
  await expect(page.getByText("No tasks match these filters", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /new task/i })).toHaveCount(0);
});

test("trash exposes restore and permanent deletion", async ({ page }) => {
  await page.goto("/trash");
  await expect(page.getByRole("heading", { name: "Trash" })).toBeVisible();
  await expect(page.getByText("deleted.txt", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Restore" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Delete forever" })).toBeVisible();
});

test("search shortcut focuses header search and submits file queries", async ({ page }) => {
  await page.goto("/files");
  await expect(page.getByRole("grid", { name: "Files and folders" })).toBeVisible();
  await page.keyboard.press("Control+KeyK");
  const input = page.getByRole("textbox", { name: "Search files" });
  await expect(input).toBeFocused();
  await input.fill("fixture");
  await input.press("Enter");
  await expect(page).toHaveURL(/\/search\?q=fixture/);
  await expect(page.getByRole("row", { name: "fixture.txt", exact: true })).toBeVisible();
});

test("mobile navigation opens and reaches Tasks", async ({ page, isMobile }) => {
  test.skip(!isMobile, "mobile-only navigation");
  await page.goto("/files");
  await page.getByRole("button", { name: "Open navigation" }).click();
  const dialog = page.getByRole("dialog", { name: "Navigation" });
  await expect(dialog).toBeVisible();
  await dialog.getByRole("link", { name: "Tasks", exact: true }).click();
  await expect(page).toHaveURL(/\/tasks$/);
});

test("auth guard redirects before protected UI renders", async ({ page }) => {
  await page.route("**/api/v1/me", async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 350));
    await route.fulfill({
      status: 401,
      json: { error: { code: "unauthorized", message: "Authentication required" } },
    });
  });

  const navigation = page.goto("/");
  await page.waitForTimeout(100);
  await expect(page.getByText("Cloud drive", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Files" })).toHaveCount(0);
  await navigation;
  await expect(page).toHaveURL(/\/login\?redirect=/);
  await expect(page.getByRole("heading", { name: "Sign in with Telegram" })).toBeVisible();
});

test("Telegram login surface renders independently", async ({ page }) => {
  await page.goto("/login");
  await expect(page.getByRole("heading", { name: "Sign in with Telegram" })).toBeVisible();
  await expect(page.getByText("Phone", { exact: true })).toBeVisible();
  await expect(page.getByText("QR code", { exact: true })).toBeVisible();
});

test("React Aria drop zone and file trigger complete an upload", async ({ page, isMobile }) => {
  test.skip(isMobile, "desktop upload interaction");
  await page.goto("/files");
  const dropZone = page.getByTestId("file-drop-zone");
  await expect(dropZone).toHaveAttribute("data-rac", "");

  const completed = page.waitForRequest((request) =>
    request.url().endsWith("/api/v1/uploads/66666666-6666-4666-8666-666666666666/complete"),
  );
  await page
    .locator('input[type="file"]')
    .first()
    .setInputFiles({
      name: "dropped.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("hello world!"),
    });
  await completed;
  await expect(page.getByText("dropped.txt", { exact: true })).toBeVisible();
  await expect(page.getByText("completed", { exact: true })).toBeVisible();
});

test("files create-folder dialog uses  design controls", async ({ page, isMobile }) => {
  test.skip(isMobile, "desktop file toolbar");
  await page.goto("/files");
  await page.getByRole("button", { name: "New folder" }).click();
  const dialog = page.getByRole("dialog", { name: "Create folder" });
  await dialog.getByRole("textbox", { name: "Folder name" }).fill("Projects");
  await dialog.getByRole("button", { name: "Create folder" }).click();
  await expect(dialog).toBeHidden();
});

test("upload settings use HeroUI controls and save choices to the account", async ({ page }) => {
  const preferences = await installPreferencesApi(page);
  await page.goto("/settings/uploads");
  const encryption = page.getByRole("switch", { name: "Encrypt uploaded files" });
  await expect(encryption).not.toBeChecked();
  await encryption.press("Space");
  await page.getByRole("button", { name: /rename new file/i }).click();
  await page.getByRole("option", { name: "Replace existing", exact: true }).click();
  await expect(encryption).toBeChecked();
  await expect(page.getByRole("button", { name: /replace existing/i })).toBeVisible();
  await expect
    .poll(() => preferences.current().uploads)
    .toMatchObject({ encryption: true, conflictPolicy: "replace" });
  expect(preferences.patches).toContainEqual({ uploads: { encryption: true } });
  expect(preferences.patches).toContainEqual({ uploads: { conflictPolicy: "replace" } });
});

test("running RiverPro job can be cancelled", async ({ page }) => {
  await page.goto("/tasks");
  const cancelled = page.waitForRequest(
    (request) => request.method() === "POST" && request.url().endsWith("/api/v1/jobs/42/cancel"),
  );
  await page.getByRole("button", { name: /^Cancel teldrive_upload_cleanup #42$/ }).click();
  await cancelled;
  await expect(page.getByRole("link", { name: "teldrive_upload_cleanup #42" })).toBeHidden();
});

for (const [route, heading] of [
  ["/settings/reader", "Reader"],
  ["/settings/player", "Player"],
] as const) {
  test(`${route} renders without runtime errors`, async ({ page }) => {
    const errors = collectRuntimeErrors(page);
    await page.goto(route);
    await expect(page.getByRole("heading", { name: heading, exact: true, level: 1 })).toBeVisible();
    expect(errors).toEqual([]);
  });
}

test.describe("visual regression for every active surface", () => {
  for (const [name, route, heading] of [
    ["files", "/files", null],
    ["storage", "/storage", "Storage"],
    ["tasks", "/tasks", "Tasks"],
    ["trash", "/trash", "Trash"],
    ["settings-overview", "/settings", "Account"],
    ["settings-channels", "/settings/channels", "Storage channels"],
    ["settings-bots", "/settings/bots", "Telegram bots"],
    ["settings-sessions", "/settings/sessions", "Sessions"],
    ["settings-api-keys", "/settings/api-keys", "API keys"],
    ["settings-uploads", "/settings/uploads", "Uploads"],
    ["settings-periodic-jobs", "/settings/periodic-jobs", "Periodic Jobs"],
    ["settings-appearance", "/settings/appearance", "Appearance"],
    ["task-detail", "/tasks/42", "Clean stale uploads"],
    ["login", "/login", "Sign in with Telegram"],
  ] as const) {
    test(name, async ({ page }, testInfo) => {
      const errors = collectRuntimeErrors(page);
      await page.clock.setFixedTime(new Date(now));
      await page.goto(route);
      if (heading) {
        await expect(
          page.getByRole("heading", { name: heading, exact: true }).last(),
        ).toBeVisible();
      } else {
        await expect(page.getByRole("row", { name: "fixture.txt", exact: true })).toBeVisible();
      }
      await page.evaluate(async () => {
        await document.fonts.ready;
        await Promise.all([...document.images].map((image) => image.decode().catch(() => {})));
      });
      if (process.env.TELDRIVE_VISUAL_TESTS === "1") {
        await expect(page).toHaveScreenshot(`${testInfo.project.name}-${name}.png`, {
          fullPage: true,
          caret: "hide",
        });
      }
      expect(errors).toEqual([]);
    });
  }
});
