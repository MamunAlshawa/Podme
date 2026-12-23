package store

import (
	"context"
	"fmt"
	"time"
)

// bootstrapMastodon patches the bundled nginx config so it forwards Podme's
// X-Forwarded-Proto instead of its own http scheme. Rails has force_ssl on and
// would otherwise redirect every request to the same https URL forever.
func bootstrapMastodon(ctx context.Context, app, domain string, env map[string]string) error {
	if err := waitForLinuxServerInit(ctx, app, bootstrapReadyTimeout); err != nil {
		return err
	}
	configFile := "/config/nginx/site-confs/default.conf"
	old := "proxy_set_header X-Forwarded-Proto $scheme;"
	new := "proxy_set_header X-Forwarded-Proto $http_x_forwarded_proto;"
	if _, err := runOut(ctx, 30*time.Second, "podman", "exec", app, "sed", "-i", "s|"+old+"|"+new+"|g", configFile); err != nil {
		return fmt.Errorf("patching mastodon proxy headers: %w", err)
	}
	if _, err := runOut(ctx, 30*time.Second, "podman", "exec", app, "s6-svc", "-h", "/run/service/svc-nginx"); err != nil {
		return fmt.Errorf("reloading mastodon nginx: %w", err)
	}
	return nil
}
