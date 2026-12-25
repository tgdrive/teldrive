import { expect, type Page, test } from "@playwright/test";
import { installPreferencesApi } from "./fixtures/preferences";

type UpdateStatusFixture = {
  currentVersion: string;
  latestVersion?: string;
  updateAvailable: boolean;
  canSelfUpdate: boolean;
  blockReason?: "container" | "nix" | "not_writable" | "unsupported_platform" | "dev_build";
  platform: string;
  releaseUrl?: string;
  releaseNotes?: string;
};

async function installUpdateApi(
  page: Page,
  options: {
    capabilities?: string[];
    updateStatus: UpdateStatusFixture;
    onApply?: (body: unknown) => void;
  },
) {
  await page.route(
    (url) => url.pathname.startsWith("/api/"),
    async (route) => {
      const url = new URL(route.request().url());
      const path = url.pathname;
      if (path === "/api/v1/me") {
        return route.fulfill({
          json: {
            userId: 1,
            displayName: "Admin User",
            username: "admin",
            premium: false,
            role: "owner",
            capabilities: options.capabilities ?? ["system.maintenance"],
            createdAt: "2026-04-20T08:00:00Z",
          },
        });
      }
      if (path === "/api/v1/system/update" && route.request().method() === "GET") {
        return route.fulfill({ json: options.updateStatus });
      }
      if (path === "/api/v1/system/update" && route.request().method() === "POST") {
        const body = route.request().postDataJSON();
        options.onApply?.(body);
        return route.fulfill({
          json: {
            status: "updated",
            previousVersion: options.updateStatus.currentVersion,
            targetVersion: options.updateStatus.latestVersion ?? "v2.5.0",
            restarting: false,
            releaseUrl: options.updateStatus.releaseUrl,
          },
        });
      }
      if (path === "/api/v1/files/statistics/drive") {
        return route.fulfill({ json: { totalFiles: 1, totalBytes: 1, openUploads: 0 } });
      }
      return route.fulfill({ status: 404, json: { code: "not_found", title: "not found" } });
    },
  );
  await installPreferencesApi(page);
}

test("shows new update chip next to version and triggers update on click", async ({ page }) => {
  let appliedPayload: unknown = null;
  await page.setViewportSize({ width: 1280, height: 800 });
  await installUpdateApi(page, {
    updateStatus: {
      currentVersion: "v2.4.0",
      latestVersion: "v2.5.0",
      updateAvailable: true,
      canSelfUpdate: true,
      platform: "linux/amd64",
      releaseUrl: "https://github.com/tgdrive/teldrive/releases/tag/v2.5.0",
      releaseNotes: "Added cross-platform self-update.",
    },
    onApply: (body) => {
      appliedPayload = body;
    },
  });

  await page.goto("/settings");
  const chipButton = page.getByRole("button", { name: "Update available: v2.5.0" });
  await expect(chipButton).toBeVisible();
  await expect(chipButton).toContainText("New update");

  await chipButton.click();
  await expect(page.getByRole("heading", { name: "Update available" })).toBeVisible();
  await expect(page.getByText("Added cross-platform self-update.")).toBeVisible();

  await page.getByRole("button", { name: "Update now" }).click();
  await expect.poll(() => appliedPayload).toEqual({ version: "v2.5.0" });
});

test("hides update chip when running a non-release or up-to-date build", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await installUpdateApi(page, {
    updateStatus: {
      currentVersion: "dev",
      latestVersion: "v2.5.0",
      updateAvailable: false,
      canSelfUpdate: false,
      blockReason: "dev_build",
      platform: "linux/amd64",
    },
  });

  await page.goto("/settings");
  await expect(page.getByRole("heading", { name: "Account", exact: true })).toBeVisible();
  await expect(page.getByText("New update")).toBeHidden();
});

test("shows container instructions without install button when self-update is blocked", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await installUpdateApi(page, {
    updateStatus: {
      currentVersion: "v2.4.0",
      latestVersion: "v2.5.0",
      updateAvailable: true,
      canSelfUpdate: false,
      blockReason: "container",
      platform: "linux/arm64",
      releaseUrl: "https://github.com/tgdrive/teldrive/releases/tag/v2.5.0",
    },
  });

  await page.goto("/settings");
  await page.getByRole("button", { name: "Update available: v2.5.0" }).click();
  await expect(page.getByText(/Running inside a container/i)).toBeVisible();
  await expect(page.getByRole("button", { name: "Update now" })).toBeHidden();
});
