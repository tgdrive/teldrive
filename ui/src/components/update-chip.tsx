import { Button, Chip, Spinner } from "@heroui/react";
import { useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { $api } from "@/api/client";
import { userMessage } from "@/api/errors";
import { AppDialog } from "@/components/dialogs/app-dialog";
import { useAppLocale } from "@/lib/locale";
import ArrowUpRightFromSquareIcon from "~icons/gravity-ui/arrow-up-right-from-square";

type UpdatePhase = "idle" | "installing" | "restarting" | "timeout";

const POLL_INTERVAL_MS = 1500;
const INITIAL_RESTART_DELAY_MS = 1500;
const MAX_POLL_ATTEMPTS = 40;

function blockReasonMessage(
  reason: string | undefined,
  t: (key: string, vars?: Record<string, string | number>) => string,
) {
  switch (reason) {
    case "container":
      return t("update.blockedContainer");
    case "nix":
      return t("update.blockedNix");
    case "not_writable":
      return t("update.blockedNotWritable");
    case "unsupported_platform":
      return t("update.blockedUnsupportedPlatform");
    default:
      return t("update.blockedGeneric");
  }
}

export function UpdateChip({ canManage }: { canManage: boolean }) {
  const { t } = useAppLocale();
  const [open, setOpen] = useState(false);
  const [phase, setPhase] = useState<UpdatePhase>("idle");
  const pollTimerRef = useRef<number | undefined>(undefined);
  const mountedRef = useRef(true);

  const { data } = $api.useQuery(
    "get",
    "/v1/system/update",
    {},
    {
      enabled: canManage,
      staleTime: 1000 * 60 * 30,
      retry: false,
      refetchOnWindowFocus: false,
    },
  );
  const applyUpdate = $api.useMutation("post", "/v1/system/update");

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (pollTimerRef.current) window.clearTimeout(pollTimerRef.current);
    };
  }, []);

  if (!canManage || !data?.updateAvailable || !data.latestVersion) {
    return null;
  }

  const latestVersion = data.latestVersion;
  const busy = phase === "installing" || phase === "restarting";

  const waitForRestart = (previousVersion: string, targetVersion: string) => {
    let attempts = 0;
    let sawOffline = false;

    const poll = async () => {
      if (!mountedRef.current) return;
      attempts += 1;
      try {
        const response = await fetch("/api/health/ready", { cache: "no-store" });
        if (response.ok) {
          const payload = (await response.json().catch(() => null)) as { version?: string } | null;
          const versionChanged = Boolean(payload?.version && payload.version !== previousVersion);
          if (sawOffline || versionChanged || attempts >= 2) {
            toast.success(t("update.completed", { version: targetVersion }));
            window.location.reload();
            return;
          }
        } else {
          sawOffline = true;
        }
      } catch {
        sawOffline = true;
      }

      if (!mountedRef.current) return;
      if (attempts >= MAX_POLL_ATTEMPTS) {
        setPhase("timeout");
        return;
      }
      pollTimerRef.current = window.setTimeout(() => {
        void poll();
      }, POLL_INTERVAL_MS);
    };

    pollTimerRef.current = window.setTimeout(() => {
      void poll();
    }, INITIAL_RESTART_DELAY_MS);
  };

  const handleInstall = async () => {
    setPhase("installing");
    try {
      const result = await applyUpdate.mutateAsync({
        body: { version: latestVersion },
      });
      if (result.status === "up_to_date") {
        setPhase("idle");
        setOpen(false);
        toast.success(t("update.alreadyUpToDate", { version: result.targetVersion }));
        return;
      }
      if (result.restarting) {
        setPhase("restarting");
        waitForRestart(result.previousVersion, result.targetVersion);
        return;
      }
      setPhase("idle");
      setOpen(false);
      toast.success(t("update.completedManualRestart", { version: result.targetVersion }));
    } catch (error) {
      setPhase("idle");
      toast.error(t("update.failed"), { description: userMessage(error) });
    }
  };

  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-label={t("update.availableAria", { version: latestVersion })}
        className="inline-flex shrink-0 cursor-pointer items-center rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      >
        <Chip size="sm" variant="soft" color="accent" className="px-2 py-0 text-[11px] font-medium">
          {t("update.chip")}
        </Chip>
      </button>

      <AppDialog
        open={open}
        onOpenChange={(nextOpen) => {
          if (busy) return;
          setOpen(nextOpen);
          if (!nextOpen) setPhase("idle");
        }}
        isDismissable={!busy}
        isCloseDisabled={busy}
        size="md"
        title={t("update.modalTitle")}
        description={t("update.versionTransition", {
          current: data.currentVersion,
          latest: latestVersion,
        })}
        footer={
          <div className="flex w-full items-center justify-between gap-2">
            <div>
              {data.releaseUrl ? (
                <a
                  href={data.releaseUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1.5 text-xs font-medium text-accent hover:underline"
                >
                  {t("update.viewReleaseNotes")}
                  <ArrowUpRightFromSquareIcon className="size-3.5" />
                </a>
              ) : null}
            </div>
            <div className="flex items-center gap-2">
              {phase === "timeout" ? (
                <Button variant="primary" size="sm" onPress={() => window.location.reload()}>
                  {t("update.reloadAction")}
                </Button>
              ) : (
                <>
                  <Button
                    variant="secondary"
                    size="sm"
                    isDisabled={busy}
                    onPress={() => setOpen(false)}
                  >
                    {t("update.close")}
                  </Button>
                  {data.canSelfUpdate ? (
                    <Button
                      variant="primary"
                      size="sm"
                      isDisabled={busy}
                      onPress={() => void handleInstall()}
                    >
                      {phase === "installing"
                        ? t("update.installing")
                        : phase === "restarting"
                          ? t("update.restartingShort")
                          : t("update.installAction")}
                    </Button>
                  ) : null}
                </>
              )}
            </div>
          </div>
        }
      >
        <div className="space-y-3 text-sm">
          <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
            <Chip size="sm" variant="tertiary">
              {data.currentVersion}
            </Chip>
            <span aria-hidden="true">→</span>
            <Chip size="sm" variant="soft" color="accent">
              {latestVersion}
            </Chip>
            <Chip size="sm" variant="tertiary">
              {data.platform}
            </Chip>
          </div>

          {phase === "restarting" ? (
            <div className="flex items-center gap-2.5 rounded-xl border border-border bg-default/20 px-3 py-2.5 text-xs text-foreground">
              <Spinner size="sm" />
              <span>{t("update.restarting")}</span>
            </div>
          ) : phase === "timeout" ? (
            <p className="rounded-xl border border-border bg-default/20 px-3 py-2.5 text-xs text-muted">
              {t("update.restartTimeout")}
            </p>
          ) : data.canSelfUpdate ? (
            <p className="text-xs leading-relaxed text-muted">{t("update.selfUpdateHint")}</p>
          ) : (
            <p className="rounded-xl border border-border bg-default/20 px-3 py-2.5 text-xs leading-relaxed text-muted">
              {blockReasonMessage(data.blockReason, t)}
            </p>
          )}

          {data.releaseNotes ? (
            <div className="max-h-44 overflow-y-auto rounded-xl border border-border bg-default/10 p-3">
              <p className="mb-1.5 text-[11px] font-medium uppercase tracking-wider text-muted">
                {t("update.releaseNotesTitle")}
              </p>
              <pre className="whitespace-pre-wrap break-words font-sans text-xs leading-relaxed text-foreground/90">
                {data.releaseNotes}
              </pre>
            </div>
          ) : null}
        </div>
      </AppDialog>
    </>
  );
}
