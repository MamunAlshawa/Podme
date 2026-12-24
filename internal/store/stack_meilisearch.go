package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

const (
	meiliAppKeyEnv    = "__meilisearch_key"
	meiliKeyNamePref  = "podme-"
	meiliKeyDescr     = "Per-app key managed by PodmeCli"
	meiliKeysPageSize = 100
	meiliKeysMaxPages = 20
)

var meiliKeyUID = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

type meiliKeyInfo struct {
	UID         string   `json:"uid"`
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Actions     []string `json:"actions"`
	Indexes     []string `json:"indexes"`
	ExpiresAt   *string  `json:"expiresAt"`
}

type meiliKeysPage struct {
	Results []meiliKeyInfo `json:"results"`
	Total   int            `json:"total"`
	Offset  int            `json:"offset"`
	Limit   int            `json:"limit"`
}

func meilisearchDSN(_ stackCreds) string {
	return "http://meilisearch:7700"
}

// meilisearchCreds returns the per-app API key provisioned for this app. An
// empty value on the first token pass means the key has not been created yet;
// provisionMeilisearch creates and saves it before the compose is rendered.
func meilisearchCreds(_ string, cfg *appConfigFile) (stackCreds, error) {
	if cfg != nil && cfg.Env != nil {
		if key := cfg.Env[meiliAppKeyEnv]; key != "" {
			return stackCreds{password: key}, nil
		}
	}
	return stackCreds{}, nil
}

func waitForMeilisearch(ctx context.Context) error {
	return retryStack(ctx, stackReadyTimeout, "meilisearch", func() error {
		out, err := runOut(ctx, 10*time.Second, "podman", "exec", "meilisearch", "sh", "-c",
			"curl -fsS http://127.0.0.1:7700/health 2>/dev/null || wget -qO- http://127.0.0.1:7700/health 2>/dev/null")
		if err != nil {
			return err
		}
		if !strings.Contains(string(out), `"available"`) {
			return fmt.Errorf("unexpected health reply %q", strings.TrimSpace(string(out)))
		}
		return nil
	})
}

func meilisearchMasterKey() (string, error) {
	return stackAppValue(dbservice.Meilisearch, "MEILI_MASTER_KEY")
}

func meilisearchScope(app string) (dbservice.MeilisearchScope, error) {
	meta, err := storeMeta(app)
	if err != nil {
		return dbservice.MeilisearchScope{}, err
	}
	if meta.Meilisearch == nil {
		return dbservice.MeilisearchScope{}, fmt.Errorf("%s has no Meilisearch index/action declaration; run 'podmecli update' to refresh the store", app)
	}
	if err := dbservice.ValidateMeilisearchScope(meta.Meilisearch); err != nil {
		return dbservice.MeilisearchScope{}, fmt.Errorf("%s: %w; run 'podmecli update' to refresh the store", app, err)
	}
	return *meta.Meilisearch, nil
}

func meiliExec(ctx context.Context, timeout time.Duration, master, key string, stdin io.Reader, script string) ([]byte, error) {
	args := []string{"podman", "exec", "-i"}
	var env, secrets []string
	if master != "" {
		args = append(args, "--env", "PODME_MEILI_MASTER")
		env = append(env, "PODME_MEILI_MASTER="+master)
		secrets = append(secrets, master)
	}
	if key != "" {
		args = append(args, "--env", "PODME_MEILI_KEY")
		env = append(env, "PODME_MEILI_KEY="+key)
		secrets = append(secrets, key)
	}
	args = append(args, dbservice.Meilisearch, "sh", "-c", script)
	return runWithOptions(ctx, timeout, commandOptions{
		stdin:   stdin,
		env:     env,
		secrets: secrets,
	}, args...)
}

func listMeilisearchKeys(ctx context.Context, master string) ([]meiliKeyInfo, error) {
	var all []meiliKeyInfo
	for page := 0; page < meiliKeysMaxPages; page++ {
		offset := page * meiliKeysPageSize
		script := fmt.Sprintf(
			`curl -fsS -H "Authorization: Bearer $PODME_MEILI_MASTER" "http://127.0.0.1:7700/keys?limit=%d&offset=%d"`,
			meiliKeysPageSize, offset)
		out, err := meiliExec(ctx, 30*time.Second, master, "", nil, script)
		if err != nil {
			return nil, fmt.Errorf("listing meilisearch keys: %w", err)
		}
		var parsed meiliKeysPage
		if err := json.Unmarshal(out, &parsed); err != nil {
			return nil, fmt.Errorf("listing meilisearch keys: invalid response")
		}
		if len(parsed.Results) == 0 {
			break
		}
		all = append(all, parsed.Results...)
		if len(all) >= parsed.Total || len(parsed.Results) < meiliKeysPageSize {
			break
		}
	}
	return all, nil
}

func meiliKeysMatch(k meiliKeyInfo, app string, scope dbservice.MeilisearchScope) bool {
	if k.Name != meiliKeyNamePref+app || k.Description != meiliKeyDescr || k.ExpiresAt != nil {
		return false
	}
	actions := slices.Clone(k.Actions)
	indexes := slices.Clone(k.Indexes)
	wantActions := slices.Clone(scope.Actions)
	wantIndexes := slices.Clone(scope.Indexes)
	slices.Sort(actions)
	slices.Sort(indexes)
	slices.Sort(wantActions)
	slices.Sort(wantIndexes)
	return slices.Equal(actions, wantActions) && slices.Equal(indexes, wantIndexes)
}

