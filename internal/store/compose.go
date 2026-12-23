package store

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

func scalarValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw[0] == '"' || raw[0] == '\'' {
		end := strings.IndexByte(raw[1:], raw[0])
		if end < 0 {
			return ""
		}
		return raw[1 : 1+end]
	}
	if idx := strings.IndexAny(raw, " \t#"); idx >= 0 {
		return raw[:idx]
	}
	return raw
}

// composeImages lists the images a compose file uses.
func composeImages(content string) []string {
	var images []string
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "image:")
		if !ok {
			continue
		}
		img := scalarValue(rest)
		if img != "" && !strings.HasPrefix(img, "$") {
			images = append(images, img)
		}
	}
	return images
}

func composeUsesHostNetwork(content string) bool {
	for line := range strings.SplitSeq(content, "\n") {
		_, value, ok := strings.Cut(line, "network_mode:")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if strings.EqualFold(value, "host") {
			return true
		}
	}
	return false
}

// envKeys lists the ${VAR} names a compose file needs, ignoring DOMAIN, which
// comes from the configured domain instead of podme-app.json Env.
func envKeys(content string) []string {
	var keys []string
	for _, match := range envPlaceholder.FindAllStringSubmatch(content, -1) {
		key := match[1]
		if key == "DOMAIN" || slices.Contains(keys, key) {
			continue
		}
		keys = append(keys, key)
	}
	return keys
}

// composeVolumeNames lists the top-level named volumes declared by a rendered
// compose file. Only these exact names belong to an app; prefix matching would
// let an app such as "calibre" claim "calibre-web" volumes.
func composeVolumeNames(content string) ([]string, error) {
	var doc struct {
		Volumes map[string]any `yaml:"volumes"`
	}
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(doc.Volumes))
	for name := range doc.Volumes {
		if strings.HasPrefix(name, volumePrefix) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}
