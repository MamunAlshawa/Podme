package dbservice

import (
	"fmt"
	"regexp"
	"slices"
)

// MeilisearchScope declares the exact indexes and actions an app may use with
// its per-app Meilisearch API key. Index names are fixed by the upstream app;
// storegen rejects duplicate names across apps.
type MeilisearchScope struct {
	Indexes []string `yaml:"indexes" json:"Indexes"`
	Actions []string `yaml:"actions" json:"Actions"`
}

// ValidatePostgresExtensions checks names against the vetted allowlist and
// rejects duplicates. Dependencies are ordered by the runtime provisioner, so
// CASCADE is never needed.
func ValidatePostgresExtensions(extensions []string) error {
	seen := map[string]bool{}
	for _, ext := range extensions {
		if !slices.Contains(PostgresExtensionAllowlist, ext) {
			return fmt.Errorf("postgres extension %q is not on the allowlist", ext)
		}
		if seen[ext] {
			return fmt.Errorf("duplicate postgres extension %q", ext)
		}
		seen[ext] = true
	}
	return nil
}

// OrderPostgresExtensions expands allowlisted dependency edges and preserves
// the caller's order otherwise.
func OrderPostgresExtensions(extensions []string) []string {
	var out []string
	seen := map[string]bool{}
	var add func(string)
	add = func(ext string) {
		if seen[ext] {
			return
		}
		for _, dep := range PostgresExtensionDependencies[ext] {
			add(dep)
		}
		seen[ext] = true
		out = append(out, ext)
	}
	for _, ext := range extensions {
		add(ext)
	}
	return out
}

// MeilisearchAllowedActions are the index-scoped Meilisearch actions Podme
// permits on app keys. Global actions (such as version, key management, dumps,
// snapshots and network settings) stay with the master key.
var MeilisearchAllowedActions = []string{
	"search",
	"documents.add",
	"documents.get",
	"documents.delete",
	"indexes.create",
	"indexes.get",
	"settings.get",
	"settings.update",
	"tasks.get",
}

var meilisearchIndexName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidateMeilisearchScope checks that a manifest's Meilisearch declaration
// uses exact index names and only index-scoped actions.
func ValidateMeilisearchScope(scope *MeilisearchScope) error {
	if scope == nil {
		return fmt.Errorf("missing Meilisearch index/action declaration")
	}
	if len(scope.Indexes) == 0 {
		return fmt.Errorf("meilisearch declaration needs at least one index")
	}
	seenIndexes := map[string]bool{}
	for _, index := range scope.Indexes {
		if index == "" || len(index) > 400 || !meilisearchIndexName.MatchString(index) {
			return fmt.Errorf("invalid Meilisearch index name %q", index)
		}
		if seenIndexes[index] {
			return fmt.Errorf("duplicate Meilisearch index %q", index)
		}
		seenIndexes[index] = true
	}
	if len(scope.Actions) == 0 {
		return fmt.Errorf("meilisearch declaration needs at least one action")
	}
	seenActions := map[string]bool{}
	for _, action := range scope.Actions {
		if !slices.Contains(MeilisearchAllowedActions, action) {
			return fmt.Errorf("meilisearch action %q is not allowed on an app key", action)
		}
		if seenActions[action] {
			return fmt.Errorf("duplicate Meilisearch action %q", action)
		}
		seenActions[action] = true
	}
	return nil
}
