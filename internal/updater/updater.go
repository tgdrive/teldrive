package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultRepo        = "tgdrive/teldrive"
	DefaultAPIBaseURL  = "https://api.github.com"
	DefaultCacheTTL    = 30 * time.Minute
	checksumsAssetName = "teldrive_checksums.txt"
	maxArchiveBytes    = 512 << 20 // 512 MiB safety cap
	maxBinaryBytes     = 512 << 20 // 512 MiB safety cap
	maxChecksumsBytes  = 2 << 20   // 2 MiB safety cap
)

var (
	ErrUpdateInProgress      = errors.New("an update is already in progress")
	ErrSelfUpdateUnsupported = errors.New("self-update is not supported in this environment")
	ErrReleaseNotFound       = errors.New("release not found")
	ErrAssetNotFound         = errors.New("release asset not found for platform")
	ErrChecksumMismatch      = errors.New("downloaded archive checksum mismatch")
	ErrUpstreamUnavailable   = errors.New("failed to reach release server")
)

type BlockReason string

const (
	BlockReasonNone                BlockReason = ""
	BlockReasonContainer           BlockReason = "container"
	BlockReasonNix                 BlockReason = "nix"
	BlockReasonNotWritable         BlockReason = "not_writable"
	BlockReasonUnsupportedPlatform BlockReason = "unsupported_platform"
	BlockReasonDevBuild            BlockReason = "dev_build"
)

type Status struct {
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	CanSelfUpdate   bool
	BlockReason     BlockReason
	Platform        string
	ReleaseURL      string
	ReleaseNotes    string
	PublishedAt     *time.Time
	CheckedAt       time.Time
}

type ApplyOptions struct {
	Version string
	Force   bool
}

type ApplyResult struct {
	Status          string // "updated" or "up_to_date"
	PreviousVersion string
	TargetVersion   string
	ReleaseURL      string
	ExecutablePath  string
}

type Config struct {
	CurrentVersion string
	Repo           string
	APIBaseURL     string
	HTTPClient     *http.Client
	CacheTTL       time.Duration
	GOOS           string
	GOARCH         string
	ExecutablePath string
	GitHubToken    string
	ContainerCheck func() bool
}

type Service struct {
	currentVersion string
	repo           string
	apiBaseURL     string
	httpClient     *http.Client
	cacheTTL       time.Duration
	goos           string
	goarch         string
	executablePath string
	githubToken    string
	containerCheck func() bool

	cacheMu     sync.Mutex
	cached      *Status
	cachedUntil time.Time

	applyMu  sync.Mutex
	applying bool
}

