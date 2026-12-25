package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	varccache "github.com/tgdrive/varc/cache"

	api "github.com/tgdrive/teldrive/v2/internal/api"
	"github.com/tgdrive/teldrive/v2/internal/authn"
	"github.com/tgdrive/teldrive/v2/internal/bots"
	"github.com/tgdrive/teldrive/v2/internal/cache"
	"github.com/tgdrive/teldrive/v2/internal/catalog"
	"github.com/tgdrive/teldrive/v2/internal/channels"
	"github.com/tgdrive/teldrive/v2/internal/config"
	"github.com/tgdrive/teldrive/v2/internal/database"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	userevents "github.com/tgdrive/teldrive/v2/internal/events"
	"github.com/tgdrive/teldrive/v2/internal/fileops"
	"github.com/tgdrive/teldrive/v2/internal/health"
	"github.com/tgdrive/teldrive/v2/internal/images"
	"github.com/tgdrive/teldrive/v2/internal/jobs"
	"github.com/tgdrive/teldrive/v2/internal/legacymigrate"
	"github.com/tgdrive/teldrive/v2/internal/secureblob"
	"github.com/tgdrive/teldrive/v2/internal/shares"
	"github.com/tgdrive/teldrive/v2/internal/telegramstore"
	"github.com/tgdrive/teldrive/v2/internal/transfer"
	"github.com/tgdrive/teldrive/v2/internal/updater"
	"github.com/tgdrive/teldrive/v2/internal/uploads"
)

var (
	ErrInvalidDependencies = errors.New("invalid application dependencies")
	ErrAlreadyRunning      = errors.New("application is already running")
	ErrRestartRequested    = errors.New("application restart requested")
)

type Dependencies struct {
	Storage       telegramstore.Storage
	Authenticator api.Authenticator
	Logger        *slog.Logger
	Version       string
	Updater       *updater.Service
}

type App struct {
	config            config.Config
	pool              *pgxpool.Pool
	http              *http.Server
	jobs              *jobs.Runtime
	events            *userevents.Service
	telegramDownloads *telegramstore.DownloadClientPool
	globalCache       cache.Cacher
	downloadCache     *varccache.Cache
	images            *images.Service
	storage           telegramstore.Storage
	catalog           *catalog.Service

	mu          sync.Mutex
	running     bool
	closed      bool
	restartCh   chan struct{}
	restartOnce sync.Once
}

