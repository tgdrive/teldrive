package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/google/uuid"
	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/api/gen"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
	"github.com/tgdrive/teldrive/v2/internal/shares"
	"github.com/tgdrive/teldrive/v2/internal/telegramstore"
	"github.com/tgdrive/teldrive/v2/internal/transfer"
)

// RawHandler implements ogen raw response operations. The generated router owns
// routing, parameter decoding, security, and error serialization; this type only
// writes successful streaming responses directly to the ResponseWriter.
type RawHandler struct {
	handler *Handler
}

func NewRawHandler(handler *Handler) *RawHandler {
	return &RawHandler{handler: handler}
}

func (h *RawHandler) DownloadFile(ctx context.Context, params gen.DownloadFileParams, w http.ResponseWriter) error {
	if h.handler == nil || h.handler.Catalog == nil || h.handler.Downloader == nil {
		return mapServiceError(ErrOperationUnavailable)
	}
	fileID := googleUUID(params.FileId)
	file, err := h.handler.resolveFileContent(ctx, fileID)
	if err != nil {
		return mapServiceError(err)
	}
	if params.W.IsSet() || params.H.IsSet() || params.Q.IsSet() {
		return h.resizeImage(ctx, w, fileID, file, params)
	}
	return h.streamFile(ctx, w, file.UserID, fileID, file, params.Range, params.IfNoneMatch, params.Download.IsSet() || params.D.IsSet())
}

func (h *RawHandler) DownloadFileLegacy(ctx context.Context, params gen.DownloadFileLegacyParams, w http.ResponseWriter) error {
	return h.DownloadFile(ctx, gen.DownloadFileParams{
		Range: params.Range, IfNoneMatch: params.IfNoneMatch, Download: params.Download, D: params.D, FileId: params.FileId,
		W: params.W, H: params.H, Q: params.Q,
	}, w)
}

