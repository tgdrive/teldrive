package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/divyam234/gimg/process"
	"github.com/google/uuid"

	"github.com/tgdrive/teldrive/v2/internal/api/gen"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/images"
	"github.com/tgdrive/teldrive/v2/internal/transfer"
)

func resizeDimensions(params gen.DownloadFileParams) (width, height, quality int, err error) {
	width, height, quality = int(params.W.Or(images.MaxDimension)), int(params.H.Or(images.MaxDimension)), int(params.Q.Or(85))
	if (!params.W.IsSet() && !params.H.IsSet()) || width < 1 || height < 1 ||
		width > images.MaxDimension || height > images.MaxDimension || quality < 1 || quality > 100 ||
		params.Range.IsSet() || params.Download.IsSet() || params.D.IsSet() {
		err = problem(http.StatusBadRequest, "invalid_resize", "use w or h (1–2048), optional q (1–100), without range or download", nil)
	}
	return
}

func (h *RawHandler) resizeImage(ctx context.Context, w http.ResponseWriter, fileID uuid.UUID, file *sqlcgen.File, params gen.DownloadFileParams) error {
	width, height, quality, err := resizeDimensions(params)
	if err != nil {
		return err
	}
	if h.handler.Images == nil {
		return mapServiceError(ErrOperationUnavailable)
	}
	if file.Kind != sqlcgen.FileKindFile || file.Status != sqlcgen.FileStatusActive || !file.Size.Valid || file.Size.Int64 < 0 {
		return mapServiceError(transfer.ErrInvalidDownload)
	}
	if file.Size.Int64 > images.MaxInputBytes {
		return problem(http.StatusRequestEntityTooLarge, "image_too_large", "image exceeds the resize input limit", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	version, err := h.handler.Downloader.ContentVersion(ctx, file)
	if err != nil {
		return mapServiceError(err)
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(fmt.Appendf(nil, "webp-v1/%d/%s/%s/%d/%d/%d", file.UserID, fileID, version, width, height, quality)))
	// A browser may keep a private copy, but must revalidate access and version.
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Add("Vary", "Cookie")
	w.Header().Add("Vary", "Authorization")
	w.Header().Add("Vary", "X-Api-Key")
	if ifNoneMatch(params.IfNoneMatch) == etag {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	var output bytes.Buffer
	source := process.Source{
		Key: fmt.Sprintf("%d/%s", file.UserID, fileID), Version: version,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			download, err := h.handler.Downloader.Open(ctx, transfer.DownloadRequest{UserID: file.UserID, FileID: fileID, Length: -1})
			if err != nil {
				return nil, mapServiceError(err)
			}
			current, err := h.handler.Downloader.ContentVersion(ctx, download.File)
			if err != nil || current != version {
				_ = download.Reader.Close()
				return nil, problem(http.StatusConflict, "image_changed", "image changed during resize; retry", err)
			}
			return imageSourceReader{download.Reader}, nil
		},
	}
	if err := h.handler.Images.Transform(ctx, &output, source, width, height, quality); err != nil {
		var p *Problem
		switch {
		case errors.As(err, &p):
			return p
		case errors.Is(err, images.ErrBusy):
			w.Header().Set("Retry-After", "1")
			return problem(http.StatusTooManyRequests, "image_processor_busy", "image processor is busy; retry", err)
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return mapServiceError(err)
		case errors.Is(err, process.ErrCache), errors.Is(err, process.ErrClosed):
			return mapServiceError(err)
		default:
			return problem(http.StatusUnsupportedMediaType, "image_not_resizable", "image format is unsupported, invalid, or exceeds resize limits", err)
		}
	}
	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("Content-Length", strconv.Itoa(output.Len()))
	w.Header().Set("Content-Disposition", contentDisposition(file.Name+".webp", false))
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
	_, err = output.WriteTo(w)
	if err != nil && !isExpectedStreamEnd(ctx, err) {
		slog.ErrorContext(ctx, "api.image_write_failed", "file_id", fileID, "error", err)
	}
	return nil
}

// Keep storage failures distinct from codec failures (which become 415).
type imageSourceReader struct{ io.ReadCloser }

func (r imageSourceReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = mapStreamError(err)
	}
	return n, err
}
