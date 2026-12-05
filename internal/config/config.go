// Package config loads settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds the settings read from the environment at startup. The env
// var name and default are noted per field.
type Config struct {
	HTTPAddr       string // HTTP_ADDR, ":8080"
	PublicURL      string // PUBLIC_URL, "http://localhost:8080": the hub as customers reach it
	MetricsAddr    string // METRICS_ADDR, ":9090"; "off" disables
	DatabaseURL    string // DATABASE_URL, empty selects in-memory storage
	DBMaxOpenConns int    // DB_MAX_OPEN_CONNS, 20
	DBMaxIdleConns int    // DB_MAX_IDLE_CONNS, 5
	EncryptionKey  string // ENCRYPTION_KEY, base64 of 32 bytes; required unless ENCRYPTION_KEY_VAULT is set
	RetiredKeys    string // ENCRYPTION_KEYS_RETIRED: comma-separated old keys still needed to read data

	// The encryption key can instead be kept wrapped by Vault's transit
	// engine; it is unwrapped once at startup.
	EncryptionKeyVault string        // ENCRYPTION_KEY_VAULT: the key's Vault ciphertext, "vault:v1:..."
	VaultAddr          string        // VAULT_ADDR
	VaultToken         string        // VAULT_TOKEN
	VaultTransitKey    string        // VAULT_TRANSIT_KEY, "hub"
	AdminToken         string        // ADMIN_TOKEN, required
	LogLevel           slog.Level    // LOG_LEVEL, info
	ShutdownTimeout    time.Duration // SHUTDOWN_TIMEOUT, 15s

	// Requests per minute; 0 disables the limit.
	RateLimitMerchantPerMin int // RATE_LIMIT_MERCHANT_PER_MIN, 600
	RateLimitIPPerMin       int // RATE_LIMIT_IP_PER_MIN, 1200
	RateLimitAdminPerMin    int // RATE_LIMIT_ADMIN_PER_MIN, 10
	// RateLimitConsoleSignInPerMin limits web console sign-in and two-factor
	// attempts per client IP.
	RateLimitConsoleSignInPerMin int    // RATE_LIMIT_CONSOLE_SIGNIN_PER_MIN, 10
	TrustProxy                   bool   // TRUST_PROXY, false
	TestModeEnabled              bool   // TEST_MODE_ENABLED, true: offer the built-in "test" provider
	ConsoleEnabled               bool   // CONSOLE_ENABLED, true: serve the web console at /console/
	RedisURL                     string // REDIS_URL; when set, rate limits are shared by all instances

	// CustomerDataRetentionDays erases customer details of finished payments
	// this many days old; 0 keeps them.
	CustomerDataRetentionDays int // CUSTOMER_DATA_RETENTION_DAYS, 0

	// A provider channel is skipped by routing for ProviderCooldown after
	// ProviderFailureThreshold consecutive timeouts or 5xx answers.
	ProviderFailureThreshold int           // PROVIDER_FAILURE_THRESHOLD, 5
	ProviderCooldown         time.Duration // PROVIDER_COOLDOWN, 30s

	// Provider base URL overrides, for staging proxies or the local mocks.
	// Empty keeps the provider's real URL.
	MidtransSandboxURL string // MIDTRANS_SANDBOX_URL
	XenditBaseURL      string // XENDIT_BASE_URL
	DOKUSandboxURL     string // DOKU_SANDBOX_URL
	// FaspayProductionURL replaces Faspay's production host, which Faspay's
	// integration team confirms per merchant.
	FaspayProductionURL string // FASPAY_PRODUCTION_URL
}

