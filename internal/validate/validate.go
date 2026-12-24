// Package validate holds the shared input checks used by the store generator
// and the runtime. Every value that can reach YAML, SQL, shell-free command
// args, or a host path goes through one of these rules exactly once.
package validate

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"
)

var (
	envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	ociRepoPart   = `[a-z0-9]+(?:[._-]+[a-z0-9]+)*`
	ociRepoRegex  = regexp.MustCompile(`^` + ociRepoPart + `(?::[0-9]+)?(?:/` + ociRepoPart + `)*$`)
	ociTagRegex   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	digestRegex   = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	pathRegex     = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// SingleLine reports whether s is free of control characters and Unicode
// line/paragraph separators. Those characters can break out of YAML scalars
// even when a value looks like one line to an ASCII-only check.
func SingleLine(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

// CheckText verifies a bounded single-line text field.
func CheckText(field, value string, maxLen int) error {
	if !SingleLine(value) {
		return fmt.Errorf("%s contains control characters or Unicode line separators", field)
	}
	if len(value) > maxLen {
		return fmt.Errorf("%s is longer than %d bytes", field, maxLen)
	}
	return nil
}

// EnvKey reports whether key is a valid POSIX-style environment variable name.
func EnvKey(key string) bool {
	return envKeyPattern.MatchString(key)
}

// EnvValue rejects values that could inject YAML or split an env line.
func EnvValue(value string) error {
	if !SingleLine(value) {
		return errors.New("must be a single line without control or Unicode separator characters")
	}
	if len(value) > 64<<10 {
		return errors.New("is too long")
	}
	return nil
}

// OCIRepository reports whether s looks like a lower-case OCI repository name.
func OCIRepository(s string) bool {
	return s != "" && len(s) <= 255 && ociRepoRegex.MatchString(s)
}

// OCITag reports whether s is a syntactically valid tag.
func OCITag(s string) bool {
	return ociTagRegex.MatchString(s)
}

// PinnedTag rejects tags that conventionally move (latest, branch and
// nightly-style names). A digest is accepted as an immutable reference.
func PinnedTag(tag string) error {
	if tag == "" {
		return errors.New("has no tag")
	}
	if strings.HasPrefix(tag, "sha256:") {
		if !digestRegex.MatchString(tag) {
			return errors.New("digest must be sha256 followed by 64 lower-case hex digits")
		}
		return nil
	}
	if !OCITag(tag) {
		return errors.New("is not a valid OCI image tag")
	}
	lower := strings.ToLower(tag)
	if lower == "latest" || strings.HasPrefix(lower, "latest-") || strings.HasPrefix(lower, "latest_") ||
		lower == "main" || lower == "master" || lower == "nightly" || lower == "edge" ||
		lower == "dev" || lower == "develop" || lower == "stable" || lower == "rolling" ||
		lower == "canary" || lower == "unstable" {
		return errors.New("must be an immutable pinned tag, not a moving tag")
	}
	return nil
}

// SplitImageRef splits a final image reference into repository and tag (or
// digest). The final colon after the last slash is the tag separator.
func SplitImageRef(ref string) (repository, tag string, ok bool) {
	if ref == "" || !SingleLine(ref) {
		return "", "", false
	}
	if i := strings.Index(ref, "@"); i >= 0 {
		if strings.Contains(ref[i+1:], "@") {
			return "", "", false
		}
		return ref[:i], ref[i+1:], true
	}
	slash := strings.LastIndex(ref, "/")
	colon := strings.LastIndex(ref, ":")
	if colon > slash {
		return ref[:colon], ref[colon+1:], true
	}
	return ref, "", true
}

// ImageRef validates a final image reference: a registry-qualified repository
// with either a pinned tag or a sha256 digest.
func ImageRef(ref string) error {
	repository, tag, ok := SplitImageRef(ref)
	if !ok || tag == "" {
		return errors.New("image must include a repository and pinned tag or digest")
	}
	if err := ImageRepository(repository); err != nil {
		return err
	}
	return PinnedTag(tag)
}

// ImageRepository validates a repository and requires a registry host (a
// dotted/colon first path component or localhost), matching Podme's rule that
// store images are registry-qualified.
func ImageRepository(repository string) error {
	if !OCIRepository(repository) {
		return fmt.Errorf("repository %q is not a valid OCI repository name", repository)
	}
	first, _, hasSlash := strings.Cut(repository, "/")
	if !hasSlash || (first != "localhost" && !strings.Contains(first, ".") && !strings.Contains(first, ":")) {
		return fmt.Errorf("image %q must be registry-qualified", repository)
	}
	return nil
}

// ImageRepositoryName returns the repository part of a final image reference.
func ImageRepositoryName(ref string) string {
	repository, _, _ := SplitImageRef(ref)
	return repository
}

// AbsolutePath reports whether value is a clean absolute path without
// control characters, separators, or ".." segments.
func AbsolutePath(value string, allowRoot bool) bool {
	if value == "" || !SingleLine(value) || !pathRegex.MatchString(value) {
		return false
	}
	if !strings.HasPrefix(value, "/") {
		return false
	}
	clean := path.Clean(value)
	if clean != value {
		return false
	}
	if clean == "/" {
		return allowRoot
	}
	return !strings.Contains(value, "//")
}

// AbsolutePathError explains why a container path is unsafe.
func AbsolutePathError(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is empty", field)
	}
	if !SingleLine(value) {
		return fmt.Errorf("%s contains control characters or Unicode line separators", field)
	}
	if !strings.HasPrefix(value, "/") {
		return fmt.Errorf("%s %q must be an absolute path", field, value)
	}
	if value == "/" {
		return fmt.Errorf("%s cannot be /", field)
	}
	if strings.Contains(value, ":") || !pathRegex.MatchString(value) {
		return fmt.Errorf("%s %q contains characters that are not allowed in container paths", field, value)
	}
	clean := path.Clean(value)
	if clean != value || strings.Contains(value, "//") {
		return fmt.Errorf("%s %q must be a clean path without . or .. segments", field, value)
	}
	return nil
}
