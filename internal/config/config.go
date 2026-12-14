package config

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"strings"
	"time"
	_ "time/tzdata"
)

// Config holds application runtime configuration loaded from environment variables.
type Config struct {
	Port                 string
	BaseURL              string
	DBPath               string
	SessionSecret        []byte
	KeycloakIssuerURL    string
	KeycloakClientID     string
	KeycloakClientSecret string
	KeycloakRedirectURL  string
	KeycloakRequiredRole string
	DevBypassAuth        bool
	Location             *time.Location
}

// Load reads configuration from environment variables and initializes Europe/Warsaw timezone.
func Load() (*Config, error) {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		return nil, err
	}

	secretStr := strings.TrimSpace(os.Getenv("SESSION_SECRET"))
	var secret []byte
	if secretStr == "" {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		slog.Warn("SESSION_SECRET not set; generated ephemeral key (sessions will reset on restart)")
	} else {
		secret = []byte(secretStr)
	}

	devBypass := strings.EqualFold(strings.TrimSpace(os.Getenv("DEV_BYPASS_AUTH")), "true")

	cfg := &Config{
		Port:                 getEnv("PORT", "8080"),
		BaseURL:              strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/"),
		DBPath:               getEnv("DB_PATH", "./data/koncerty.db"),
		SessionSecret:        secret,
		KeycloakIssuerURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("KEYCLOAK_ISSUER_URL")), "/"),
		KeycloakClientID:     getEnv("KEYCLOAK_CLIENT_ID", "koncerty-client"),
		KeycloakClientSecret: strings.TrimSpace(os.Getenv("KEYCLOAK_CLIENT_SECRET")),
		KeycloakRedirectURL:  strings.TrimSpace(os.Getenv("KEYCLOAK_REDIRECT_URL")),
		KeycloakRequiredRole: getEnv("KEYCLOAK_REQUIRED_ROLE", "concerts-manager"),
		DevBypassAuth:        devBypass,
		Location:             loc,
	}

	if cfg.DevBypassAuth {
		slog.Warn("DEV_BYPASS_AUTH=true: /admin authentication is bypassed for local development")
	}
	if !cfg.DevBypassAuth && cfg.KeycloakIssuerURL == "" {
		slog.Warn("KEYCLOAK_ISSUER_URL is empty and DEV_BYPASS_AUTH is false; OIDC login will fail until configured")
	}

	_ = hex.EncodedLen(len(secret))
	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