func createMeilisearchKey(ctx context.Context, app, master string, scope dbservice.MeilisearchScope) (string, error) {
	body, err := json.Marshal(map[string]any{
		"name":        meiliKeyNamePref + app,
		"description": meiliKeyDescr,
		"actions":     scope.Actions,
		"indexes":     scope.Indexes,
		"expiresAt":   nil,
	})
	if err != nil {
		return "", err
	}
	out, err := meiliExec(ctx, 30*time.Second, master, "", bytes.NewReader(body),
		`curl -fsS -H "Authorization: Bearer $PODME_MEILI_MASTER" -H "Content-Type: application/json" --data-binary @- http://127.0.0.1:7700/keys`)
	if err != nil {
		return "", fmt.Errorf("creating meilisearch key for %s: %w", app, err)
	}
	var response struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(out, &response); err != nil {
		return "", fmt.Errorf("reading meilisearch key response: %w", err)
	}
	if response.Key == "" {
		return "", fmt.Errorf("meilisearch returned an empty key")
	}
	return response.Key, nil
}

func deleteMeilisearchKey(ctx context.Context, master, uid string) error {
	if !meiliKeyUID.MatchString(uid) {
		return fmt.Errorf("invalid meilisearch key uid")
	}
	script := fmt.Sprintf(
		`code=$(curl -sS -o /dev/null -w '%%{http_code}' -X DELETE -H "Authorization: Bearer $PODME_MEILI_MASTER" "http://127.0.0.1:7700/keys/%s"); case "$code" in 200|204|404) exit 0;; *) echo "unexpected HTTP status $code" >&2; exit 1;; esac`,
		uid)
	if _, err := meiliExec(ctx, 30*time.Second, master, "", nil, script); err != nil {
		return fmt.Errorf("deleting meilisearch key: %w", err)
	}
	return nil
}

func saveMeilisearchAppKey(app, key string) error {
	unlock, err := lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	meta, err := storeMeta(app)
	if err != nil {
		return err
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	changed := false
	if cfg.Env[meiliAppKeyEnv] != key {
		cfg.Env[meiliAppKeyEnv] = key
		changed = true
	}
	for envKey, raw := range meta.Env {
		token, err := envtoken.Parse(raw)
		if err != nil || token.Kind != envtoken.Stack || token.Service != dbservice.Meilisearch || token.Field != "password" {
			continue
		}
		if cfg.Env[envKey] != key {
			cfg.Env[envKey] = key
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return saveAppConfigUnlocked(app, cfg)
}

func provisionMeilisearch(ctx context.Context, app string, _ stackCreds) error {
	scope, err := meilisearchScope(app)
	if err != nil {
		return err
	}
	master, err := meilisearchMasterKey()
	if err != nil {
		return err
	}
	keys, err := listMeilisearchKeys(ctx, master)
	if err != nil {
		return err
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	existing := ""
	if cfg.Env != nil {
		existing = cfg.Env[meiliAppKeyEnv]
	}
	if existing != "" {
		for _, key := range keys {
			if key.Key == existing && meiliKeysMatch(key, app, scope) {
				return saveMeilisearchAppKey(app, existing)
			}
		}
	}
	for _, key := range keys {
		if meiliKeysMatch(key, app, scope) {
			return saveMeilisearchAppKey(app, key.Key)
		}
	}
	key, err := createMeilisearchKey(ctx, app, master, scope)
	if err != nil {
		return err
	}
	return saveMeilisearchAppKey(app, key)
}

func meiliStoredKey(app string) string {
	cfg, err := loadAppConfig(app)
	if err != nil || cfg.Env == nil {
		return ""
	}
	return cfg.Env[meiliAppKeyEnv]
}

func hasStaleMeilisearchKeys(ctx context.Context, app string) (bool, error) {
	meta, err := storeMeta(app)
	if err != nil {
		return false, err
	}
	if meta.Meilisearch == nil {
		return false, nil
	}
	current := meiliStoredKey(app)
	if current == "" {
		return false, nil
	}
	master, err := meilisearchMasterKey()
	if err != nil {
		return false, err
	}
	keys, err := listMeilisearchKeys(ctx, master)
	if err != nil {
		return false, err
	}
	for _, key := range keys {
		if key.Name == meiliKeyNamePref+app && key.Description == meiliKeyDescr && key.Key != current {
			return true, nil
		}
	}
	return false, nil
}

func revokeStaleMeilisearchKeys(ctx context.Context, app string) error {
	meta, err := storeMeta(app)
	if err != nil {
		return err
	}
	if meta.Meilisearch == nil {
		return nil
	}
	current := meiliStoredKey(app)
	if current == "" {
		return nil
	}
	master, err := meilisearchMasterKey()
	if err != nil {
		return err
	}
	keys, err := listMeilisearchKeys(ctx, master)
	if err != nil {
		return err
	}
	var errs []error
	for _, key := range keys {
		if key.Name != meiliKeyNamePref+app || key.Description != meiliKeyDescr || key.Key == current {
			continue
		}
		if key.UID == "" {
			errs = append(errs, fmt.Errorf("stale meilisearch key has no uid"))
			continue
		}
		if err := deleteMeilisearchKey(ctx, master, key.UID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
