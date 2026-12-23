package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// appBootstraps holds first-run setup that has to happen after an app is
// started: the steps a web installer would otherwise ask the user for. A hook
// runs on every install, so it must be idempotent.
var appBootstraps = map[string]func(ctx context.Context, app, domain string, env map[string]string) error{
	"nextcloud":   bootstrapNextcloud,
	"projectsend": bootstrapProjectsend,
	"mastodon":    bootstrapMastodon,
}

// bootstrapReadyTimeout bounds how long a hook waits for the app to start and
// answer its first-run command.
const bootstrapReadyTimeout = 2 * time.Minute

const linuxServerInitMarker = "[ls.io-init] done."

// bootstrapApp runs the app's first-run hook, if it has one, with its saved
// env values.
func bootstrapApp(ctx context.Context, app, domain string) error {
	run, ok := appBootstraps[app]
	if !ok {
		return nil
	}
	cfg, err := loadAppConfig(app)
	if err != nil {
		return err
	}
	env := make(map[string]string, len(cfg.Env))
	for key, value := range cfg.Env {
		if !strings.HasPrefix(key, internalEnvPrefix) {
			env[key] = value
		}
	}
	return run(ctx, app, domain, env)
}

// linuxServerInitDone reports whether the container's startup log shows that
// the LinuxServer init script finished this start. Running commands before it
// finishes can race with its permission and file setup.
func linuxServerInitDone(logs string) bool {
	return strings.Contains(logs, linuxServerInitMarker)
}

// waitForLinuxServerInit waits until the current container start's
// [ls.io-init] done. marker appears in the logs.
func waitForLinuxServerInit(ctx context.Context, app string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		stateJSON, err := runOut(ctx, 15*time.Second, "podman", "inspect", "--format", "{{json .State}}", app)
		if err == nil {
			var state struct {
				StartedAt string `json:"StartedAt"`
			}
			if err = json.Unmarshal(stateJSON, &state); err == nil {
				var logs []byte
				if logs, err = runOut(ctx, 15*time.Second, "podman", "logs", "--since", state.StartedAt, app); err == nil {
					if linuxServerInitDone(string(logs)) {
						return nil
					}
					err = fmt.Errorf("startup log does not show %q yet", linuxServerInitMarker)
				}
			}
		}
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("waiting for %s to initialize: %w", app, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
