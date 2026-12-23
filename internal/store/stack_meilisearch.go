package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
)

func meilisearchDSN(_ stackCreds) string {
	return "http://meilisearch:7700"
}

// meilisearchCreds returns the one shared master key. Meilisearch has no
// per-app accounts in Podme's setup, so Linkwarden receives the same key that
// the service uses. Save it on the service config now so installing the
// service later uses the same value.
func meilisearchCreds(_ string, _ *appConfigFile) (stackCreds, error) {
	cfg, err := loadAppConfig(dbservice.Meilisearch)
	if err != nil {
		return stackCreds{}, err
	}
	key := cfg.Env["MEILI_MASTER_KEY"]
	if key == "" {
		generated, err := envtoken.NewSecret("password")
		if err != nil {
			return stackCreds{}, err
		}
		key = generated
		if cfg.Env == nil {
			cfg.Env = map[string]string{}
		}
		cfg.Env["MEILI_MASTER_KEY"] = key
		if err := saveAppConfigUnlocked(dbservice.Meilisearch, cfg); err != nil {
			return stackCreds{}, err
		}
	}
	return stackCreds{password: key}, nil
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

func provisionMeilisearch(context.Context, string, stackCreds) error {
	return nil
}
