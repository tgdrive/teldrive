package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tgdrive/teldrive/v2/internal/api/gen"
	"github.com/tgdrive/teldrive/v2/internal/principal"
	"github.com/tgdrive/teldrive/v2/internal/updater"
)

func TestSystemUpdateHandlers(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "teldrive")
	if err := os.WriteFile(exePath, []byte("old-server"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	payload := []byte("new-server-v2.3.0")
	_ = tw.WriteHeader(&tar.Header{Name: "teldrive", Mode: 0o755, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gzw.Close()
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	assetName := "teldrive-v2.3.0-linux-amd64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/tgdrive/teldrive/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.3.0",
				"html_url": "https://github.com/tgdrive/teldrive/releases/tag/v2.3.0",
				"body":     "Release notes",
				"assets": []map[string]string{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName},
					{"name": "teldrive_checksums.txt", "browser_download_url": srv.URL + "/dl/checksums"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(archive)
		case "/dl/checksums":
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var restarted atomic.Bool
	h := &Handler{
		Updater: updater.NewService(updater.Config{
			CurrentVersion: "v2.2.0",
			APIBaseURL:     srv.URL,
			HTTPClient:     srv.Client(),
			GOOS:           "linux",
			GOARCH:         "amd64",
			ExecutablePath: exePath,
			ContainerCheck: func() bool { return false },
		}),
		RequestRestart: func() { restarted.Store(true) },
	}

	userCtx := principal.WithIdentity(context.Background(), principal.Identity{UserID: 2, Roles: []string{"user"}})
	if _, err := h.GetSystemUpdate(userCtx, gen.GetSystemUpdateParams{}); err == nil {
		t.Fatal("expected non-admin GetSystemUpdate to fail")
	}
	if _, err := h.ApplySystemUpdate(userCtx, gen.OptSystemUpdateRequest{}); err == nil {
		t.Fatal("expected non-admin ApplySystemUpdate to fail")
	}

	adminCtx := principal.WithIdentity(context.Background(), principal.Identity{UserID: 1, Roles: []string{"owner"}})
	res, err := h.GetSystemUpdate(adminCtx, gen.GetSystemUpdateParams{})
	if err != nil {
		t.Fatalf("admin GetSystemUpdate failed: %v", err)
	}
	status, ok := res.(*gen.SystemUpdateStatus)
	if !ok {
		t.Fatalf("unexpected response type %T", res)
	}
	if !status.UpdateAvailable || !status.CanSelfUpdate || status.LatestVersion.Or("") != "v2.3.0" {
		t.Fatalf("unexpected status: %+v", status)
	}

	applyRes, err := h.ApplySystemUpdate(adminCtx, gen.OptSystemUpdateRequest{})
	if err != nil {
		t.Fatalf("admin ApplySystemUpdate failed: %v", err)
	}
	applied, ok := applyRes.(*gen.SystemUpdateResult)
	if !ok {
		t.Fatalf("unexpected apply response type %T", applyRes)
	}
	if applied.Status != gen.SystemUpdateResultStatusUpdated || !applied.Restarting || applied.TargetVersion != "v2.3.0" {
		t.Fatalf("unexpected apply result: %+v", applied)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !restarted.Load() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !restarted.Load() {
		t.Fatal("expected restart callback to be invoked after update")
	}
	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if string(got) != "new-server-v2.3.0" {
		t.Fatalf("unexpected binary contents: %q", got)
	}
}