func (h *RawHandler) DownloadPublicShare(ctx context.Context, params gen.DownloadPublicShareParams, w http.ResponseWriter) error {
	if h.handler == nil || h.handler.Shares == nil || h.handler.Downloader == nil {
		return mapServiceError(ErrOperationUnavailable)
	}
	input := shares.ContentRequest{Token: params.Token, Password: params.XSharePassword.Or(""), Session: params.TeldriveShareDownload.Or("")}
	resolved, err := h.handler.Shares.ResolveContent(ctx, input)
	if err != nil {
		return mapServiceError(err)
	}
	file := resolved.File
	if input.Session != "" {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	etag := contentETag(file)
	if !params.Range.IsSet() && ifNoneMatch(params.IfNoneMatch) == string(etag) {
		w.Header().Set("ETag", string(etag))
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	resolved, err = h.handler.Shares.ReserveContentDownload(ctx, input)
	if err != nil {
		return mapServiceError(err)
	}
	file = resolved.File
	fileID, ok := dbtypes.GoogleUUID(file.ID)
	if !ok {
		return mapServiceError(transfer.ErrInvalidDownload)
	}
	return h.streamFile(ctx, w, resolved.Share.OwnerID, fileID, file, params.Range, params.IfNoneMatch, params.Download.IsSet() || params.D.IsSet())
}

func (h *RawHandler) DownloadPublicShareLegacy(ctx context.Context, params gen.DownloadPublicShareLegacyParams, w http.ResponseWriter) error {
	return h.DownloadPublicShare(ctx, gen.DownloadPublicShareParams{
		XSharePassword: params.XSharePassword, Range: params.Range, IfNoneMatch: params.IfNoneMatch,
		TeldriveShareDownload: params.TeldriveShareDownload,
		Download:              params.Download, D: params.D, Token: params.Token,
	}, w)
}

func (h *RawHandler) DownloadPublicShareFile(ctx context.Context, params gen.DownloadPublicShareFileParams, w http.ResponseWriter) error {
	if h.handler == nil || h.handler.Shares == nil || h.handler.Downloader == nil {
		return mapServiceError(ErrOperationUnavailable)
	}
	fileID := googleUUID(params.FileId)
	input := shares.ContentRequest{Token: params.Token, Password: params.XSharePassword.Or(""), Session: params.TeldriveShareDownload.Or(""), FileID: &fileID}
	resolved, err := h.handler.Shares.ResolveContent(ctx, input)
	if err != nil {
		return mapServiceError(err)
	}
	file := resolved.File
	if input.Session != "" {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	etag := contentETag(file)
	if !params.Range.IsSet() && ifNoneMatch(params.IfNoneMatch) == string(etag) {
		w.Header().Set("ETag", string(etag))
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	resolved, err = h.handler.Shares.ReserveContentDownload(ctx, input)
	if err != nil {
		return mapServiceError(err)
	}
	return h.streamFile(ctx, w, resolved.Share.OwnerID, fileID, resolved.File, params.Range, params.IfNoneMatch, params.Download.IsSet() || params.D.IsSet())
}

func (h *RawHandler) DownloadPublicShareFileLegacy(ctx context.Context, params gen.DownloadPublicShareFileLegacyParams, w http.ResponseWriter) error {
	return h.DownloadPublicShareFile(ctx, gen.DownloadPublicShareFileParams{
		XSharePassword: params.XSharePassword, Range: params.Range, IfNoneMatch: params.IfNoneMatch,
		TeldriveShareDownload: params.TeldriveShareDownload,
		Download:              params.Download, D: params.D, Token: params.Token, FileId: params.FileId,
	}, w)
}

func (h *RawHandler) streamFile(ctx context.Context, w http.ResponseWriter, userID int64, fileID uuid.UUID, file *sqlcgen.File, rangeValue gen.OptString, noneMatch gen.OptETag, attachment bool) error {
	if file.Kind != sqlcgen.FileKindFile || file.Status != sqlcgen.FileStatusActive || !file.Size.Valid || file.Size.Int64 < 0 {
		return mapServiceError(transfer.ErrInvalidDownload)
	}
	rangeSpec, partial, err := parseRange(rangeValue, file.Size.Int64)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", file.Size.Int64))
		return mapServiceError(err)
	}
	etag := contentETag(file)
	if !partial && ifNoneMatch(noneMatch) == string(etag) {
		w.Header().Set("ETag", string(etag))
		w.WriteHeader(http.StatusNotModified)
		return nil
	}

	download, err := h.handler.Downloader.Open(ctx, transfer.DownloadRequest{
		Attachment: attachment,
		UserID:     userID, FileID: fileID, Offset: rangeSpec.Offset, Length: rangeSpec.Length,
	})
	if err != nil {
		if isTelegramPartGone(err) {
			// Opening asks Telegram for part sizes older uploads didn't record.
			slog.WarnContext(ctx, "api.stream_unreadable", "file_id", fileID, "offset", rangeSpec.Offset, "length", rangeSpec.Length, "error", err)
			return mapStreamError(err)
		}
		return mapServiceError(err)
	}
	defer download.Reader.Close()

	// Read the first bytes before committing the status line: when Telegram can't serve the
	// part, the client gets a 502 instead of a 206 that ends early with nothing in it.
	first := make([]byte, min(rangeSpec.Length, streamFirstRead))
	firstN := 0
	if len(first) > 0 {
		firstN, err = io.ReadAtLeast(download.Reader, first, 1)
		if firstN == 0 {
			if isExpectedStreamEnd(ctx, err) {
				return ctx.Err()
			}
			slog.WarnContext(ctx, "api.stream_unreadable", "file_id", fileID, "offset", rangeSpec.Offset, "length", rangeSpec.Length, "error", err)
			return mapStreamError(err)
		}
	}

	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rangeSpec.Offset, rangeSpec.Offset+rangeSpec.Length-1, download.TotalSize))
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Disposition", contentDisposition(file.Name, attachment))
	w.Header().Set("Content-Length", strconv.FormatInt(rangeSpec.Length, 10))
	w.Header().Set("Content-Type", download.ContentType)
	w.Header().Set("ETag", string(etag))
	w.Header().Set("Last-Modified", file.ModTime.Time.UTC().Format(http.TimeFormat))
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(status)
	_, err = w.Write(first[:firstN])
	remaining := rangeSpec.Length - int64(firstN)
	if err == nil && remaining > 0 {
		bufPtr := streamCopyBufPool.Get().(*[]byte)
		var written int64
		written, err = io.CopyBuffer(w, io.LimitReader(download.Reader, remaining), *bufPtr)
		streamCopyBufPool.Put(bufPtr)
		if err == nil && written < remaining {
			err = io.ErrUnexpectedEOF
		}
	}
	if err != nil && !isExpectedStreamEnd(ctx, err) {
		// Headers are already committed, so a JSON error response cannot replace
		// this stream. The Content-Length mismatch tells the client it was truncated.
		slog.ErrorContext(ctx, "api.stream_failed", "file_id", fileID, "offset", rangeSpec.Offset, "length", rangeSpec.Length, "error", err)
	}
	return nil
}

// streamFirstRead is how much of a stream is read before the response status is sent.
const streamFirstRead = 64 << 10

const streamCopyBufferSize = 256 << 10

var streamCopyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, streamCopyBufferSize)
		return &buf
	},
}

// mapStreamError is the response for a stream that failed before its first byte: errors with
// their own status keep it, anything else is Telegram (the storage behind the request) failing.
// The details, which name Telegram messages, stay in the log.
func mapStreamError(err error) error {
	if isTelegramPartGone(err) {
		return problem(http.StatusBadGateway, "telegram_part_unavailable", "Telegram could not serve a part of this file", err)
	}
	mapped := mapServiceError(err)
	var p *Problem
	if errors.As(mapped, &p) && p.Status == http.StatusInternalServerError {
		return problem(http.StatusBadGateway, "telegram_read_failed", "reading this file from Telegram failed", err)
	}
	return mapped
}

// isTelegramPartGone: Telegram answered, but can't serve the part: its message or document is
// gone, or -503 "Timeout" (the file DC couldn't read it), also when that was still being retried
// as the deadline ran out.
func isTelegramPartGone(err error) bool {
	if errors.Is(err, telegramstore.ErrMessageNotFound) || errors.Is(err, telegramstore.ErrDocumentNotFound) {
		return true
	}
	var rpc *tgerr.Error
	return errors.As(err, &rpc) && rpc.Code == -503
}

func isExpectedStreamEnd(ctx context.Context, err error) bool {
	return ctx.Err() != nil || isClientDisconnect(err)
}

func isClientDisconnect(err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}

func ifNoneMatch(value gen.OptETag) string {
	if value, ok := value.Get(); ok {
		return strings.TrimSpace(string(value))
	}
	return ""
}
