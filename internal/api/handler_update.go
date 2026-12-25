package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/tgdrive/teldrive/v2/internal/api/gen"
	"github.com/tgdrive/teldrive/v2/internal/updater"
)

const restartResponseFlushDelay = 350 * time.Millisecond

func (h *Handler) GetSystemUpdate(ctx context.Context, params gen.GetSystemUpdateParams) (gen.GetSystemUpdateRes, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	if h.Updater == nil {
		return nil, problem(http.StatusServiceUnavailable, "service_unavailable", "updater service is unavailable", ErrOperationUnavailable)
	}
	status, err := h.Updater.Check(ctx, params.Refresh.Or(false))
	if err != nil {
		return nil, mapUpdaterError(err)
	}
	out := gen.SystemUpdateStatus{
		CurrentVersion:  status.CurrentVersion,
		UpdateAvailable: status.UpdateAvailable,
		CanSelfUpdate:   status.CanSelfUpdate,
		Platform:        status.Platform,
	}
	if status.LatestVersion != "" {
		out.LatestVersion.SetTo(status.LatestVersion)
	}
	if status.BlockReason != "" {
		out.BlockReason.SetTo(gen.SelfUpdateBlockReason(status.BlockReason))
	}
	if status.ReleaseURL != "" {
		out.ReleaseUrl.SetTo(status.ReleaseURL)
	}
	if status.ReleaseNotes != "" {
		out.ReleaseNotes.SetTo(status.ReleaseNotes)
	}
	if status.PublishedAt != nil {
		out.PublishedAt.SetTo(*status.PublishedAt)
	}
	if !status.CheckedAt.IsZero() {
		out.CheckedAt.SetTo(status.CheckedAt)
	}
	return &out, nil
}

func (h *Handler) ApplySystemUpdate(ctx context.Context, req gen.OptSystemUpdateRequest) (gen.ApplySystemUpdateRes, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	if h.Updater == nil {
		return nil, problem(http.StatusServiceUnavailable, "service_unavailable", "updater service is unavailable", ErrOperationUnavailable)
	}
	var opts updater.ApplyOptions
	if body, ok := req.Get(); ok {
		opts.Version = body.Version.Or("")
	}
	result, err := h.Updater.Apply(ctx, opts)
	if err != nil {
		return nil, mapUpdaterError(err)
	}
	restarting := result.Status == "updated" && h.RequestRestart != nil
	out := gen.SystemUpdateResult{
		Status:          gen.SystemUpdateResultStatus(result.Status),
		PreviousVersion: result.PreviousVersion,
		TargetVersion:   result.TargetVersion,
		Restarting:      restarting,
	}
	if result.ReleaseURL != "" {
		out.ReleaseUrl.SetTo(result.ReleaseURL)
	}
	if restarting {
		trigger := h.RequestRestart
		time.AfterFunc(restartResponseFlushDelay, trigger)
	}
	return &out, nil
}

func mapUpdaterError(err error) error {
	switch {
	case errors.Is(err, updater.ErrUpdateInProgress):
		return problem(http.StatusConflict, "update_in_progress", err.Error(), err)
	case errors.Is(err, updater.ErrSelfUpdateUnsupported):
		return problem(http.StatusConflict, "self_update_unsupported", err.Error(), err)
	case errors.Is(err, updater.ErrReleaseNotFound), errors.Is(err, updater.ErrAssetNotFound):
		return problem(http.StatusBadRequest, "release_not_found", err.Error(), err)
	case errors.Is(err, updater.ErrChecksumMismatch), errors.Is(err, updater.ErrUpstreamUnavailable):
		return problem(http.StatusBadGateway, "update_upstream_error", err.Error(), err)
	default:
		return problem(http.StatusBadGateway, "update_failed", err.Error(), err)
	}
}
