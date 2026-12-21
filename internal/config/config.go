package config

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tgdrive/teldrive/v2/internal/database"
	"github.com/tgdrive/teldrive/v2/internal/size"
)

const envPrefix = "TELDRIVE_"

var ErrInvalid = errors.New("invalid configuration")

type HTTP struct {
	Address           string        `koanf:"address" default:"127.0.0.1:8080" validate:"required" description:"HTTP listen address"`
	ReadHeaderTimeout time.Duration `koanf:"read-header-timeout" default:"10s" validate:"gte=0" description:"Maximum time to read request headers"`
	ReadTimeout       time.Duration `koanf:"read-timeout" default:"1h" validate:"gte=0" description:"Maximum time to read an entire request; zero disables it for streaming uploads"`
	WriteTimeout      time.Duration `koanf:"write-timeout" default:"1h" validate:"gte=0" description:"Maximum response write duration; zero disables it for streaming"`
	IdleTimeout       time.Duration `koanf:"idle-timeout" default:"2m" validate:"gte=0" description:"HTTP keep-alive idle timeout"`
	ShutdownTimeout   time.Duration `koanf:"shutdown-timeout" default:"10s" validate:"gte=0" description:"Graceful shutdown timeout"`
	TrustedProxies    []string      `koanf:"trusted-proxies" default:"" description:"Proxy IP addresses or CIDRs trusted to set forwarding headers"`
}

type TelegramMTProxy struct {
	Address string `koanf:"address" default:"" description:"MTProto proxy address in host:port form"`
	Secret  string `koanf:"secret" default:"" description:"MTProto proxy secret in hexadecimal form"`
}

type Telegram struct {
	Backend              string          `koanf:"backend" default:"remote" validate:"oneof=remote filesystem" description:"Telegram backend: remote or filesystem"`
	LocalRoot            string          `koanf:"local-root" default:"./var/local-telegram" validate:"required_if=Backend filesystem" description:"Filesystem root used by the local Telegram emulator"`
	AppID                int             `koanf:"app-id" default:"2496" validate:"required_if=Backend remote,omitempty,gt=0" description:"Telegram application ID"`
	AppHash              string          `koanf:"app-hash" default:"8da85b0d5bfe62527e5b244c209159c3" validate:"required_if=Backend remote" description:"Telegram application hash"`
	DeviceModel          string          `koanf:"device-model" default:"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:109.0) Gecko/20100101 Firefox/116.0" validate:"required" description:"Telegram client device model"`
	SystemVersion        string          `koanf:"system-version" default:"Win32" validate:"required" description:"Telegram client system version"`
	AppVersion           string          `koanf:"app-version" default:"6.1.4 K" validate:"required" description:"Telegram client application version"`
	LanguageCode         string          `koanf:"language-code" default:"en" validate:"required" description:"Telegram client language code"`
	SystemLanguageCode   string          `koanf:"system-language-code" default:"en-US" validate:"required" description:"Telegram client system language code"`
	LanguagePack         string          `koanf:"language-pack" default:"webk" description:"Telegram client language pack"`
	DialTimeout          time.Duration   `koanf:"dial-timeout" default:"10s" validate:"gt=0" description:"Telegram connection timeout"`
	ReconnectTimeout     time.Duration   `koanf:"reconnect-timeout" default:"5m" validate:"gt=0" description:"Maximum Telegram reconnect backoff duration"`
	MaxRetries           int             `koanf:"max-retries" default:"10" validate:"gte=0" description:"Maximum Telegram transport retry attempts"`
	RateLimit            bool            `koanf:"rate-limit" default:"false" description:"Enable Telegram API request rate limiting per Telegram account (user or bot)"`
	RateInterval         time.Duration   `koanf:"rate-interval" default:"50ms" validate:"gt=0" description:"Minimum interval between Telegram API requests per Telegram account"`
	RateBurst            int             `koanf:"rate-burst" default:"10" validate:"gt=0" description:"Telegram API request burst allowance per Telegram account"`
	Proxy                string          `koanf:"proxy" default:"" description:"HTTP, HTTPS, or SOCKS5 proxy URL"`
	MTProxy              TelegramMTProxy `koanf:"mtproxy"`
	ClientLogging        bool            `koanf:"client-logging" default:"false" description:"Enable verbose gotd Telegram client logs through the application logger"`
	NTP                  bool            `koanf:"ntp" default:"false" description:"Use an NTP-adjusted clock for Telegram without changing the system clock"`
	NTPServer            string          `koanf:"ntp-server" default:"pool.ntp.org" validate:"required_if=NTP true" description:"NTP server queried once when the Telegram client factory starts; requires outbound UDP"`
	UploadThreads        int             `koanf:"upload-threads" default:"8" validate:"min=1,max=32" description:"Concurrent Telegram upload workers"`
	DownloadBots         int             `koanf:"download-bots" default:"0" validate:"min=0" description:"Maximum enabled bots used for download rotation; zero uses the authenticated user"`
	DownloadClientPool   bool            `koanf:"download-client-pool" default:"true" description:"Keep authenticated Telegram download clients warm between HTTP requests"`
	DownloadReadBuffers  int             `koanf:"download-read-buffers" default:"32" validate:"min=1,max=256" description:"Number of prefetched Telegram download chunks buffered in memory per stream"`
	DownloadReadParallel int             `koanf:"download-read-parallel" default:"4" validate:"min=1,max=32" description:"Concurrent Telegram chunk fetches per download stream"`
	RandomizePartNames   bool            `koanf:"randomize-part-names" default:"true" description:"Randomize Telegram document names"`
	AutoChannelCreate    bool            `koanf:"auto-channel-create" default:"true" description:"Create storage channels automatically"`
	BotRotationBackend   string          `koanf:"bot-rotation-backend" default:"memory" validate:"oneof=memory database" description:"Bot rotation backend: memory for single-instance speed or database for cluster-wide coordination"`
	ChannelPartLimit     int64           `koanf:"channel-part-limit" default:"500000" validate:"gt=0" description:"Maximum parts stored in one Telegram channel"`
	ChannelNamePrefix    string          `koanf:"channel-name-prefix" default:"teldrive" validate:"required" description:"Prefix for automatically created channels"`
}

