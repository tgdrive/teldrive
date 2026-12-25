package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v2.0.1", "v2.0.0", 1},
		{"2.0.1", "v2.0.0", 1},
		{"v2.0.0", "v2.0.0", 0},
		{"v2.0.0", "v2.1.0", -1},
		{"v2.0.0", "v2.0.0-rc.1", 1},
		{"v2.0.0-rc.1", "v2.0.0", -1},
		{"v2.0.0-rc.2", "v2.0.0-rc.1", 1},
		{"dev", "v2.0.0", 0},
		{"v2.0.0", "dev", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestIsSupportedPlatformAndAssetName(t *testing.T) {
	if !IsSupportedPlatform("linux", "amd64") || !IsSupportedPlatform("linux", "arm64") || !IsSupportedPlatform("linux", "arm") {
		t.Fatal("expected linux platforms to be supported")
	}
	if !IsSupportedPlatform("darwin", "arm64") || !IsSupportedPlatform("windows", "amd64") {
		t.Fatal("expected darwin/arm64 and windows/amd64 to be supported")
	}
	if IsSupportedPlatform("windows", "arm") || IsSupportedPlatform("freebsd", "amd64") {
		t.Fatal("expected windows/arm and freebsd/amd64 to be unsupported")
	}
	if got := ExpectedAssetName("v2.3.0", "linux", "arm64"); got != "teldrive-v2.3.0-linux-arm64.tar.gz" {
		t.Fatalf("unexpected linux asset name: %s", got)
	}
	if got := ExpectedAssetName("v2.3.0", "windows", "amd64"); got != "teldrive-v2.3.0-windows-amd64.zip" {
		t.Fatalf("unexpected windows asset name: %s", got)
	}
}

func buildTarGz(t *testing.T, name string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(payload)),
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatalf("write tar payload: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func buildZip(t *testing.T, name string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatalf("create zip entry: %v", err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatalf("write zip payload: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestCheckAndApplyTarGz(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "teldrive")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	newPayload := []byte("new-binary-v2.1.0")
	assetName := "teldrive-v2.1.0-linux-amd64.tar.gz"
	archiveBytes := buildTarGz(t, "teldrive", newPayload)
	checksums := fmt.Sprintf("%s  %s\n", sha256Hex(archiveBytes), assetName)

	var releaseHits atomic.Int32
	publishedAt := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/tgdrive/teldrive/releases/latest":
			releaseHits.Add(1)
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:     "v2.1.0",
				HTMLURL:     "https://github.com/tgdrive/teldrive/releases/tag/v2.1.0",
				Body:        "Bug fixes and self-update support.",
				PublishedAt: &publishedAt,
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName},
					{Name: checksumsAssetName, BrowserDownloadURL: srv.URL + "/download/" + checksumsAssetName},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/download/" + checksumsAssetName:
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(Config{
		CurrentVersion: "v2.0.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exePath,
		ContainerCheck: func() bool { return false },
	})

	status, err := svc.Check(context.Background(), false)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !status.UpdateAvailable || !status.CanSelfUpdate || status.LatestVersion != "v2.1.0" {
		t.Fatalf("unexpected status: %+v", status)
	}
	// Second check should hit cache.
	if _, err := svc.Check(context.Background(), false); err != nil {
		t.Fatalf("cached Check failed: %v", err)
	}
	if releaseHits.Load() != 1 {
		t.Fatalf("expected 1 GitHub API call due to cache, got %d", releaseHits.Load())
	}

	result, err := svc.Apply(context.Background(), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if result.Status != "updated" || result.TargetVersion != "v2.1.0" {
		t.Fatalf("unexpected apply result: %+v", result)
	}
	gotBinary, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if !bytes.Equal(gotBinary, newPayload) {
		t.Fatalf("binary content mismatch: got %q, want %q", gotBinary, newPayload)
	}
}

func TestApplyZipAndChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "teldrive.exe")
	if err := os.WriteFile(exePath, []byte("old-win"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	newPayload := []byte("new-win-v2.2.0")
	assetName := "teldrive-v2.2.0-windows-amd64.zip"
	archiveBytes := buildZip(t, "teldrive.exe", newPayload)
	badChecksums := fmt.Sprintf("%s  %s\n", sha256Hex([]byte("tampered")), assetName)
	goodChecksums := fmt.Sprintf("%s  %s\n", sha256Hex(archiveBytes), assetName)

	var useGood atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/tgdrive/teldrive/releases/tags/v2.2.0":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v2.2.0",
				HTMLURL: "https://github.com/tgdrive/teldrive/releases/tag/v2.2.0",
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName},
					{Name: checksumsAssetName, BrowserDownloadURL: srv.URL + "/download/" + checksumsAssetName},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(archiveBytes)
		case "/download/" + checksumsAssetName:
			if useGood.Load() {
				_, _ = w.Write([]byte(goodChecksums))
			} else {
				_, _ = w.Write([]byte(badChecksums))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(Config{
		CurrentVersion: "v2.1.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		GOOS:           "windows",
		GOARCH:         "amd64",
		ExecutablePath: exePath,
		ContainerCheck: func() bool { return false },
	})

	if _, err := svc.Apply(context.Background(), ApplyOptions{Version: "v2.2.0"}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	// Ensure original binary was untouched after checksum failure.
	if raw, _ := os.ReadFile(exePath); string(raw) != "old-win" {
		t.Fatalf("original binary was modified on checksum failure: %q", raw)
	}

	useGood.Store(true)
	res, err := svc.Apply(context.Background(), ApplyOptions{Version: "v2.2.0"})
	if err != nil {
		t.Fatalf("Apply with valid zip failed: %v", err)
	}
	if res.Status != "updated" {
		t.Fatalf("expected updated status, got %+v", res)
	}
	if raw, _ := os.ReadFile(exePath); !bytes.Equal(raw, newPayload) {
		t.Fatalf("replaced windows binary mismatch: got %q", raw)
	}
}

func TestEnvironmentBlocks(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "teldrive")
	_ = os.WriteFile(exePath, []byte("bin"), 0o755)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v2.9.0", HTMLURL: "https://example.com/v2.9.0"})
	}))
	defer srv.Close()

	// Container environment blocks self-update while still reporting updateAvailable.
	containerSvc := NewService(Config{
		CurrentVersion: "v2.0.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exePath,
		ContainerCheck: func() bool { return true },
	})
	st, err := containerSvc.Check(context.Background(), true)
	if err != nil {
		t.Fatalf("container Check failed: %v", err)
	}
	if !st.UpdateAvailable || st.CanSelfUpdate || st.BlockReason != BlockReasonContainer {
		t.Fatalf("unexpected container status: %+v", st)
	}
	if _, err := containerSvc.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrSelfUpdateUnsupported) {
		t.Fatalf("expected ErrSelfUpdateUnsupported for container, got %v", err)
	}

	// Dev build does not trigger updateAvailable by default.
	devSvc := NewService(Config{
		CurrentVersion: "dev",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exePath,
		ContainerCheck: func() bool { return false },
	})
	devStatus, err := devSvc.Check(context.Background(), true)
	if err != nil {
		t.Fatalf("dev Check failed: %v", err)
	}
	if devStatus.UpdateAvailable || devStatus.CanSelfUpdate || devStatus.BlockReason != BlockReasonDevBuild {
		t.Fatalf("unexpected dev status: %+v", devStatus)
	}
}

