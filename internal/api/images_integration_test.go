//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"testing"
	"time"

	"github.com/gen2brain/vpx/webp"
	"github.com/google/uuid"
	api "github.com/tgdrive/teldrive/v2/internal/api"
	"github.com/tgdrive/teldrive/v2/internal/api/gen"
	"github.com/tgdrive/teldrive/v2/internal/catalog"
	"github.com/tgdrive/teldrive/v2/internal/images"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
	"github.com/tgdrive/teldrive/v2/internal/transfer"
	"github.com/tgdrive/teldrive/v2/internal/uploads"
)

func TestImageResizeGeneratedServer(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("encrypted=%t", encrypted), func(t *testing.T) {
			db := testpostgres.New(t)
			ctx := context.Background()
			if _, err := db.Pool.Exec(ctx, "INSERT INTO users (user_id) VALUES (1001), (1002)"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Pool.Exec(ctx, "INSERT INTO channels (channel_id, user_id, name, selected) VALUES (9001, 1001, 'storage', true)"); err != nil {
				t.Fatal(err)
			}
			cat := catalog.NewService(db.Pool, nil)
			up := uploads.NewService(db.Pool)
			storage := &apiMemoryStorage{}
			keys := transfer.StaticKeyProvider{1: "resize-test-secret"}
			downloader := transfer.NewDownloader(cat, storage, keys)
			handler := api.NewHandler(cat, up, transfer.NewPipeline(up, apiFixedResolver(9001), storage, keys, transfer.Config{}), downloader, nil, 1, nil)
			service, err := images.New(t.TempDir(), 1<<20, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			handler.Images = service
			server, err := api.NewServer(handler, api.NewSecurity(apiAuthenticator{}).WithPublicFileContent(true))
			if err != nil {
				t.Fatal(err)
			}
			headers := map[string]string{"Authorization": "Bearer test-token", "Content-Type": "application/json", "Idempotency-Key": uuid.NewString()}
			var input bytes.Buffer
			if err := png.Encode(&input, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
				t.Fatal(err)
			}
			created := performRequest(t, server, "POST", "/v1/uploads", []byte(fmt.Sprintf(`{"name":"photo.png","mimeType":"image/png","size":%d,"modTime":"2026-07-01T00:00:00Z","encryption":%t,"preferredPartSize":1048576}`, input.Len(), encrypted)), headers)
			var upload gen.UploadSession
			if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &upload) != nil {
				t.Fatalf("create: %d %s", created.Code, created.Body)
			}
			part := performRequest(t, server, "PUT", "/v1/uploads/"+uuid.UUID(upload.ID).String()+"/parts/1", input.Bytes(), map[string]string{"Authorization": "Bearer test-token", "Content-Type": "application/octet-stream"})
			if part.Code != 201 {
				t.Fatalf("part: %d %s", part.Code, part.Body)
			}
			headers["Idempotency-Key"] = uuid.NewString()
			completed := performRequest(t, server, "POST", "/v1/uploads/"+uuid.UUID(upload.ID).String()+"/complete", nil, headers)
			var file gen.FileEntry
			if completed.Code != 201 || json.Unmarshal(completed.Body.Bytes(), &file) != nil {
				t.Fatalf("complete: %d %s", completed.Code, completed.Body)
			}
			if file.Encryption != encrypted {
				t.Fatal("encryption fixture not applied")
			}
			path := "/v1/files/" + uuid.UUID(file.ID).String() + "/content/photo.png"
			resizePath := path + "?w=40&q=75"
			first := performRequest(t, server, "GET", resizePath, nil, headers)
			if first.Code != 200 {
				t.Fatalf("resize: %d %s", first.Code, first.Body)
			}
			config, err := webp.DecodeConfig(bytes.NewReader(first.Body.Bytes()))
			if err != nil || config.Width != 40 || config.Height != 20 {
				t.Fatalf("config=%+v err=%v", config, err)
			}
			storage.mu.Lock()
			opens := storage.openCount
			storage.mu.Unlock()
			second := performRequest(t, server, "GET", resizePath, nil, headers)
			storage.mu.Lock()
			warmOpens := storage.openCount
			storage.mu.Unlock()
			if second.Code != 200 || !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) || opens != warmOpens {
				t.Fatal("warm image fetched original again")
			}
			if got := performRequest(t, server, "GET", resizePath, nil, nil); got.Code != 401 {
				t.Fatalf("public bypass resized image: %d", got.Code)
			}
			other, err := api.NewServer(handler, api.NewSecurity(imageOtherUser{}))
			if err != nil {
				t.Fatal(err)
			}
			if got := performRequest(t, other, "GET", resizePath, nil, headers); got.Code != 404 {
				t.Fatalf("cross-user cache access: %d %s", got.Code, got.Body)
			}
			for _, query := range []string{"?w=0", "?w=2049", "?w=40&q=0", "?q=80", "?w=40&download=1", "?w=40&d=1"} {
				if got := performRequest(t, server, "GET", path+query, nil, headers); got.Code != 400 {
					t.Fatalf("%s: %d", query, got.Code)
				}
			}
			headers["Range"] = "bytes=0-4"
			if got := performRequest(t, server, "GET", resizePath, nil, headers); got.Code != 400 {
				t.Fatalf("resize with range: %d", got.Code)
			}
			delete(headers, "Range")
			original := performRequest(t, server, "GET", path, nil, headers)
			if original.Code != 200 || !bytes.Equal(original.Body.Bytes(), input.Bytes()) {
				t.Fatal("original download changed")
			}
			headers["If-None-Match"] = first.Header().Get("ETag")
			if got := performRequest(t, server, "GET", resizePath, nil, headers); got.Code != 304 {
				t.Fatalf("conditional: %d %s", got.Code, got.Body)
			}
			if encrypted {
				delete(keys, 1)
				if got := performRequest(t, server, "GET", resizePath, nil, headers); got.Code == 200 || got.Code == 304 {
					t.Fatal("cached image bypassed missing encryption key")
				}
			}
		})
	}
}

type imageOtherUser struct{ apiAuthenticator }

func (imageOtherUser) AuthenticateBearer(context.Context, string) (api.Identity, error) {
	return api.Identity{UserID: 1002, Roles: []string{"user"}}, nil
}
