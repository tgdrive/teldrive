package config

import (
	"testing"
	"time"
)

func TestImageCacheDefaultsAndOverrides(t *testing.T) {
	cfg := Default().Cache.Images
	if cfg.Directory != "~/.teldrive/cache/images" || cfg.MaxSize != 512<<20 || cfg.MaxAge != 168*time.Hour {
		t.Fatalf("defaults=%+v", cfg)
	}
	values := map[string]string{
		"TELDRIVE_DATABASE_URL":           "postgres://example/teldrive",
		"TELDRIVE_SECURITY_SIGNING_KEY":   "0123456789abcdef0123456789abcdef",
		"TELDRIVE_SECURITY_DATA_KEY":      "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"TELDRIVE_CACHE_IMAGES_DIRECTORY": "/var/cache/images",
		"TELDRIVE_CACHE_IMAGES_MAX_SIZE":  "1GB",
		"TELDRIVE_CACHE_IMAGES_MAX_AGE":   "12h",
	}
	loaded, err := LoadFrom(func(key string) (string, bool) { v, ok := values[key]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	cfg = loaded.Cache.Images
	if cfg.Directory != "/var/cache/images" || cfg.MaxSize != 1<<30 || cfg.MaxAge != 12*time.Hour {
		t.Fatalf("overrides=%+v", cfg)
	}
	for _, invalid := range []ImageCache{
		{MaxSize: 0, MaxAge: time.Hour},
		{MaxSize: 1, MaxAge: 0},
	} {
		config := validTestConfig()
		config.Cache.Images = invalid
		if err := config.Validate(); err == nil {
			t.Fatalf("accepted %+v", invalid)
		}
	}
}
