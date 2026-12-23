package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// TLS modes stored in config.json "TLS".
const (
	TLSAcme     = "acme"
	TLSInternal = "internal"
)

// acmeStagingCA is Let's Encrypt's staging directory. Its certificates are not
// trusted anywhere, so it is only for testing issuance without burning quota.
const acmeStagingCA = "https://acme-staging-v02.api.letsencrypt.org/directory"

// emailPattern keeps the value Caddyfile-safe: no whitespace, newlines, or
// braces, so it cannot inject directives into the global block.
var emailPattern = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)

// rootCAContainerPath is Caddy's local authority, created on first use in the
// podme-caddy-data volume. Clients must trust it for TLS internal.
const rootCAContainerPath = "/data/caddy/pki/authorities/local/root.crt"

// TLSMode reports how the proxy terminates TLS. An unset or stale mode reads
// as internal, so a config file from an older build still gets https.
func TLSMode() (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	if cfg.TLS == TLSAcme {
		return TLSAcme, nil
	}
	return TLSInternal, nil
}

func validateTLSMode(mode string) error {
	if !slices.Contains([]string{TLSAcme, TLSInternal}, mode) {
		return invalid(fmt.Errorf("tls mode %q is not acme or internal", mode))
	}
	return nil
}

func SaveTLS(mode string) error {
	if err := validateTLSMode(mode); err != nil {
		return err
	}
	return updateConfig(func(cfg *Config) error {
		cfg.TLS = mode
		return nil
	})
}

func Email() (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	return cfg.Email, nil
}

// SaveEmail stores the ACME account address. An empty value clears it, which
// lets Caddy register without an expiry notice address.
func validateEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	if email != "" && !emailPattern.MatchString(email) {
		return "", invalid(fmt.Errorf("email %q is not an address", email))
	}
	return email, nil
}

func SaveEmail(email string) error { //nolint:dupl // single-field config setters mirror each other
	email, err := validateEmail(email)
	if err != nil {
		return err
	}
	return updateConfig(func(cfg *Config) error {
		cfg.Email = email
		return nil
	})
}

// SaveTLSSettings validates and stores the three proxy TLS fields together.
func SaveTLSSettings(mode, email string, staging bool) error {
	if err := validateTLSMode(mode); err != nil {
		return err
	}
	email, err := validateEmail(email)
	if err != nil {
		return err
	}
	return updateConfig(func(cfg *Config) error {
		cfg.TLS = mode
		cfg.Email = email
		cfg.ACMEStaging = staging
		return nil
	})
}

func ACMEStaging() (bool, error) {
	cfg, err := loadConfig()
	if err != nil {
		return false, err
	}
	return cfg.ACMEStaging, nil
}

func SaveACMEStaging(staging bool) error {
	return updateConfig(func(cfg *Config) error {
		cfg.ACMEStaging = staging
		return nil
	})
}

// RootCA returns the certificate for Caddy's local authority. Caddy only
// creates it once it has issued a certificate, so a fresh internal-mode setup
// has to be visited before the file exists.
func RootCA(ctx context.Context) ([]byte, error) {
	if err := requireCaddy(); err != nil {
		return nil, err
	}
	id, err := caddyContainerID(ctx)
	if err != nil {
		return nil, err
	}
	out, err := runOut(ctx, 30*time.Second, "podman", "exec", id, "cat", rootCAContainerPath)
	if err != nil {
		if strings.Contains(err.Error(), "No such file") {
			return nil, errors.New("the local CA is not created yet, open the UI over https once first")
		}
		return nil, fmt.Errorf("reading the local CA: %w", err)
	}
	return out, nil
}