type Encryption struct {
	ActiveKeyVersion int32            `koanf:"active-key-version" default:"0" validate:"gte=0" description:"Active server-managed encryption key version for new uploads"`
	Keys             map[int32]string `koanf:"keys" default:"" description:"Encryption keys as comma-separated version:key entries"`
}

type Security struct {
	SigningKey        string        `koanf:"signing-key" default:"" validate:"required,min=32" description:"JWT signing key"`
	PublicFileContent bool          `koanf:"public-file-content" default:"false" description:"Allow unauthenticated GET/HEAD access to all file content URLs; anyone with a file ID can stream or download the file"`
	DataKey           string        `koanf:"data-key" default:"" validate:"required" description:"Key used to encrypt stored Telegram credentials"`
	Issuer            string        `koanf:"issuer" default:"teldrive-v2" validate:"required" description:"JWT issuer"`
	AllowedUsers      []string      `koanf:"allowed-users" default:"" description:"Allowed Telegram usernames; empty permits every user"`
	AccessTokenTTL    time.Duration `koanf:"access-token-ttl" default:"15m" validate:"gt=0" description:"Access-token lifetime"`
	RefreshTokenTTL   time.Duration `koanf:"refresh-token-ttl" default:"720h" validate:"gt=0" description:"Refresh-token lifetime"`
	LoginFlowTTL      time.Duration `koanf:"login-flow-ttl" default:"10m" validate:"gt=0" description:"Telegram login-flow lifetime"`
}

type Logging struct {
	LogFile   string `koanf:"log-file" description:"Optional log file path; append logs to this file in addition to console output (parent directory must exist)"`
	LogLevel  string `koanf:"log-level" default:"info" validate:"oneof=debug info warn error" description:"Log level: debug, info, warn, or error"`
	LogFormat string `koanf:"log-format" default:"text" validate:"oneof=json text" description:"Log format: json or text"`
}

type Events struct {
	BatchSize             int           `koanf:"batch-size" default:"100" validate:"min=1,max=1000" description:"Maximum events read from PostgreSQL per SSE batch"`
	MaxConnectionsPerUser int           `koanf:"max-connections-per-user" default:"5" validate:"min=1,max=1000" description:"Maximum concurrent SSE connections per user on one API instance"`
	Heartbeat             time.Duration `koanf:"heartbeat" default:"20s" validate:"gt=0" description:"SSE heartbeat interval"`
	WriteTimeout          time.Duration `koanf:"write-timeout" default:"10s" validate:"gt=0" description:"Maximum duration for one SSE write and flush"`
	TicketTTL             time.Duration `koanf:"ticket-ttl" default:"2m" validate:"gt=0" description:"Lifetime of browser event stream tickets"`
	CleanupInterval       time.Duration `koanf:"cleanup-interval" default:"1h" validate:"gt=0" description:"Expired event stream ticket cleanup interval"`
	ConnectTimeout        time.Duration `koanf:"connect-timeout" default:"10s" validate:"gt=0" description:"PostgreSQL event listener connection timeout"`
	PingInterval          time.Duration `koanf:"ping-interval" default:"5s" validate:"gt=0" description:"PostgreSQL event listener health-check interval"`
	ReconnectMin          time.Duration `koanf:"reconnect-min" default:"100ms" validate:"gt=0" description:"Minimum PostgreSQL listener reconnect delay"`
	ReconnectMax          time.Duration `koanf:"reconnect-max" default:"30s" validate:"gt=0" description:"Maximum PostgreSQL listener reconnect delay"`
}

