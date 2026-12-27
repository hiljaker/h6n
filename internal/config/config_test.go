package config

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadValidAndDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := Load(envMap(map[string]string{
		"DATABASE_URL":       "postgres://u:p@localhost/db",
		"H6N_SESSION_SECRET": "01234567890123456789012345678901",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Env != "development" || cfg.Port != 8080 || cfg.WorkerInterval.String() != "2s" || cfg.DeliveryMaxAttempt != 5 || cfg.IngestRatePerMin != 120 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if len(cfg.SecretKey) != 32 {
		t.Fatalf("derived secret key length = %d, want 32", len(cfg.SecretKey))
	}
	// Same session secret derives the same key (HKDF deterministic).
	cfg2, _ := Load(envMap(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "H6N_SESSION_SECRET": "01234567890123456789012345678901"}))
	if !bytes.Equal(cfg.SecretKey, cfg2.SecretKey) {
		t.Fatal("derived secret key is not deterministic")
	}
	cfg3, _ := Load(envMap(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "H6N_SESSION_SECRET": "another-secret-012345678901234567890"}))
	if bytes.Equal(cfg.SecretKey, cfg3.SecretKey) {
		t.Fatal("different session secrets produced the same channel key")
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
	}{
		{"missing database", map[string]string{}},
		{"bad port", map[string]string{"DATABASE_URL": "postgres://x", "PORT": "70000"}},
		{"bad env", map[string]string{"DATABASE_URL": "postgres://x", "H6N_ENV": "staging"}},
		{"bad log level", map[string]string{"DATABASE_URL": "postgres://x", "H6N_LOG_LEVEL": "verbose"}},
		{"bad worker interval", map[string]string{"DATABASE_URL": "postgres://x", "H6N_WORKER_INTERVAL": "1ms"}},
		{"bad max attempts", map[string]string{"DATABASE_URL": "postgres://x", "H6N_DELIVERY_MAX_ATTEMPTS": "0"}},
		{"bad ingest rate", map[string]string{"DATABASE_URL": "postgres://x", "H6N_INGEST_RATE_PER_MINUTE": "-1"}},
		{"bad secret key", map[string]string{"DATABASE_URL": "postgres://x", "H6N_SECRET_KEY": "c2hvcnQ="}},
		{"production short session secret", map[string]string{"DATABASE_URL": "postgres://x", "H6N_ENV": "production", "H6N_BASE_URL": "https://h6n.example", "H6N_SESSION_SECRET": "short"}},
		{"production http base url", map[string]string{"DATABASE_URL": "postgres://x", "H6N_ENV": "production", "H6N_BASE_URL": "http://h6n.example", "H6N_SESSION_SECRET": "01234567890123456789012345678901"}},
		{"production placeholder base url", map[string]string{"DATABASE_URL": "postgres://x", "H6N_ENV": "production", "H6N_BASE_URL": "https://change-me.vercel.app", "H6N_SESSION_SECRET": "01234567890123456789012345678901"}},
		{"production placeholder bootstrap password", map[string]string{
			"DATABASE_URL": "postgres://x", "H6N_ENV": "production", "H6N_BASE_URL": "https://h6n.example",
			"H6N_SESSION_SECRET": "01234567890123456789012345678901", "H6N_BOOTSTRAP_EMAIL": "owner@example.test", "H6N_BOOTSTRAP_PASSWORD": "change-me-now",
		}},
		{"production short bootstrap password", map[string]string{
			"DATABASE_URL": "postgres://x", "H6N_ENV": "production", "H6N_BASE_URL": "https://h6n.example",
			"H6N_SESSION_SECRET": "01234567890123456789012345678901", "H6N_BOOTSTRAP_EMAIL": "owner@example.test", "H6N_BOOTSTRAP_PASSWORD": "short",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Load(envMap(tt.env)); err == nil {
				t.Fatalf("expected error for %s", tt.name)
			}
		})
	}
}

func TestLoadProductionAndDedicatedKey(t *testing.T) {
	t.Parallel()
	key := bytes.Repeat([]byte{5}, 32)
	cfg, err := Load(envMap(map[string]string{
		"DATABASE_URL":               "postgres://x",
		"H6N_ENV":                    "production",
		"H6N_BASE_URL":               "https://h6n.example",
		"H6N_SESSION_SECRET":         "01234567890123456789012345678901",
		"H6N_BOOTSTRAP_EMAIL":        "owner@example.test",
		"H6N_BOOTSTRAP_PASSWORD":     "a-long-bootstrap-password",
		"H6N_SECRET_KEY":             base64.StdEncoding.EncodeToString(key),
		"H6N_INGEST_RATE_PER_MINUTE": "0",
		"H6N_ALLOWED_ORIGINS":        "https://H6N.vercel.app, https://preview.example.test/,https://h6n.vercel.app",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cfg.SecretKey, key) {
		t.Fatal("dedicated H6N_SECRET_KEY was not used")
	}
	if cfg.IngestRatePerMin != 0 {
		t.Fatalf("ingest rate = %d, want 0", cfg.IngestRatePerMin)
	}
	if cfg.WorkerInterval.String() != "2s" {
		t.Fatalf("worker interval default changed: %v", cfg.WorkerInterval)
	}
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "https://h6n.vercel.app" || cfg.AllowedOrigins[1] != "https://preview.example.test" {
		t.Fatalf("allowed origins = %#v", cfg.AllowedOrigins)
	}
}

func TestAllowedOriginsRejectsInvalid(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"h6n.vercel.app", "https://h6n.vercel.app/path", "ftp://h6n.example", "https://user:pass@h6n.example", "https://", "https://h6n.example?x=1", "https://h6n.example#x"} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			if _, err := Load(envMap(map[string]string{"DATABASE_URL": "postgres://x", "H6N_ALLOWED_ORIGINS": raw})); err == nil {
				t.Fatalf("accepted invalid origin %q", raw)
			}
		})
	}
}
