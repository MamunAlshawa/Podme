package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

const meiliAppKeyEnv = "__meilisearch_key"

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

// meilisearchActions are the index/document APIs apps use. Key management,
// dumps, snapshots, metrics, network and experimental endpoints stay with the
// master key, so an app cannot create keys or export the shared service.
var meilisearchActions = []string{
	"search",
	"documents.*",
	"indexes.*",
	"settings.*",
	"tasks.*",
	"stats.get",
	"version",
	"chatCompletions",
	"chats.*",
	"chatsSettings.*",
}

func meilisearchMasterKey() (string, error) {
	return stackAppValue(dbservice.Meilisearch, "MEILI_MASTER_KEY")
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

func meilisearchKeyValid(ctx context.Context, key string) (bool, error) {
	out, err := meiliExec(ctx, 30*time.Second, "", key, nil,
		`curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $PODME_MEILI_KEY" http://127.0.0.1:7700/indexes`)
	if err != nil {
		return false, fmt.Errorf("checking meilisearch key: %w", err)
	}
	switch strings.TrimSpace(string(out)) {
	case "200":
		return true, nil
	case "401", "403":
		return false, nil
	default:
		return false, fmt.Errorf("checking meilisearch key: unexpected HTTP status %q", strings.TrimSpace(string(out)))
	}
}

func createMeilisearchKey(ctx context.Context, app, master string) (string, error) {
	body, err := json.Marshal(map[string]any{
		"name":        "podme-" + app,
		"description": "Per-app key managed by PodmeCli",
		"actions":     meilisearchActions,
		"indexes":     []string{"*"},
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
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	existing := ""
	if cfg.Env != nil {
		existing = cfg.Env[meiliAppKeyEnv]
	}
	if existing != "" {
		valid, err := meilisearchKeyValid(ctx, existing)
		if err != nil {
			return err
		}
		if valid {
			return saveMeilisearchAppKey(app, existing)
		}
	}
	master, err := meilisearchMasterKey()
	if err != nil {
		return err
	}
	key, err := createMeilisearchKey(ctx, app, master)
	if err != nil {
		return err
	}
	return saveMeilisearchAppKey(app, key)
}