// New builds the complete v2 backend. It upgrades legacy databases and runs all
// TelDrive, River, and RiverPro migrations before opening the long-lived pool.
func New(ctx context.Context, cfg config.Config, dependencies Dependencies) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Database.AutoMigrateLegacy {
		migrationVerifier, err := buildLegacyBotVerifier(cfg, dependencies.Logger)
		if err != nil {
			return nil, fmt.Errorf("create legacy bot verifier: %w", err)
		}
		report, migrated, err := legacymigrate.MigrateIfNeeded(ctx, cfg.Database, cfg.Security.DataKey, migrationVerifier)
		if err != nil {
			return nil, fmt.Errorf("migrate legacy database: %w", err)
		}
		if migrated {
			logger := dependencies.Logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.Info("database.legacy_migration.completed",
				"users", report.Users,
				"channels", report.Channels,
				"bots", report.Bots,
				"folders", report.Folders,
				"files", report.Files,
				"file_parts", report.FileParts,
				"backup_schema", report.BackupSchema,
			)
		}
	}
	if err := sqlcgen.ConfigureSchema(cfg.Database.Schema); err != nil {
		return nil, fmt.Errorf("configure database schema: %w", err)
	}
	if err := database.Migrate(ctx, cfg.Database); err != nil {
		return nil, fmt.Errorf("migrate application database: %w", err)
	}
	pool, err := database.Open(ctx, cfg.Database)
	if err != nil {
		return nil, err
	}
	cleanupPool := true
	defer func() {
		if cleanupPool {
			pool.Close()
		}
	}()

	secureCipher, err := secureblob.New(cfg.Security.DataKey)
	if err != nil {
		return nil, fmt.Errorf("create secure data cipher: %w", err)
	}
	// One bounded process-local cache is shared by domains, while each domain
	// owns its key policy and explicit post-commit invalidation rules.
	globalCache := cache.NewMemoryCache(int(cfg.Cache.Memory.Size))
	cleanupGlobalCache := true
	defer func() {
		if cleanupGlobalCache {
			globalCache.Close()
		}
	}()
	telegram, err := buildTelegramComponents(cfg, pool, secureCipher, dependencies.Logger, dependencies.Storage, globalCache)
	if err != nil {
		return nil, err
	}
	cleanupTelegramDownloads := telegram.downloadClients != nil
	defer func() {
		if cleanupTelegramDownloads {
			closeCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
			defer cancel()
			_ = telegram.downloadClients.Close(closeCtx)
		}
	}()
	authService, err := authn.NewService(pool, secureCipher, telegram.login, authn.Config{
		SigningKey: cfg.Security.SigningKey, Issuer: cfg.Security.Issuer,
		AllowedUsers:   cfg.Security.AllowedUsers,
		AccessTokenTTL: cfg.Security.AccessTokenTTL, RefreshTokenTTL: cfg.Security.RefreshTokenTTL,
		LoginFlowTTL: cfg.Security.LoginFlowTTL,
	})
	if err != nil {
		return nil, fmt.Errorf("create authentication service: %w", err)
	}
	storage := telegram.storage
	telegramAccount := telegram.account
	authenticator := dependencies.Authenticator
	if authenticator == nil {
		authenticator = authService
	}

	eventService, err := userevents.NewService(pool, dependencies.Logger, userevents.Config{
		BatchSize:             int32(cfg.Events.BatchSize),
		MaxConnectionsPerUser: cfg.Events.MaxConnectionsPerUser,
		Heartbeat:             cfg.Events.Heartbeat,
		WriteTimeout:          cfg.Events.WriteTimeout,
		TicketTTL:             cfg.Events.TicketTTL,
		CleanupInterval:       cfg.Events.CleanupInterval,
		ConnectTimeout:        cfg.Events.ConnectTimeout,
		PingInterval:          cfg.Events.PingInterval,
		ReconnectMin:          cfg.Events.ReconnectMin,
		ReconnectMax:          cfg.Events.ReconnectMax,
	})
	if err != nil {
		return nil, fmt.Errorf("create event service: %w", err)
	}
	botService, err := bots.NewService(pool, secureCipher, telegram.verifier)
	if err != nil {
		return nil, fmt.Errorf("create bot service: %w", err)
	}
	catalogService := catalog.NewService(pool, globalCache)
	uploadService := uploads.NewService(pool, cfg.Uploads.SessionTTL)
	uploadService.SetCacheInvalidator(catalogService)
	channelService := channels.NewService(pool, channels.TelegramCreator{Storage: storage}, channels.Config{
		PartLimit: cfg.Telegram.ChannelPartLimit, AutoCreate: cfg.Telegram.AutoChannelCreate,
		NamePrefix: cfg.Telegram.ChannelNamePrefix,
	})
	keys := make(transfer.StaticKeyProvider, len(cfg.Encryption.Keys))
	maps.Copy(keys, cfg.Encryption.Keys)
	uploadPipeline := transfer.NewPipeline(uploadService, channelService, storage, keys, transfer.Config{
		UploadThreads: cfg.Telegram.UploadThreads, RandomizePartNames: cfg.Telegram.RandomizePartNames,
		DisableHashing: !cfg.Uploads.HashingEnabled,
	})
	downloadCache, err := newDownloadCache(cfg.Cache.Disk)
	if err != nil {
		return nil, err
	}
	cleanupDownloadCache := downloadCache != nil
	defer func() {
		if cleanupDownloadCache {
			_ = downloadCache.Close()
		}
	}()
	downloader := transfer.NewDownloader(catalogService, storage, keys).WithCache(downloadCache).WithGlobalCache(globalCache)
	imageDirectory, err := expandHomePath(cfg.Cache.Images.Directory)
	if err != nil {
		return nil, fmt.Errorf("resolve image cache directory: %w", err)
	}
	imageService, err := images.New(imageDirectory, int64(cfg.Cache.Images.MaxSize), cfg.Cache.Images.MaxAge)
	if err != nil {
		return nil, fmt.Errorf("create image processor: %w", err)
	}
	cleanupImages := true
	defer func() {
		if cleanupImages {
			_ = imageService.Close()
		}
	}()
	fileService, err := fileops.NewService(pool, catalogService, channelService, storage)
	if err != nil {
		return nil, fmt.Errorf("create file operations service: %w", err)
	}
	shareService, err := shares.NewService(pool, catalogService)
	if err != nil {
		return nil, fmt.Errorf("create share service: %w", err)
	}
	healthService := health.NewService(dependencies.Version, pool)
	jobRuntime, err := jobs.NewRuntimeWithServices(
		pool, storage, cfg.Database.Schema, botService, secureCipher, cfg.Uploads.SessionTTL,
		jobs.UploaderServices{Catalog: catalogService, Uploads: uploadService, Pipeline: uploadPipeline, ActiveKeyVersion: cfg.Encryption.ActiveKeyVersion, EncryptionRequired: cfg.Uploads.EncryptionRequired, LocalImportRoots: cfg.Uploads.LocalImportRoots},
		fileService,
	)
	if err != nil {
		return nil, fmt.Errorf("create job runtime: %w", err)
	}
	handler := api.NewHandler(
		catalogService, uploadService, uploadPipeline, downloader, healthService,
		cfg.Encryption.ActiveKeyVersion, eventService,
	).ConfigureDomains(authService, botService, channelService, fileService, shareService, telegramAccount).
		ConfigureJobs(jobRuntime)
	handler.UploadEncryptionRequired = cfg.Uploads.EncryptionRequired
	handler.Images = imageService
	updaterService := dependencies.Updater
	if updaterService == nil {
		updaterService = updater.NewService(updater.Config{CurrentVersion: dependencies.Version})
	}
	handler.Updater = updaterService
	httpServer, err := api.NewServer(handler, api.NewSecurity(authenticator, eventService).WithPublicFileContent(cfg.Security.PublicFileContent))
	if err != nil {
		return nil, fmt.Errorf("create generated HTTP server: %w", err)
	}
	webUI, err := newWebUIHandler()
	if err != nil {
		return nil, fmt.Errorf("configure web UI: %w", err)
	}
	mux := chi.NewRouter()
	mux.Use(requestIDMiddleware)
	requestSecurity, err := newRequestSecurity(cfg.HTTP.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("configure trusted proxies: %w", err)
	}
	mux.Use(httpRequestLogger(dependencies.Logger, requestSecurity))
	routeApplication(mux, requestSecurity.middleware(browserCSRFMiddleware(sessionRenewalMiddleware(authService, httpServer))), webUI)

	application := &App{
		config:            cfg,
		pool:              pool,
		jobs:              jobRuntime,
		events:            eventService,
		telegramDownloads: telegram.downloadClients,
		globalCache:       globalCache,
		downloadCache:     downloadCache,
		images:            imageService,
		storage:           storage,
		catalog:           catalogService,
		restartCh:         make(chan struct{}),
		http: &http.Server{
			Addr:              cfg.HTTP.Address,
			Handler:           mux,
			ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
			ReadTimeout:       cfg.HTTP.ReadTimeout,
			WriteTimeout:      cfg.HTTP.WriteTimeout,
			IdleTimeout:       cfg.HTTP.IdleTimeout,
		},
	}
	handler.RequestRestart = application.RequestRestart
	cleanupPool = false
	cleanupTelegramDownloads = false
	cleanupGlobalCache = false
	cleanupDownloadCache = false
	cleanupImages = false
	return application, nil
}

func expandHomePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return home, nil
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[2:]), nil
	}
	if strings.HasPrefix(path, "~") {
		return "", fmt.Errorf("unsupported home-relative path %q", path)
	}
	return path, nil
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if requestID == "" {
			requestID = uuid.NewString()
		}
		ctx := context.WithValue(r.Context(), middleware.RequestIDKey, requestID)
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *App) Handler() http.Handler {
	if a == nil || a.http == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "application is not configured", http.StatusServiceUnavailable)
		})
	}
	return a.http.Handler
}

func (a *App) Pool() *pgxpool.Pool {
	if a == nil {
		return nil
	}
	return a.pool
}

func (a *App) Cache() cache.Cacher {
	if a == nil {
		return nil
	}
	return a.globalCache
}

// Run binds the configured address and owns the full server lifecycle until the
// context is cancelled or the HTTP server fails. It never searches for another
// port, which prevents production deployments from silently becoming unreachable.
func (a *App) Run(ctx context.Context) error {
	if a == nil || a.http == nil || a.jobs == nil || a.events == nil || a.pool == nil {
		return ErrInvalidDependencies
	}
	listener, err := net.Listen("tcp", a.config.HTTP.Address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", a.config.HTTP.Address, err)
	}
	return a.Serve(ctx, listener)
}

