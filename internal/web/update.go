package web

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/labstack/echo/v5"
)

type upgradeStatus struct {
	State   string `json:"state"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Message string `json:"message,omitempty"`
}

var updateState struct {
	sync.Mutex
	status upgradeStatus
}

func setUpgradeStatus(status upgradeStatus) {
	updateState.Lock()
	updateState.status = status
	updateState.Unlock()
}

func updatePodmeStatus(c *echo.Context) error {
	updateState.Lock()
	status := updateState.status
	updateState.Unlock()
	if status.State == "" {
		status.State = "idle"
	}
	return c.JSON(http.StatusOK, status)
}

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
// after the success response has been flushed. The UI polls health and the
// update status endpoint; a failed restart rolls the binary back and reports
// the failure there instead of leaving a broken upgrade silently in place.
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
	setUpgradeStatus(upgradeStatus{State: "restarting", From: current, To: release.Version})
	if err := c.JSON(http.StatusOK, map[string]any{
		"updated": true,
		"from":    current,
		"to":      release.Version,
		"restart": "scheduled",
	}); err != nil {
		return err
	}
	if flusher, ok := c.Response().(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		time.Sleep(250 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		restarted, err := store.RestartServeService(ctx, true)
		if err != nil {
			message := "restart failed: " + store.RedactSensitive(err.Error())
			if rollbackErr := store.RollbackRelease(); rollbackErr != nil {
				message += "; rollback failed: " + store.RedactSensitive(rollbackErr.Error())
			}
			setUpgradeStatus(upgradeStatus{State: "failed", From: current, To: release.Version, Message: message})
			slog.Error("podmecli-serve update failed", slog.String("error", message))
			return
		}
		if !restarted {
			message := "podmecli-serve is not active; the binary was replaced but the service was not restarted"
			setUpgradeStatus(upgradeStatus{State: "failed", From: current, To: release.Version, Message: message})
			slog.Error("podmecli-serve update incomplete", slog.String("error", message))
		}
	}()
	return nil
}