type Uploads struct {
	EncryptionRequired bool          `koanf:"encryption-required" default:"false" description:"Require encryption for all new uploads and background imports, regardless of client preferences; requires an active encryption key"`
	SessionTTL         time.Duration `koanf:"session-ttl" default:"168h" validate:"gt=0" description:"Lifetime of resumable upload sessions"`
	HashingEnabled     bool          `koanf:"hashing-enabled" default:"true" description:"Compute and store BLAKE3 hashes for uploaded files"`
	LocalImportRoots   []string      `koanf:"local-import-roots" default:"" description:"Absolute server directories allowed as local background-upload sources; empty disables local imports"`
}

type Jobs struct {
	RunWorkers bool `koanf:"run-workers" default:"true" description:"Run River background job workers in this process"`
}

type MemoryCache struct {
	Size size.Size `koanf:"size" default:"5MB" validate:"gt=0" description:"Global Ristretto memory cache size (e.g., 5MB, 10MB)"`
}

type Cache struct {
	Memory MemoryCache `koanf:"memory"`
	Disk   DiskCache   `koanf:"disk"`
	Images ImageCache  `koanf:"images"`
}

type ImageCache struct {
	Directory string        `koanf:"directory" default:"~/.teldrive/cache/images" description:"Private disk cache for resized images; empty disables persistence. Use a separate directory per Teldrive process"`
	MaxSize   size.Size     `koanf:"max-size" default:"512MB" validate:"gt=0" description:"Maximum disk cache size for resized images"`
	MaxAge    time.Duration `koanf:"max-age" default:"168h" validate:"gt=0" description:"Maximum age of a cached resized image"`
}

type DiskCache struct {
	Directory      string        `koanf:"directory" default:"" description:"Private varc disk cache directory; empty disables caching; use a separate directory per Teldrive process"`
	MaxSize        size.Size     `koanf:"max-size" default:"10GB" validate:"gte=0" description:"Maximum cached bytes; zero means unlimited (not a hard disk quota)"`
	MinFreeSpace   size.Size     `koanf:"min-free-space" default:"1GB" validate:"gte=0" description:"Minimum free disk space targeted by cache eviction; zero disables the target"`
	MaxAge         time.Duration `koanf:"max-age" default:"24h" validate:"gte=0" description:"Evict unused cached files after this duration; zero disables age eviction"`
	PollInterval   time.Duration `koanf:"poll-interval" default:"1m" validate:"gt=0" description:"Interval between disk cache eviction passes"`
	ShardDepth     int           `koanf:"shard-depth" default:"1" validate:"min=0,max=16" description:"Number of two-character hash directories in the disk cache"`
	ChunkSize      size.Size     `koanf:"chunk-size" default:"64MB" validate:"gt=0" description:"Initial origin range chunk size"`
	ChunkSizeLimit size.Size     `koanf:"chunk-size-limit" default:"1GB" validate:"gt=0" description:"Maximum adaptive origin range chunk size"`
	ChunkStreams   int           `koanf:"chunk-streams" default:"2" validate:"min=0,max=32" description:"Parallel origin range streams; zero or one uses sequential adaptive reads"`
	ReadAhead      size.Size     `koanf:"read-ahead" default:"16MB" validate:"gte=0" description:"Additional bytes to fetch beyond requested ranges"`
	BufferSize     size.Size     `koanf:"buffer-size" default:"16MB" validate:"gte=0" description:"Asynchronous read buffer size per origin stream; zero disables buffering"`
	HandleCaching  time.Duration `koanf:"handle-caching" default:"5s" validate:"gte=0" description:"Grace period before closing unused disk cache handles"`
	Retries        int           `koanf:"retries" default:"10" validate:"min=1,max=100" description:"Maximum low-level disk cache read attempts"`
}