func Load() (Config, error) {
	cfg := Config{
		HTTPAddr:      getEnv("HTTP_ADDR", ":8080"),
		PublicURL:     getEnv("PUBLIC_URL", "http://localhost:8080"),
		MetricsAddr:   getEnv("METRICS_ADDR", ":9090"),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		EncryptionKey: os.Getenv("ENCRYPTION_KEY"),
		RetiredKeys:   os.Getenv("ENCRYPTION_KEYS_RETIRED"),

		EncryptionKeyVault: os.Getenv("ENCRYPTION_KEY_VAULT"),
		VaultAddr:          os.Getenv("VAULT_ADDR"),
		VaultToken:         os.Getenv("VAULT_TOKEN"),
		VaultTransitKey:    getEnv("VAULT_TRANSIT_KEY", "hub"),
		AdminToken:         os.Getenv("ADMIN_TOKEN"),

		MidtransSandboxURL: os.Getenv("MIDTRANS_SANDBOX_URL"),
		XenditBaseURL:      os.Getenv("XENDIT_BASE_URL"),
		DOKUSandboxURL:     os.Getenv("DOKU_SANDBOX_URL"),

		FaspayProductionURL: strings.TrimRight(os.Getenv("FASPAY_PRODUCTION_URL"), "/"),
	}

	var errs []error

	if err := cfg.LogLevel.UnmarshalText([]byte(getEnv("LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
	}

	timeout, err := time.ParseDuration(getEnv("SHUTDOWN_TIMEOUT", "15s"))
	if err != nil {
		errs = append(errs, fmt.Errorf("SHUTDOWN_TIMEOUT: %w", err))
	}
	cfg.ShutdownTimeout = timeout

	cfg.CustomerDataRetentionDays = getInt("CUSTOMER_DATA_RETENTION_DAYS", 0, &errs)
	cfg.ProviderFailureThreshold = getInt("PROVIDER_FAILURE_THRESHOLD", 5, &errs)
	if cfg.ProviderFailureThreshold == 0 {
		errs = append(errs, errors.New("PROVIDER_FAILURE_THRESHOLD: must be at least 1"))
	}
	if cfg.ProviderCooldown, err = time.ParseDuration(getEnv("PROVIDER_COOLDOWN", "30s")); err != nil || cfg.ProviderCooldown <= 0 {
		errs = append(errs, fmt.Errorf("PROVIDER_COOLDOWN: must be a positive duration such as 30s"))
	}

	cfg.DBMaxOpenConns = getInt("DB_MAX_OPEN_CONNS", 20, &errs)
	cfg.DBMaxIdleConns = getInt("DB_MAX_IDLE_CONNS", 5, &errs)
	cfg.RedisURL = os.Getenv("REDIS_URL")
	cfg.RateLimitMerchantPerMin = getInt("RATE_LIMIT_MERCHANT_PER_MIN", 600, &errs)
	cfg.RateLimitIPPerMin = getInt("RATE_LIMIT_IP_PER_MIN", 1200, &errs)
	cfg.RateLimitAdminPerMin = getInt("RATE_LIMIT_ADMIN_PER_MIN", 10, &errs)
	cfg.RateLimitConsoleSignInPerMin = getInt("RATE_LIMIT_CONSOLE_SIGNIN_PER_MIN", 10, &errs)
	if cfg.TrustProxy, err = strconv.ParseBool(getEnv("TRUST_PROXY", "false")); err != nil {
		errs = append(errs, fmt.Errorf("TRUST_PROXY: %w", err))
	}
	if cfg.ConsoleEnabled, err = strconv.ParseBool(getEnv("CONSOLE_ENABLED", "true")); err != nil {
		errs = append(errs, fmt.Errorf("CONSOLE_ENABLED: %w", err))
	}
	if cfg.TestModeEnabled, err = strconv.ParseBool(getEnv("TEST_MODE_ENABLED", "true")); err != nil {
		errs = append(errs, fmt.Errorf("TEST_MODE_ENABLED: %w", err))
	}

	if u, err := url.Parse(cfg.PublicURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" && u.Path != "/" {
		errs = append(errs, fmt.Errorf("PUBLIC_URL: must be an http(s) origin such as https://pay.example.com, got %q", cfg.PublicURL))
	}
	switch {
	case cfg.EncryptionKeyVault != "" && (cfg.VaultAddr == "" || cfg.VaultToken == ""):
		errs = append(errs, errors.New("ENCRYPTION_KEY_VAULT needs VAULT_ADDR and VAULT_TOKEN"))
	case cfg.EncryptionKeyVault == "" && cfg.EncryptionKey == "":
		errs = append(errs, errors.New("ENCRYPTION_KEY is required (generate with: openssl rand -base64 32), or ENCRYPTION_KEY_VAULT"))
	}
	if cfg.AdminToken == "" {
		errs = append(errs, errors.New("ADMIN_TOKEN is required"))
	}

	return cfg, errors.Join(errs...)
}

// getInt reads a non-negative integer and records a parse error in errs.
func getInt(key string, fallback int, errs *[]error) int {
	v := getEnv(key, strconv.Itoa(fallback))
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		*errs = append(*errs, fmt.Errorf("%s: must be a non-negative integer, got %q", key, v))
		return fallback
	}
	return n
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
