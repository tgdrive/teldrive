package api

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gen2brain/vpx/webp"
	"github.com/google/uuid"

	"github.com/tgdrive/teldrive/v2/internal/api/gen"
	"github.com/tgdrive/teldrive/v2/internal/images"
	"github.com/tgdrive/teldrive/v2/internal/transfer"
)

func TestResizeDimensions(t *testing.T) {
	for _, params := range []gen.DownloadFileParams{
		{}, {Q: gen.NewOptInt32(80)}, {W: gen.NewOptInt32(0)}, {H: gen.NewOptInt32(2049)},
		{W: gen.NewOptInt32(20), Q: gen.NewOptInt32(101)},
		{W: gen.NewOptInt32(20), Range: gen.NewOptString("bytes=0-")},
		{W: gen.NewOptInt32(20), Download: gen.NewOptFileContentRequestOptionsDownload("1")},
	} {
		if _, _, _, err := resizeDimensions(params); err == nil {
			t.Fatalf("accepted %+v", params)
		}
	}
	width, height, quality, err := resizeDimensions(gen.DownloadFileParams{W: gen.NewOptInt32(400)})
	if err != nil || width != 400 || height != 2048 || quality != 85 {
		t.Fatalf("%d %d %d %v", width, height, quality, err)
	}
}

func TestResizeImageHeadersValidationAndOriginal(t *testing.T) {
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
		t.Fatal(err)
	}
	file, parts := streamTestFile(int64(input.Len()))
	file.Name = "photo.png"
	file.Generation = 1
	storage := &streamTestStorage{data: input.Bytes()}
	service, err := images.New(t.TempDir(), 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	handler := &RawHandler{handler: &Handler{Images: service, Downloader: transfer.NewDownloader(streamTestCatalog{file, parts}, storage, nil)}}
	id := uuid.UUID(file.ID.Bytes)
	params := gen.DownloadFileParams{W: gen.NewOptInt32(40)}
	resized := httptest.NewRecorder()
	if err := handler.resizeImage(context.Background(), resized, id, file, params); err != nil {
		t.Fatal(err)
	}
	config, err := webp.DecodeConfig(bytes.NewReader(resized.Body.Bytes()))
	if err != nil || config.Width != 40 || config.Height != 20 {
		t.Fatalf("config=%+v err=%v", config, err)
	}
	if resized.Header().Get("Content-Type") != "image/webp" || resized.Header().Get("Accept-Ranges") != "none" || resized.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("headers=%v", resized.Header())
	}
	params.IfNoneMatch = gen.NewOptETag(gen.ETag(resized.Header().Get("ETag")))
	notModified := httptest.NewRecorder()
	if err := handler.resizeImage(context.Background(), notModified, id, file, params); err != nil || notModified.Code != 304 || notModified.Body.Len() != 0 {
		t.Fatalf("304: %d %v", notModified.Code, err)
	}
	params.Q = gen.NewOptInt32(60)
	differentQuality := httptest.NewRecorder()
	if err := handler.resizeImage(context.Background(), differentQuality, id, file, params); err != nil || differentQuality.Code != 200 || differentQuality.Header().Get("ETag") == resized.Header().Get("ETag") {
		t.Fatalf("quality: %d %v", differentQuality.Code, err)
	}
	file.Generation++
	changed := httptest.NewRecorder()
	if err := handler.resizeImage(context.Background(), changed, id, file, params); err != nil || changed.Code != 200 {
		t.Fatalf("changed: %d %v", changed.Code, err)
	}
	original := httptest.NewRecorder()
	if err := handler.streamFile(context.Background(), original, file.UserID, id, file, gen.OptString{}, gen.OptETag{}, false); err != nil || !bytes.Equal(original.Body.Bytes(), input.Bytes()) {
		t.Fatalf("original altered: %v", err)
	}
	file.Size.Int64 = images.MaxInputBytes + 1
	err = handler.resizeImage(context.Background(), httptest.NewRecorder(), id, file, params)
	var p *Problem
	if !errors.As(err, &p) || p.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized: %v", err)
	}
}
