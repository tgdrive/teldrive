using TypeSpec.Http;
using TypeSpec.OpenAPI;

namespace TelDrive;

model HealthStatus {
  status: "ok" | "degraded";
  version: string;
}

@tag("System")
@route("/health")
@useAuth(NoAuth)
namespace System {
  /** Process liveness check. */
  @get
  @route("/live")
  @operationId("healthLive")
  op live(): JsonResponse<200, HealthStatus>;

  /** Readiness check for PostgreSQL, migrations, and required runtime state. */
  @get
  @route("/ready")
  @operationId("healthReady")
  op ready(): JsonResponse<200, HealthStatus> | ErrorResponse<503>;
}

enum SelfUpdateBlockReason {
  container: "container",
  nix: "nix",
  notWritable: "not_writable",
  unsupportedPlatform: "unsupported_platform",
  devBuild: "dev_build",
}

model SystemUpdateStatus {
  currentVersion: string;
  latestVersion?: string;
  updateAvailable: boolean;
  canSelfUpdate: boolean;
  blockReason?: SelfUpdateBlockReason;
  platform: string;
  releaseUrl?: string;
  releaseNotes?: string;
  publishedAt?: utcDateTime;
  checkedAt?: utcDateTime;
}

model SystemUpdateRequest {
  /** Optional target release tag (for example, v2.1.0). Defaults to the latest GitHub release. */
  version?: string;
}

model SystemUpdateResult {
  status: "updated" | "up_to_date";
  previousVersion: string;
  targetVersion: string;
  restarting: boolean;
  releaseUrl?: string;
}

@tag("System")
@route("/v1/system")
@useAuth(TelDriveAuth)
namespace SystemUpdates {
  /** Check whether a newer TelDrive release is available and whether in-place self-update is supported. */
  @get
  @route("/update")
  @operationId("getSystemUpdate")
  op getUpdate(@query refresh?: boolean):
    | JsonResponse<200, SystemUpdateStatus>
    | ErrorResponse<401>
    | ErrorResponse<403>
    | ErrorResponse<502>
    | ErrorResponse<503>;

  /** Download, verify, and apply a TelDrive release update, then restart the server process. */
  @post
  @route("/update")
  @operationId("applySystemUpdate")
  op applyUpdate(@body body?: SystemUpdateRequest):
    | JsonResponse<200, SystemUpdateResult>
    | ErrorResponse<400>
    | ErrorResponse<401>
    | ErrorResponse<403>
    | ErrorResponse<409>
    | ErrorResponse<502>
    | ErrorResponse<503>;
}