func NewService(cfg Config) *Service {
	repo := strings.TrimSpace(cfg.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = DefaultCacheTTL
	}
	goos := strings.TrimSpace(cfg.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(cfg.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	token := strings.TrimSpace(cfg.GitHubToken)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	containerCheck := cfg.ContainerCheck
	if containerCheck == nil {
		containerCheck = isRunningInContainer
	}
	version := strings.TrimSpace(cfg.CurrentVersion)
	if version == "" {
		version = "dev"
	}
	return &Service{
		currentVersion: version,
		repo:           repo,
		apiBaseURL:     baseURL,
		httpClient:     client,
		cacheTTL:       cacheTTL,
		goos:           goos,
		goarch:         goarch,
		executablePath: strings.TrimSpace(cfg.ExecutablePath),
		githubToken:    token,
		containerCheck: containerCheck,
	}
}

func (s *Service) Platform() string {
	return s.goos + "/" + s.goarch
}

func (s *Service) CurrentVersion() string {
	return s.currentVersion
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	HTMLURL     string        `json:"html_url"`
	Body        string        `json:"body"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt *time.Time    `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (s *Service) Check(ctx context.Context, forceRefresh bool) (Status, error) {
	if !forceRefresh {
		s.cacheMu.Lock()
		if s.cached != nil && time.Now().Before(s.cachedUntil) {
			copyStatus := *s.cached
			s.cacheMu.Unlock()
			return copyStatus, nil
		}
		s.cacheMu.Unlock()
	}

	release, err := s.fetchRelease(ctx, "")
	if err != nil {
		return Status{}, err
	}

	canUpdate, reason, _ := s.inspectEnvironment(false)
	updateAvailable := false
	if isStableReleaseVersion(s.currentVersion) && isStableReleaseVersion(release.TagName) {
		updateAvailable = CompareVersions(release.TagName, s.currentVersion) > 0
	}

	now := time.Now().UTC()
	status := Status{
		CurrentVersion:  s.currentVersion,
		LatestVersion:   release.TagName,
		UpdateAvailable: updateAvailable,
		CanSelfUpdate:   canUpdate,
		BlockReason:     reason,
		Platform:        s.Platform(),
		ReleaseURL:      release.HTMLURL,
		ReleaseNotes:    truncateNotes(release.Body, 4000),
		PublishedAt:     release.PublishedAt,
		CheckedAt:       now,
	}

	s.cacheMu.Lock()
	copyStatus := status
	s.cached = &copyStatus
	s.cachedUntil = time.Now().Add(s.cacheTTL)
	s.cacheMu.Unlock()

	return status, nil
}

func (s *Service) Apply(ctx context.Context, opts ApplyOptions) (ApplyResult, error) {
	s.applyMu.Lock()
	if s.applying {
		s.applyMu.Unlock()
		return ApplyResult{}, ErrUpdateInProgress
	}
	s.applying = true
	s.applyMu.Unlock()
	defer func() {
		s.applyMu.Lock()
		s.applying = false
		s.applyMu.Unlock()
	}()

	canUpdate, reason, exePath := s.inspectEnvironment(opts.Force)
	if !canUpdate {
		return ApplyResult{}, fmt.Errorf("%w: %s", ErrSelfUpdateUnsupported, blockReasonDescription(reason))
	}

	targetTag := strings.TrimSpace(opts.Version)
	release, err := s.fetchRelease(ctx, targetTag)
	if err != nil {
		return ApplyResult{}, err
	}

	if !opts.Force && targetTag == "" {
		if _, ok := parseSemver(s.currentVersion); ok && CompareVersions(release.TagName, s.currentVersion) <= 0 {
			return ApplyResult{
				Status:          "up_to_date",
				PreviousVersion: s.currentVersion,
				TargetVersion:   release.TagName,
				ReleaseURL:      release.HTMLURL,
				ExecutablePath:  exePath,
			}, nil
		}
	}

	archiveAsset, ok := findPlatformAsset(release.Assets, release.TagName, s.goos, s.goarch)
	if !ok {
		return ApplyResult{}, fmt.Errorf("%w: %s for %s", ErrAssetNotFound, ExpectedAssetName(release.TagName, s.goos, s.goarch), s.Platform())
	}
	checksumAsset, ok := findAssetByName(release.Assets, checksumsAssetName)
	if !ok {
		return ApplyResult{}, fmt.Errorf("%w: %s", ErrAssetNotFound, checksumsAssetName)
	}

	checksumsData, err := s.downloadBytes(ctx, checksumAsset.BrowserDownloadURL, maxChecksumsBytes)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("download checksums: %w", err)
	}
	expectedHash, err := parseChecksum(checksumsData, archiveAsset.Name)
	if err != nil {
		return ApplyResult{}, err
	}

	archiveFile, err := os.CreateTemp("", "teldrive-update-archive-*")
	if err != nil {
		return ApplyResult{}, fmt.Errorf("create temp archive file: %w", err)
	}
	archivePath := archiveFile.Name()
	defer os.Remove(archivePath)

	actualHash, err := s.downloadToFile(ctx, archiveAsset.BrowserDownloadURL, archiveFile, maxArchiveBytes)
	closeErr := archiveFile.Close()
	if err != nil {
		return ApplyResult{}, fmt.Errorf("download release archive: %w", err)
	}
	if closeErr != nil {
		return ApplyResult{}, fmt.Errorf("close release archive: %w", closeErr)
	}

	if !strings.EqualFold(actualHash, expectedHash) {
		return ApplyResult{}, fmt.Errorf("%w: expected %s, got %s", ErrChecksumMismatch, expectedHash, actualHash)
	}

	exeDir := filepath.Dir(exePath)
	stagedFile, err := os.CreateTemp(exeDir, ".teldrive-update-*")
	if err != nil {
		return ApplyResult{}, fmt.Errorf("stage updated binary in %s: %w", exeDir, err)
	}
	stagedPath := stagedFile.Name()
	cleanupStaged := true
	defer func() {
		if cleanupStaged {
			_ = os.Remove(stagedPath)
		}
	}()

	binaryName := expectedBinaryName(s.goos)
	if strings.HasSuffix(strings.ToLower(archiveAsset.Name), ".zip") {
		err = extractBinaryFromZip(archivePath, binaryName, stagedFile)
	} else {
		err = extractBinaryFromTarGz(archivePath, binaryName, stagedFile)
	}
	if closeErr := stagedFile.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return ApplyResult{}, fmt.Errorf("extract %s from %s: %w", binaryName, archiveAsset.Name, err)
	}

	if err := replaceBinary(stagedPath, exePath); err != nil {
		return ApplyResult{}, fmt.Errorf("replace executable %s: %w", exePath, err)
	}
	cleanupStaged = false

	// Invalidate cached status so subsequent checks reflect the update.
	s.cacheMu.Lock()
	s.cached = nil
	s.cachedUntil = time.Time{}
	s.cacheMu.Unlock()

	return ApplyResult{
		Status:          "updated",
		PreviousVersion: s.currentVersion,
		TargetVersion:   release.TagName,
		ReleaseURL:      release.HTMLURL,
		ExecutablePath:  exePath,
	}, nil
}

func (s *Service) inspectEnvironment(allowDev bool) (bool, BlockReason, string) {
	if !IsSupportedPlatform(s.goos, s.goarch) {
		return false, BlockReasonUnsupportedPlatform, ""
	}
	if !allowDev {
		if !isStableReleaseVersion(s.currentVersion) {
			return false, BlockReasonDevBuild, ""
		}
	}
	if s.containerCheck != nil && s.containerCheck() {
		return false, BlockReasonContainer, ""
	}
	exePath, err := s.resolveExecutablePath()
	if err != nil {
		return false, BlockReasonNotWritable, ""
	}
	if strings.HasPrefix(exePath, "/nix/store/") {
		return false, BlockReasonNix, exePath
	}
	if !isDirWritable(filepath.Dir(exePath)) {
		return false, BlockReasonNotWritable, exePath
	}
	return true, BlockReasonNone, exePath
}

func (s *Service) resolveExecutablePath() (string, error) {
	p := s.executablePath
	if p == "" {
		var err error
		p, err = os.Executable()
		if err != nil {
			return "", err
		}
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err == nil {
		return resolved, nil
	}
	return filepath.Abs(p)
}

func (s *Service) fetchRelease(ctx context.Context, tag string) (*githubRelease, error) {
	var endpoint string
	if tag == "" {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/latest", s.apiBaseURL, s.repo)
	} else {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/tags/%s", s.apiBaseURL, s.repo, tag)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "teldrive/"+s.currentVersion)
	if s.githubToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.githubToken)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", ErrReleaseNotFound, tag)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: GitHub API returned HTTP %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	var release githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&release); err != nil {
		return nil, fmt.Errorf("decode release response: %w", err)
	}
	if strings.TrimSpace(release.TagName) == "" {
		return nil, fmt.Errorf("%w: empty tag name", ErrReleaseNotFound)
	}
	if release.Draft || release.Prerelease || !isStableReleaseVersion(release.TagName) {
		return nil, fmt.Errorf("%w: %s is not a stable release channel build", ErrReleaseNotFound, release.TagName)
	}
	return &release, nil
}

func (s *Service) downloadBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "teldrive/"+s.currentVersion)
	if s.githubToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.githubToken)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: download returned HTTP %d", ErrUpstreamUnavailable, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("downloaded file exceeds %d byte limit", limit)
	}
	return data, nil
}

