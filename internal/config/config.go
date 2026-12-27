// Package config loads h6n runtime configuration from the environment.
package config

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/hkdf"
)

// Config is the validated runtime configuration for an h6n process.
type Config struct {
	Env                string
	Port               int
	BaseURL            string
	DatabaseURL        string
	MigrateDatabaseURL string
	SessionSecret      string
	SecretKey          []byte
	BootstrapEmail     string
	BootstrapPassword  string
	WorkspaceName      string
	WorkspaceSlug      string
	WorkerEnabled      bool
	WorkerInterval     time.Duration
	DeliveryMaxAttempt int
	IngestRatePerMin   int
	LogLevel           slog.Level
	TrustProxy         bool
	AllowedOrigins     []string
}

// Load reads configuration from getenv (defaults to os.Getenv).
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := Config{
		Env:                envOr(getenv, "H6N_ENV", "development"),
		Port:               8080,
		BaseURL:            strings.TrimRight(envOr(getenv, "H6N_BASE_URL", "http://localhost:8080"), "/"),
		DatabaseURL:        getenv("DATABASE_URL"),
		MigrateDatabaseURL: getenv("MIGRATE_DATABASE_URL"),
		SessionSecret:      getenv("H6N_SESSION_SECRET"),
		BootstrapEmail:     strings.TrimSpace(getenv("H6N_BOOTSTRAP_EMAIL")),
		BootstrapPassword:  getenv("H6N_BOOTSTRAP_PASSWORD"),
		WorkspaceName:      strings.TrimSpace(envOr(getenv, "H6N_WORKSPACE_NAME", "My team")),
		WorkspaceSlug:      strings.TrimSpace(envOr(getenv, "H6N_WORKSPACE_SLUG", "default")),
		WorkerEnabled:      envOr(getenv, "H6N_WORKER_ENABLED", "true") != "false",
		WorkerInterval:     2 * time.Second,
		DeliveryMaxAttempt: 5,
		IngestRatePerMin:   120,
		LogLevel:           slog.LevelInfo,
		TrustProxy:         getenv("H6N_TRUST_PROXY") == "true",
	}
	if v := getenv("PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("PORT must be an integer between 1 and 65535")
		}
		cfg.Port = p
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if cfg.MigrateDatabaseURL == "" {
		cfg.MigrateDatabaseURL = cfg.DatabaseURL
	}
	switch cfg.Env {
	case "development", "test", "production":
	default:
		return Config{}, fmt.Errorf("H6N_ENV must be development, test, or production (got %q)", cfg.Env)
	}
	if cfg.Env == "production" {
		if len(cfg.SessionSecret) < 32 || strings.Contains(cfg.SessionSecret, "change-me") {
			return Config{}, errors.New("H6N_SESSION_SECRET must be at least 32 random characters in production")
		}
		if !strings.HasPrefix(cfg.BaseURL, "https://") {
			return Config{}, errors.New("H6N_BASE_URL must use https:// in production")
		}
		if strings.Contains(cfg.BaseURL, "change-me") {
			return Config{}, errors.New("H6N_BASE_URL must not use the .env.production.example placeholder in production")
		}
		if cfg.BootstrapEmail != "" {
			if len(cfg.BootstrapPassword) < 12 || cfg.BootstrapPassword == "change-me-now" || strings.Contains(cfg.BootstrapPassword, "change-me") {
				return Config{}, errors.New("H6N_BOOTSTRAP_PASSWORD must be at least 12 characters and must not use the .env.example placeholder in production")
			}
		}
	}
	if cfg.SessionSecret == "" {
		if cfg.Env != "development" && cfg.Env != "test" {
			return Config{}, errors.New("H6N_SESSION_SECRET is required")
		}
		cfg.SessionSecret = "h6n-development-session-secret-not-for-production"
	}
	if raw := getenv("H6N_SECRET_KEY"); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			return Config{}, errors.New("H6N_SECRET_KEY must be base64-encoded 32 bytes")
		}
		cfg.SecretKey = key
	} else {
		// Derive a dedicated channel-secret encryption key from the session
		// secret. Rotating the session secret invalidates stored secrets.
		key := make([]byte, 32)
		if _, err := io.ReadFull(hkdf.New(sha256.New, []byte(cfg.SessionSecret), nil, []byte("h6n channel secret encryption v1")), key); err != nil {
			return Config{}, fmt.Errorf("derive secret key: %w", err)
		}
		cfg.SecretKey = key
	}
	if v := getenv("H6N_WORKER_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 100*time.Millisecond {
			return Config{}, errors.New("H6N_WORKER_INTERVAL must be a duration >= 100ms")
		}
		cfg.WorkerInterval = d
	}
	if v := getenv("H6N_DELIVERY_MAX_ATTEMPTS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 20 {
			return Config{}, errors.New("H6N_DELIVERY_MAX_ATTEMPTS must be between 1 and 20")
		}
		cfg.DeliveryMaxAttempt = n
	}
	if v := getenv("H6N_INGEST_RATE_PER_MINUTE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 1000000 {
			return Config{}, errors.New("H6N_INGEST_RATE_PER_MINUTE must be between 0 and 1000000")
		}
		cfg.IngestRatePerMin = n
	}
	if raw := strings.TrimSpace(getenv("H6N_ALLOWED_ORIGINS")); raw != "" {
		seen := map[string]bool{}
		for _, part := range strings.Split(raw, ",") {
			origin, ok := NormalizeOrigin(part)
			if !ok {
				return Config{}, fmt.Errorf("H6N_ALLOWED_ORIGINS contains an invalid origin %q (expected scheme://host[:port])", strings.TrimSpace(part))
			}
			if !seen[origin] {
				seen[origin] = true
				cfg.AllowedOrigins = append(cfg.AllowedOrigins, origin)
			}
		}
	}
	switch strings.ToLower(envOr(getenv, "H6N_LOG_LEVEL", "info")) {
	case "debug":
		cfg.LogLevel = slog.LevelDebug
	case "info":
		cfg.LogLevel = slog.LevelInfo
	case "warn":
		cfg.LogLevel = slog.LevelWarn
	case "error":
		cfg.LogLevel = slog.LevelError
	default:
		return Config{}, errors.New("H6N_LOG_LEVEL must be debug, info, warn, or error")
	}
	return cfg, nil
}

// NormalizeOrigin validates a browser origin (scheme://host[:port]) and returns
// it in the canonical lowercase form used by Origin headers.
func NormalizeOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

func envOr(getenv func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return fallback
}
