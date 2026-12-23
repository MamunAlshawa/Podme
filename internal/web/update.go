package web

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/labstack/echo/v5"
)

func checkPodmeUpdate(c *echo.Context) error {
	release, available, err := store.UpdateAvailable(c.Request().Context())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{
		"version":         store.CurrentVersion().Version,
		"latest":          release.Version,
		"updateAvailable": available,
	})
}

// updatePodme replaces the binary on disk and restarts the active serve unit
// after the success response has been flushed. The UI waits for the new
// process and reloads itself.
func updatePodme(c *echo.Context) error {
	current := store.CurrentVersion().Version

	release, available, err := store.UpdateAvailable(c.Request().Context())
	if err != nil {
		return err
	}
	if !available {
		return c.JSON(http.StatusOK, map[string]any{"updated": false, "version": current})
	}
	if err := store.InstallRelease(c.Request().Context(), release); err != nil {
		return err
	}
	if err := c.JSON(http.StatusOK, map[string]any{
		"updated": true,
		"from":    current,
		"to":      release.Version,
	}); err != nil {
		return err
	}
	if flusher, ok := c.Response().(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		time.Sleep(250 * time.Millisecond)
		if _, err := store.RestartServeService(context.Background(), true); err != nil {
			slog.Error("restarting podmecli-serve after update failed", slog.Any("error", err))
		}
	}()
	return nil
}