func (s *Service) downloadToFile(ctx context.Context, rawURL string, dst *os.File, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "teldrive/"+s.currentVersion)
	if s.githubToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.githubToken)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: download returned HTTP %d", ErrUpstreamUnavailable, resp.StatusCode)
	}

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hasher), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", fmt.Errorf("downloaded archive exceeds %d byte limit", limit)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func IsSupportedPlatform(goos, goarch string) bool {
	switch goos {
	case "linux", "darwin":
		return goarch == "amd64" || goarch == "arm64" || goarch == "arm"
	case "windows":
		return goarch == "amd64" || goarch == "arm64"
	default:
		return false
	}
}

func ExpectedAssetName(tag, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("teldrive-%s-%s-%s%s", tag, goos, goarch, ext)
}

func expectedBinaryName(goos string) string {
	if goos == "windows" {
		return "teldrive.exe"
	}
	return "teldrive"
}

func findPlatformAsset(assets []githubAsset, tag, goos, goarch string) (githubAsset, bool) {
	candidates := []string{ExpectedAssetName(tag, goos, goarch)}
	trimmed := strings.TrimPrefix(tag, "v")
	if trimmed != tag {
		candidates = append(candidates, ExpectedAssetName(trimmed, goos, goarch))
	} else {
		candidates = append(candidates, ExpectedAssetName("v"+tag, goos, goarch))
	}
	for _, name := range candidates {
		if asset, ok := findAssetByName(assets, name); ok {
			return asset, true
		}
	}
	return githubAsset{}, false
}

