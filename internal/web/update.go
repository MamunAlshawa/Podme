package web

import (
	"net/http"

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

// updatePodme replaces the binary on disk. The running server keeps executing
// the old code, so the UI reports that a restart is needed.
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
	return c.JSON(http.StatusOK, map[string]any{
		"updated":         true,
		"from":            current,
		"to":              release.Version,
		"restartRequired": true,
	})
}
