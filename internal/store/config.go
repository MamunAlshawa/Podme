package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Domain string `json:"Domain"`
	// Bind is the address the Podme caddy listens on. Empty means loopback.
	Bind string `json:"Bind,omitempty"`
	// Scheme is the URL scheme clients see, http or https. Empty derives it
	// from TLS, so a front proxy can advertise https without touching caddy.
	Scheme string `json:"Scheme,omitempty"`
	// TLS selects how the proxy terminates TLS: acme or internal.
	TLS string `json:"TLS,omitempty"`
	// Email is the ACME account address. Only used with TLS acme.
	Email string `json:"Email,omitempty"`
	// ACMEStaging points Caddy at the Let's Encrypt staging directory, whose
	// certificates are not trusted. Only used with TLS acme.
	ACMEStaging bool `json:"ACMEStaging,omitempty"`
	// Timezone is the IANA name installed apps run in. Empty means the host's
	// zone, falling back to Etc/UTC.
	Timezone string `json:"Timezone,omitempty"`
}

func loadConfig() (*Config, error) {
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			slog.Debug("config file does not exist", slog.String("path", path))
			return &Config{}, nil
		}
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	slog.Debug("config loaded", slog.String("path", path), slog.String("domain", cfg.Domain))
	return &cfg, nil
}

func saveConfig(cfg *Config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data, filePerm); err != nil {
		return err
	}
	slog.Debug("config saved", slog.String("path", path), slog.String("domain", cfg.Domain))
	return nil
}

func SaveDomain(domain string) error { //nolint:dupl // single-field config setters mirror each other

	if err := validateDomain(domain); err != nil {
		return invalid(err)
	}
	return updateConfig(func(cfg *Config) error {
		cfg.Domain = domain
		return nil
	})
}

// updateConfig applies a change to the single config file under the store
// lock, so the CLI and a served web UI never interleave their load and save.
// No exported store function calls it while already holding the lock.
func updateConfig(fn func(*Config) error) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := fn(cfg); err != nil {
		return err
	}
	return saveConfig(cfg)
}

func ResolveDomain(flag string) (string, error) {
	domain := flag
	if domain == "" {
		cfg, err := loadConfig()
		if err != nil {
			return "", err
		}
		domain = cfg.Domain
	}
	if domain != "" {
		if err := validateDomain(domain); err != nil {
			return "", err
		}
	}
	return domain, nil
}

// ErrTimezoneRequired is returned when an app would be created before the
// first-run timezone is stored. The setup command always saves one.
var ErrTimezoneRequired = errors.New("no timezone configured, run 'podmecli config set-timezone <area/city>'")

// RequireTimezone refuses work that would install or refresh apps while the
// timezone is still implicit, so every app starts in the zone the user chose.
func RequireTimezone() error {
	if _, ok := Timezone(); !ok {
		return ErrTimezoneRequired
	}
	return nil
}

func RequireDomain() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Domain == "" {
		return invalid(errors.New("no domain configured, run 'podmecli setup --domain example.com' or 'podmecli config set-domain example.com'"))
	}
	return nil
}

func Domain() (string, bool) {
	cfg, err := loadConfig()
	if err != nil || cfg.Domain == "" {
		return "", false
	}
	return cfg.Domain, true
}

func AppURL(app string) (string, bool) {
	domain, ok := Domain()
	if !ok {
		return "", false
	}
	return app + "." + domain, true
}

// PublicScheme is the scheme clients use for app URLs. An explicit Scheme
// wins, so a front proxy that terminates TLS can advertise https while caddy
// still speaks plain HTTP. Otherwise the TLS mode decides.
func PublicScheme() (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	if cfg.Scheme != "" {
		return cfg.Scheme, nil
	}
	return "https", nil
}

// Timezone returns the configured zone, falling back to the host's.
func Timezone() (string, bool) {
	cfg, err := loadConfig()
	if err != nil || cfg.Timezone == "" {
		return HostTimezone(), false
	}
	return cfg.Timezone, true
}

// HostTimezone reads the zone the host itself runs in.
func HostTimezone() string {
	target, err := os.Readlink("/etc/localtime")
	if err == nil {
		if i := strings.Index(target, "/zoneinfo/"); i >= 0 {
			return target[i+len("/zoneinfo/"):]
		}
	}
	return "Etc/UTC"
}

// validateTimezone checks a name against the host's TZif database and returns
// the trimmed value.
func validateTimezone(timezone string) (string, error) {
	timezone = strings.TrimSpace(timezone)
	switch {
	case timezone == "":
		return "", invalid(fmt.Errorf("timezone is empty"))
	case strings.HasPrefix(timezone, "/"), strings.Contains(timezone, ".."):
		return "", invalid(fmt.Errorf("timezone %q is not a valid name", timezone))
	}
	path := filepath.Join(zoneinfoDir, timezone)
	info, err := os.Stat(path)
	if err != nil {
		return "", invalid(fmt.Errorf("unknown timezone %q", timezone))
	}
	if !info.Mode().IsRegular() || !isZoneFile(path, timezone) {
		return "", invalid(fmt.Errorf("timezone %q is not a valid zone", timezone))
	}
	return timezone, nil
}

// SaveTimezone validates against the zoneinfo database on disk, so a typo is
// rejected at set time rather than producing a container that starts in UTC.
func SaveTimezone(timezone string) error { //nolint:dupl // single-field config setters mirror each other
	timezone, err := validateTimezone(timezone)
	if err != nil {
		return err
	}
	return updateConfig(func(cfg *Config) error {
		cfg.Timezone = timezone
		return nil
	})
}

func SaveScheme(scheme string) error {
	if scheme != "http" && scheme != "https" {
		return invalid(fmt.Errorf("scheme %q is not http or https", scheme))
	}
	return updateConfig(func(cfg *Config) error {
		cfg.Scheme = scheme
		return nil
	})
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), dirPerm); err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, filePerm); err != nil {
		return err
	}
	slog.Debug("copied file", slog.String("src", src), slog.String("dst", dst))
	return nil
}