func findAssetByName(assets []githubAsset, name string) (githubAsset, bool) {
	for _, asset := range assets {
		if asset.Name == name && strings.TrimSpace(asset.BrowserDownloadURL) != "" {
			return asset, true
		}
	}
	return githubAsset{}, false
}

func parseChecksum(checksums []byte, filename string) (string, error) {
	scanner := bufio.NewScanner(strings.NewReader(string(checksums)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		candidate := strings.TrimPrefix(fields[1], "*")
		if candidate == filename || filepath.Base(candidate) == filename {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("%w: checksum for %s not found in %s", ErrAssetNotFound, filename, checksumsAssetName)
}

func extractBinaryFromTarGz(archivePath, binaryName string, dst io.Writer) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) == binaryName {
			n, err := io.Copy(dst, io.LimitReader(tr, maxBinaryBytes+1))
			if err != nil {
				return err
			}
			if n > maxBinaryBytes {
				return fmt.Errorf("extracted binary exceeds %d byte limit", maxBinaryBytes)
			}
			return nil
		}
	}
	return fmt.Errorf("binary %q not found in archive", binaryName)
}

func extractBinaryFromZip(archivePath, binaryName string, dst io.Writer) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Base(f.Name), binaryName) {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(dst, io.LimitReader(rc, maxBinaryBytes+1))
			closeErr := rc.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if n > maxBinaryBytes {
				return fmt.Errorf("extracted binary exceeds %d byte limit", maxBinaryBytes)
			}
			return nil
		}
	}
	return fmt.Errorf("binary %q not found in archive", binaryName)
}

type semver struct {
	major      int
	minor      int
	patch      int
	prerelease string
}

func parseSemver(raw string) (semver, bool) {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return semver{}, false
	}
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	var pre string
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		pre = v[idx+1:]
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	patch, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || major < 0 || minor < 0 || patch < 0 {
		return semver{}, false
	}
	return semver{major: major, minor: minor, patch: patch, prerelease: pre}, true
}

func isStableReleaseVersion(raw string) bool {
	sv, ok := parseSemver(raw)
	return ok && sv.prerelease == ""
}

// CompareVersions returns 1 if a > b, -1 if a < b, and 0 if equal or unparseable.
func CompareVersions(a, b string) int {
	sa, okA := parseSemver(a)
	sb, okB := parseSemver(b)
	if !okA || !okB {
		return 0
	}
	if sa.major != sb.major {
		return cmpInt(sa.major, sb.major)
	}
	if sa.minor != sb.minor {
		return cmpInt(sa.minor, sb.minor)
	}
	if sa.patch != sb.patch {
		return cmpInt(sa.patch, sb.patch)
	}
	if sa.prerelease == sb.prerelease {
		return 0
	}
	if sa.prerelease == "" {
		return 1
	}
	if sb.prerelease == "" {
		return -1
	}
	return strings.Compare(sa.prerelease, sb.prerelease)
}

func cmpInt(a, b int) int {
	if a > b {
		return 1
	}
	if a < b {
		return -1
	}
	return 0
}

func isRunningInContainer() bool {
	if strings.EqualFold(os.Getenv("TELDRIVE_CONTAINER"), "true") || os.Getenv("TELDRIVE_CONTAINER") == "1" {
		return true
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return false
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".teldrive-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func blockReasonDescription(reason BlockReason) string {
	switch reason {
	case BlockReasonContainer:
		return "running inside a container; update by pulling the new container image"
	case BlockReasonNix:
		return "running from an immutable Nix store; update via Nix"
	case BlockReasonNotWritable:
		return "executable directory is not writable by the current user"
	case BlockReasonUnsupportedPlatform:
		return "no prebuilt release binary is available for this platform"
	case BlockReasonDevBuild:
		return "development build cannot self-update automatically (use --force in CLI)"
	default:
		return "self-update is unavailable"
	}
}

func truncateNotes(body string, maxLen int) string {
	trimmed := strings.TrimSpace(body)
	if len(trimmed) <= maxLen {
		return trimmed
	}
	return strings.TrimSpace(trimmed[:maxLen]) + "..."
}