type Config struct {
	HTTP       HTTP            `koanf:"http"`
	Database   database.Config `koanf:"database"`
	Telegram   Telegram        `koanf:"telegram"`
	Encryption Encryption      `koanf:"encryption"`
	Security   Security        `koanf:"security"`
	Logging    Logging         `koanf:"logging"`
	Events     Events          `koanf:"events"`
	Uploads    Uploads         `koanf:"uploads"`
	Jobs       Jobs            `koanf:"jobs"`
	Cache      Cache           `koanf:"cache"`
}

func Default() Config {
	var cfg Config
	if err := applyDefaults(&cfg); err != nil {
		panic(err)
	}
	return cfg
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.Security.DataKey) == "" {
		return fmt.Errorf("%w: security.data-key is required; set security.data-key or TELDRIVE_SECURITY_DATA_KEY before starting Teldrive", ErrInvalid)
	}
	problems := validateTaggedFields(c)

	if c.Database.MinConnections > c.Database.MaxConnections {
		problems = append(problems, "database min connections cannot exceed max connections")
	}
	if c.Cache.Disk.ChunkSizeLimit < c.Cache.Disk.ChunkSize {
		problems = append(problems, "disk cache chunk size limit cannot be smaller than chunk size")
	}
	for _, proxy := range c.HTTP.TrustedProxies {
		value := strings.TrimSpace(proxy)
		if _, err := netip.ParseAddr(value); err != nil {
			if _, prefixErr := netip.ParsePrefix(value); prefixErr != nil {
				problems = append(problems, fmt.Sprintf("HTTP trusted proxy %q is not an IP address or CIDR", proxy))
			}
		}
	}

	mtAddress := strings.TrimSpace(c.Telegram.MTProxy.Address)
	mtSecret := strings.TrimSpace(c.Telegram.MTProxy.Secret)
	if (mtAddress == "") != (mtSecret == "") {
		problems = append(problems, "Telegram MTProxy address and secret must be configured together")
	}
	if mtAddress != "" && strings.TrimSpace(c.Telegram.Proxy) != "" {
		problems = append(problems, "Telegram proxy and MTProxy cannot be used together")
	}

	if len(c.Encryption.Keys) > 0 && c.Encryption.ActiveKeyVersion == 0 {
		problems = append(problems, "active encryption key version is required when encryption keys are configured")
	}
	if c.Uploads.EncryptionRequired && c.Encryption.ActiveKeyVersion <= 0 {
		problems = append(problems, "uploads.encryption-required requires an active encryption key")
	}
	if c.Encryption.ActiveKeyVersion > 0 {
		key, ok := c.Encryption.Keys[c.Encryption.ActiveKeyVersion]
		if !ok || strings.TrimSpace(key) == "" {
			problems = append(problems, "active encryption key version has no configured key")
		}
	}
	for version, key := range c.Encryption.Keys {
		if version <= 0 || strings.TrimSpace(key) == "" {
			problems = append(problems, fmt.Sprintf("encryption key version %d is invalid", version))
		}
	}

	for _, username := range c.Security.AllowedUsers {
		if strings.TrimSpace(strings.TrimPrefix(username, "@")) == "" {
			problems = append(problems, "security allowed users cannot contain an empty username")
			break
		}
	}
	for _, root := range c.Uploads.LocalImportRoots {
		value := strings.TrimSpace(root)
		if value == "" || !filepath.IsAbs(value) {
			problems = append(problems, fmt.Sprintf("upload local import root %q must be an absolute path", root))
		}
	}
	if c.Events.ReconnectMax < c.Events.ReconnectMin {
		problems = append(problems, "event reconnect maximum must not be less than minimum")
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return fmt.Errorf("%w: %s", ErrInvalid, strings.Join(problems, "; "))
	}
	return nil
}

func parseEncryptionKeys(raw string) (map[int32]string, error) {
	keys := make(map[int32]string)
	if strings.TrimSpace(raw) == "" {
		return keys, nil
	}
	for entry := range strings.SplitSeq(raw, ",") {
		versionText, key, ok := strings.Cut(strings.TrimSpace(entry), ":")
		if !ok {
			return nil, fmt.Errorf("%w: encryption keys must use version:key entries", ErrInvalid)
		}
		version64, err := strconv.ParseInt(strings.TrimSpace(versionText), 10, 32)
		if err != nil || version64 <= 0 || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("%w: an encryption key entry is invalid", ErrInvalid)
		}
		version := int32(version64)
		if _, exists := keys[version]; exists {
			return nil, fmt.Errorf("%w: duplicate encryption key version %d", ErrInvalid, version)
		}
		keys[version] = key
	}
	return keys, nil
}
