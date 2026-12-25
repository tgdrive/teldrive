package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tgdrive/teldrive/v2/internal/updater"
)

func TestUpdateCommandCheckAndApply(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "teldrive")
	if err := os.WriteFile(exePath, []byte("old-cli"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	payload := []byte("new-cli-v2.5.0")
	_ = tw.WriteHeader(&tar.Header{Name: "teldrive", Mode: 0o755, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gzw.Close()
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	assetName := "teldrive-v2.5.0-linux-amd64.tar.gz"
	checksums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/tgdrive/teldrive/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.5.0",
				"html_url": "https://github.com/tgdrive/teldrive/releases/tag/v2.5.0",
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

	factory := func(_ string) *updater.Service {
		return updater.NewService(updater.Config{
			CurrentVersion: "v2.4.0",
			APIBaseURL:     srv.URL,
			HTTPClient:     srv.Client(),
			GOOS:           "linux",
			GOARCH:         "amd64",
			ExecutablePath: exePath,
			ContainerCheck: func() bool { return false },
		})
	}

	// Test --check
	var checkOut bytes.Buffer
	checkCmd := newUpdateCommandWithFactory(factory)
	checkCmd.SetOut(&checkOut)
	checkCmd.SetArgs([]string{"--check"})
	if err := checkCmd.Execute(); err != nil {
		t.Fatalf("update --check failed: %v", err)
	}
	if !strings.Contains(checkOut.String(), "update available (v2.4.0 -> v2.5.0)") {
		t.Fatalf("unexpected --check output: %s", checkOut.String())
	}

	// Test apply
	var applyOut bytes.Buffer
	applyCmd := newUpdateCommandWithFactory(factory)
	applyCmd.SetOut(&applyOut)
	if err := applyCmd.Execute(); err != nil {
		t.Fatalf("update apply failed: %v", err)
	}
	if !strings.Contains(applyOut.String(), "Updated TelDrive: v2.4.0 -> v2.5.0") {
		t.Fatalf("unexpected apply output: %s", applyOut.String())
	}
	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if string(got) != "new-cli-v2.5.0" {
		t.Fatalf("expected replaced binary content, got %q", got)
	}
}
