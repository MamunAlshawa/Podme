package store

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// ServeServiceName is the user unit installed by install.sh for the web UI.
const ServeServiceName = "podmecli-serve.service"

// serveServiceActive reports whether the serve user unit is currently active.
// A missing unit or inactive service is not an error; a systemctl/DBus failure
// is, so an upgrade cannot silently skip restarting an active service.
func serveServiceActive(ctx context.Context) (bool, error) {
	out, err := runOut(ctx, 10*time.Second, "systemctl", "--user", "is-active", ServeServiceName)
	if err == nil {
		return strings.TrimSpace(string(out)) == "active", nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		switch exitErr.ExitCode() {
		case 3, 4: // inactive/activating/failed, or unit not found
			slog.Debug("podmecli-serve is not active", slog.Any("error", err))
			return false, nil
		}
	}
	return false, fmt.Errorf("checking whether %s is active: %w", ServeServiceName, err)
}

// RestartServeService restarts an active podmecli-serve unit. It returns false
// when there is no active unit. noWait queues the restart without waiting for
// the job so a handler running inside the service can return its response
// first.
func RestartServeService(ctx context.Context, noWait bool) (bool, error) {
	active, err := serveServiceActive(ctx)
	if err != nil {
		return false, err
	}
	if !active {
		return false, nil
	}
	args := []string{"systemctl", "--user", "restart"}
	if noWait {
		args = append(args, "--no-block")
	}
	args = append(args, ServeServiceName)
	if err := run(ctx, 30*time.Second, args...); err != nil {
		return true, fmt.Errorf("restarting %s: %w", ServeServiceName, err)
	}
	return true, nil
}

// WaitForServeVersion polls the local web UI health endpoint until it reports
// want. It bounds the wait so a broken service restart fails loudly.
func WaitForServeVersion(ctx context.Context, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	roots, err := ServeTLSConfig()
	if err != nil {
		return err
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			ServerName: "127.0.0.1",
			MinVersion: tls.VersionTLS12,
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport}
	url := "https://" + WebUIAddr + "/api/health"
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			resp, doErr := client.Do(req)
			if doErr != nil {
				lastErr = doErr
			} else {
				body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				switch {
				case readErr != nil:
					lastErr = readErr
				case resp.StatusCode != http.StatusOK:
					lastErr = fmt.Errorf("health returned %s", resp.Status)
				default:
					var payload struct {
						Version string `json:"version"`
					}
					if err := json.Unmarshal(body, &payload); err != nil {
						lastErr = fmt.Errorf("reading health response: %w", err)
					} else if payload.Version == want {
						return nil
					} else {
						lastErr = fmt.Errorf("reports version %q, want %q", payload.Version, want)
					}
				}
			}
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return fmt.Errorf("%s did not become ready: %w", ServeServiceName, lastErr)
			}
			return fmt.Errorf("%s did not become ready: %w", ServeServiceName, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}
