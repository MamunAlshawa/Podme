package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// SensitiveValues returns secrets currently saved by PodmeCli for redacting
// diagnostic reports. It is best-effort and never fails a report.
func SensitiveValues() []string {
	found := map[string]bool{}
	add := func(value string) {
		if len(value) >= 4 {
			found[value] = true
		}
	}
	if auth, err := loadAuth(); err == nil {
		add(auth.Secret)
	}
	root, err := configRoot()
	if err != nil {
		return nil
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
		return true
	}
	if upper == "DATABASE_URL" || upper == "REDIS_URL" {
		return true
	}
	for _, part := range []string{"SECRET", "PASSWORD", "PASSWD", "TOKEN", "KEY", "CREDENTIAL"} {
		if strings.Contains(upper, part) {
			return true
		}
	}
	return false
}

// RedactSensitive removes known secret values from diagnostic text.
func RedactSensitive(text string) string {
	return redactText(text, SensitiveValues())
}
