package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MamunAlshawa/PodmeCli/internal/redact"
)

// SensitiveValues returns secrets currently saved by PodmeCli for redacting
// diagnostic reports. It is best-effort and never fails a report.
func SensitiveValues() []string {
	found := map[string]bool{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if len(value) < 4 {
			return
		}
		lower := strings.ToLower(value)
		switch lower {
		case "true", "false", "yes", "no", "on", "off", "enabled", "disabled", "null", "none":
			return
		}
		found[value] = true
	}
	if auth, err := loadAuth(); err == nil {
		add(auth.Secret)
		add(auth.Hash)
	}
	root, err := configRoot()
	if err != nil {
		return mapValues(found)
	}
	appsDir := filepath.Join(root, "apps")
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return mapValues(found)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		app := strings.TrimSuffix(entry.Name(), ".json")
		cfg, err := loadAppConfig(app)
		if err != nil {
			continue
		}
		for key, value := range cfg.Env {
			if isSensitiveEnvKey(key) {
				add(value)
			}
		}
	}
	return mapValues(found)
}

func mapValues(found map[string]bool) []string {
	values := make([]string, 0, len(found))
	for value := range found {
		values = append(values, value)
	}
	slices.Sort(values)
	return values
}

func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	if strings.HasPrefix(upper, "__") {
		// Hidden allocation markers (numeric DB IDs/reset flags) are not
		// secrets; only hidden credential material is registered.
		for _, part := range []string{"PASSWORD", "KEY", "SECRET", "TOKEN", "CREDENTIAL"} {
			if strings.Contains(upper, part) {
				return true
			}
		}
		return false
	}
	for _, part := range []string{
		"SECRET", "PASSWORD", "PASSWD", "PASS", "TOKEN", "KEY", "CREDENTIAL",
		"AUTH", "JWT", "PRIVATE", "SESSION", "COOKIE", "DSN", "API_KEY", "APIKEY",
	} {
		if strings.Contains(upper, part) {
			return true
		}
	}
	if strings.HasSuffix(upper, "_URL") || strings.HasSuffix(upper, "_URI") {
		return true
	}
	return upper == "DATABASE_URL" || upper == "REDIS_URL"
}

// RedactSensitive removes known secret values and credential patterns from
// diagnostic text.
func RedactSensitive(text string) string {
	return redact.Text(text, SensitiveValues())
}
