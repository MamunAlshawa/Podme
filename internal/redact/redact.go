// Package redact removes known secret values and common credential shapes from
// text before it reaches logs, stderr, or diagnostic reports.
package redact

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

var patterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{
		regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`),
		`${1}[REDACTED]`,
	},
	{
		regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{12,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})\b`),
		`[REDACTED]`,
	},
	{
		regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^/\s:@]+:)[^@\s/]+@`),
		`${1}[REDACTED]@`,
	},
	{
		regexp.MustCompile(`(?i)\b(password|passwd|pass|secret|token|api[_-]?key|apikey|auth|authorization|credential)(\s*[:=]\s*)(["']?)([^\s"'` + "`" + `,;]+)`),
		`${1}${2}${3}[REDACTED]`,
	},
	{
		regexp.MustCompile(`(?i)([?&](?:token|key|secret|password|auth|api[_-]?key)=)[^&\s]+`),
		`${1}[REDACTED]`,
	},
}

// Patterns masks credential-looking substrings without needing to know the
// exact saved value.
func Patterns(text string) string {
	if text == "" {
		return text
	}
	for _, p := range patterns {
		text = p.re.ReplaceAllString(text, p.repl)
	}
	return text
}

// Text masks known secret values (including their JSON-escaped form) and then
// applies the pattern rules.
func Text(text string, secrets []string) string {
	if text == "" {
		return text
	}
	ordered := slices.Clone(secrets)
	slices.SortFunc(ordered, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	for _, secret := range ordered {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "[REDACTED]")
		if escaped, err := json.Marshal(secret); err == nil {
			jsonForm := string(escaped[1 : len(escaped)-1])
			if jsonForm != secret {
				text = strings.ReplaceAll(text, jsonForm, "[REDACTED]")
			}
		}
	}
	return Patterns(text)
}