// Serve is Run with a caller-provided listener, which makes lifecycle behavior
// deterministic in tests and supports socket activation.
func (a *App) Serve(ctx context.Context, listener net.Listener) error {
	if a == nil || a.http == nil || a.jobs == nil || a.events == nil || a.pool == nil || listener == nil {
		return ErrInvalidDependencies
	}
	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		return ErrAlreadyRunning
	}
	if a.closed {
		a.mu.Unlock()
		return errors.New("application is closed")
	}
	a.running = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
	}()

	if err := a.events.Start(ctx); err != nil {
		_ = listener.Close()
		return fmt.Errorf("start event service: %w", err)
	}
	if a.config.Jobs.RunWorkers {
		if err := a.jobs.Start(ctx); err != nil {
			_ = listener.Close()
			closeCtx, cancel := context.WithTimeout(context.Background(), a.config.HTTP.ShutdownTimeout)
			defer cancel()
			return errors.Join(err, a.events.Close(closeCtx))
		}
	}
	a.http.BaseContext = func(net.Listener) context.Context { return ctx }
	serveErrors := make(chan error, 1)
	go func() {
		err := a.http.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErrors <- err
	}()

	select {
	case err := <-serveErrors:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), a.config.HTTP.ShutdownTimeout)
		defer cancel()
		return errors.Join(err, a.Shutdown(shutdownCtx))
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), a.config.HTTP.ShutdownTimeout)
		defer cancel()
		shutdownErr := a.Shutdown(shutdownCtx)
		serveErr := <-serveErrors
		return errors.Join(shutdownErr, serveErr)
	case <-a.restartCh:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), a.config.HTTP.ShutdownTimeout)
		defer cancel()
		shutdownErr := a.Shutdown(shutdownCtx)
		serveErr := <-serveErrors
		return errors.Join(ErrRestartRequested, shutdownErr, serveErr)
	}
}

// RequestRestart signals Serve to perform a graceful shutdown and return ErrRestartRequested.
func (a *App) RequestRestart() {
	if a == nil || a.restartCh == nil {
		return
	}
	a.restartOnce.Do(func() {
		close(a.restartCh)
	})
}

// Shutdown stops long-lived SSE handlers, closes HTTP and warm Telegram download clients,
// drains RiverPro workers, and finally closes PostgreSQL. It is safe to call repeatedly.
func (a *App) Shutdown(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.mu.Unlock()

	var result error
	if a.events != nil {
		result = errors.Join(result, a.events.Close(ctx))
	}
	if a.http != nil {
		result = errors.Join(result, a.http.Shutdown(ctx))
	}
	// Stop cache fetchers before closing the Telegram clients they use.
	if a.images != nil {
		result = errors.Join(result, a.images.Close())
	}
	if a.downloadCache != nil {
		result = errors.Join(result, a.downloadCache.Close())
	}
	if a.telegramDownloads != nil {
		result = errors.Join(result, a.telegramDownloads.Close(ctx))
	}
	if a.jobs != nil {
		if err := a.jobs.Stop(ctx); err != nil && !errors.Is(err, jobs.ErrRuntimeNotConfigured) {
			result = errors.Join(result, err)
		}
	}
	if closer, ok := a.globalCache.(interface{ Close() }); ok {
		closer.Close()
	}
	if a.pool != nil {
		a.pool.Close()
	}
	return result
}

// Close provides a bounded non-request-context shutdown for callers that use
// App as a resource rather than running Serve directly.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	timeout := a.config.HTTP.ShutdownTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return a.Shutdown(ctx)
}