func TestReleaseChannelOnlyRejectsPrereleases(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "teldrive")
	_ = os.WriteFile(exePath, []byte("bin"), 0o755)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/tgdrive/teldrive/releases/tags/v2.9.0-rc.1":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:    "v2.9.0-rc.1",
				Prerelease: true,
				HTMLURL:    "https://example.com/v2.9.0-rc.1",
			})
		case "/repos/tgdrive/teldrive/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v2.9.0",
				HTMLURL: "https://example.com/v2.9.0",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Stable build cannot install a prerelease tag.
	stableSvc := NewService(Config{
		CurrentVersion: "v2.8.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exePath,
		ContainerCheck: func() bool { return false },
	})
	if _, err := stableSvc.Apply(context.Background(), ApplyOptions{Version: "v2.9.0-rc.1"}); !errors.Is(err, ErrReleaseNotFound) {
		t.Fatalf("expected ErrReleaseNotFound for prerelease target, got %v", err)
	}

	// Prerelease running build does not trigger UI/auto updateAvailable.
	preSvc := NewService(Config{
		CurrentVersion: "v2.8.0-beta.1",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exePath,
		ContainerCheck: func() bool { return false },
	})
	st, err := preSvc.Check(context.Background(), true)
	if err != nil {
		t.Fatalf("prerelease Check failed: %v", err)
	}
	if st.UpdateAvailable || st.CanSelfUpdate || st.BlockReason != BlockReasonDevBuild {
		t.Fatalf("expected prerelease build to be excluded from release channel updates, got %+v", st)
	}
}
