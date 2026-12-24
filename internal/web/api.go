package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/labstack/echo/v5"
)

// appView is the single app shape the UI consumes. ID is the store directory
// name and the identifier every action takes; Name is the display name.
type appView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	AppNotes     string `json:"appNotes,omitempty"`
	Version      string `json:"version,omitempty"`
	Port         string `json:"port,omitempty"`
	Installed    bool   `json:"installed"`
	ActiveState  string `json:"activeState,omitempty"`
	SubState     string `json:"subState,omitempty"`
	URL          string `json:"url,omitempty"`
	NoRoute      bool   `json:"noRoute,omitempty"`
	HasEnvFields bool   `json:"hasEnvFields,omitempty"`
	CustomEnv    bool   `json:"customEnv,omitempty"`
	Error        string `json:"error,omitempty"`
}

func view(id string, installed bool) appView {
	meta := store.AppMetaFor(id)
	return appView{
		ID:           id,
		Name:         meta.Name,
		Description:  meta.Description,
		AppNotes:     meta.AppNotes,
		Version:      meta.Version,
		Port:         meta.Port,
		NoRoute:      meta.NoRoute,
		HasEnvFields: len(meta.EnvFields) > 0 || meta.CustomEnv,
		CustomEnv:    meta.CustomEnv,
		Installed:    installed,
	}
}

func registerAPI(e *echo.Echo, resources *resourceSampler) {
	g := e.Group("/api")

	g.GET("/health", func(c *echo.Context) error {
		v := store.CurrentVersion()
		return c.JSON(http.StatusOK, map[string]any{"ok": true, "version": v.Version, "prerelease": v.Prerelease})
	})

	registerAuth(g)

	// Everything below reads or changes the host, so it needs a session.
	a := g.Group("", requireAuth)
	a.GET("/apps", listApps)
	a.GET("/installed", listInstalled)
	a.GET("/apps/:app/icon", getAppIcon)
	a.GET("/apps/:app/mounts", getAppMounts)
	a.GET("/apps/:app/env", getAppEnv)
	a.GET("/apps/:app/env-fields", getAppEnvFields)
	a.GET("/apps/:app/status", getStatus)
	a.GET("/resources", resources.handle)
	a.POST("/apps/:app/install", installApp)
	a.PUT("/apps/:app/env", updateAppEnv)
	a.DELETE("/apps/:app", uninstallApp)
	a.POST("/apps/:app/start", startApp)
	a.POST("/apps/:app/stop", stopApp)

	a.GET("/config/domain", getDomain)
	a.PUT("/config/domain", putDomain)
	a.GET("/config/bind", getBind)
	a.PUT("/config/bind", putBind)
	a.PUT("/config/scheme", putScheme)
	a.GET("/config/timezone", getTimezone)
	a.PUT("/config/timezone", putTimezone)
	a.GET("/config/tls", getTLS)
	a.PUT("/config/tls", putTLS)
	a.GET("/tls/ca", getRootCA)
	a.POST("/setup", setup)

	a.POST("/update", update)
	a.GET("/podme/check", checkPodmeUpdate)
	a.POST("/podme/update", updatePodme)
	a.GET("/podme/update/status", updatePodmeStatus)
	a.POST("/backup/export", backupExport)
	a.POST("/backup/import", backupImport)
	a.DELETE("/volumes", purgeVolumes)
}

func listApps(c *echo.Context) error {
	names, err := store.StoreAppNames()
	if err != nil {
		return err
	}
	installed, err := store.InstalledAppNames()
	if err != nil {
		return err
	}

	out := make([]appView, 0, len(names))
	for _, name := range names {
		out = append(out, view(name, installed[name]))
	}
	return c.JSON(http.StatusOK, out)
}

func listInstalled(c *echo.Context) error {
	installed, err := store.InstalledAppNames()
	if err != nil {
		return err
	}

	ctx := c.Request().Context()
	out := make([]appView, 0, len(installed))
	for name := range installed {
		out = append(out, withStatus(ctx, view(name, true), localRequest(c)))
	}
	slices.SortFunc(out, func(a, b appView) int {
		return strings.Compare(a.Name, b.Name)
	})
	return c.JSON(http.StatusOK, out)
}

// getAppIcon serves the store's PNG icon. Icons are optional: a store app
// without one returns 404 and the UI shows a generic icon. SVG icons are never
// served so a store asset cannot run script on the UI origin.
func getAppIcon(c *echo.Context) error {
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	icon, mediaType, err := store.ReadAppIcon(c.Param("app"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Cached like the success path, so a store full of icon-less apps
			// does not re-fire a 404 per app on every page view.
			c.Response().Header().Set("Cache-Control", "public, max-age=300")
			return echo.NewHTTPError(http.StatusNotFound, "app has no icon")
		}
		return err
	}
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	return c.Blob(http.StatusOK, mediaType, icon)
}

func getStatus(c *echo.Context) error {
	v := view(c.Param("app"), true)
	status, err := store.AppStatus(c.Request().Context(), v.ID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, withStatusValue(v, status, localRequest(c)))
}

// withStatus attaches systemd state to an app view. A failed lookup is reported
// per app so one broken unit does not fail the whole list.
// localRequest reports whether the browser reached this server directly on the
// host, for example http://localhost:8090. App subdomains do not resolve there,
// so those clients get the published port instead of the proxied host.
func localRequest(c *echo.Context) bool {
	host := c.Request().Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func withStatus(ctx context.Context, v appView, local bool) appView {
	status, err := store.AppStatus(ctx, v.ID)
	if err != nil {
		slog.Warn("reading app status failed", slog.String("app", v.ID), slog.String("error", store.RedactSensitive(err.Error())))
		v.Error = "status unavailable"
		return v
	}
	return withStatusValue(v, status, local)
}

func withStatusValue(v appView, status store.AppServiceStatus, local bool) appView {
	v.ActiveState = status.ActiveState
	v.SubState = status.SubState
	if v.NoRoute {
		return v
	}
	if local && v.Port != "" {
		v.URL = fmt.Sprintf("http://127.0.0.1:%s", v.Port)
	} else if host, ok := store.AppURL(v.ID); ok {
		scheme, err := store.PublicScheme()
		if err != nil {
			scheme = "http"
		}
		v.URL = scheme + "://" + host
	}
	return v
}

type installRequest struct {
	Domain string            `json:"domain"`
	Mounts *[]store.Mount    `json:"mounts"`
	Env    map[string]string `json:"env"`
}

// timezoneGuard turns the mandatory-timezone refusal into a conflict the UI can
// show, instead of letting it read as a server fault.
func timezoneGuard(err error) error {
	if errors.Is(err, store.ErrTimezoneRequired) {
		return echo.NewHTTPError(http.StatusConflict, err.Error())
	}
	return err
}

func installApp(c *echo.Context) error {
	app := c.Param("app")
	var req installRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}

	opts := store.InstallOptions{Domain: req.Domain, Env: req.Env}
	if req.Mounts != nil {
		opts.Mounts = *req.Mounts
	}
	if err := store.InstallApp(c.Request().Context(), app, opts); err != nil {
		return timezoneGuard(err)
	}
	return c.JSON(http.StatusOK, view(app, true))
}

func getAppMounts(c *echo.Context) error {
	slots, err := store.AppMountSlots(c.Param("app"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"mounts": slots})
}

func getAppEnv(c *echo.Context) error {
	env, err := store.AppEnv(c.Param("app"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"env": env})
}

type updateEnvRequest struct {
	Env map[string]string `json:"env"`
}

func getAppEnvFields(c *echo.Context) error {
	fields, err := store.AppEnvFields(c.Param("app"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"fields": fields})
}

func updateAppEnv(c *echo.Context) error {
	app := c.Param("app")
	var req updateEnvRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if err := store.UpdateAppEnv(c.Request().Context(), app, req.Env); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, view(app, true))
}

func uninstallApp(c *echo.Context) error {
	app := c.Param("app")
	all := c.QueryParam("all") == "1" || c.QueryParam("all") == "true"
	if err := store.UninstallApp(c.Request().Context(), app, all); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

func startApp(c *echo.Context) error {
	app := c.Param("app")
	if err := store.StartApp(c.Request().Context(), app); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, view(app, true))
}

func stopApp(c *echo.Context) error {
	app := c.Param("app")
	if err := store.StopApp(c.Request().Context(), app); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, view(app, true))
}

func getDomain(c *echo.Context) error {
	domain, ok := store.Domain()
	scheme, err := store.PublicScheme()
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"domain": domain, "configured": ok, "scheme": scheme})
}

func getBind(c *echo.Context) error {
	bind, err := store.CaddyBind()
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{
		"bind":        bind,
		"port":        store.CaddyPort(),
		"caddyActive": store.CaddyRunning(c.Request().Context()),
	})
}

func getTimezone(c *echo.Context) error {
	timezone, configured := store.Timezone()
	return c.JSON(http.StatusOK, map[string]any{
		"timezone":   timezone,
		"suggested":  store.HostTimezone(),
		"configured": configured,
		"zones":      store.Timezones(),
	})
}

type timezoneRequest struct {
	Timezone string `json:"timezone"`
}

func putTimezone(c *echo.Context) error {
	var req timezoneRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if err := store.SaveTimezone(req.Timezone); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]string{"timezone": req.Timezone})
}

type bindRequest struct {
	Bind string `json:"bind"`
}

func putBind(c *echo.Context) error {
	var req bindRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if err := store.SaveBind(req.Bind); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"bind": req.Bind})
}

type schemeRequest struct {
	Scheme string `json:"scheme"`
}

func putScheme(c *echo.Context) error {
	var req schemeRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if err := store.SaveScheme(req.Scheme); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"scheme": req.Scheme})
}

type tlsRequest struct {
	TLS         string `json:"tls"`
	Email       string `json:"email"`
	ACMEStaging bool   `json:"acmeStaging"`
}

func getTLS(c *echo.Context) error {
	mode, err := store.TLSMode()
	if err != nil {
		return err
	}
	email, err := store.Email()
	if err != nil {
		return err
	}
	staging, err := store.ACMEStaging()
	if err != nil {
		return err
	}
	scheme, err := store.PublicScheme()
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{
		"tls":         mode,
		"email":       email,
		"acmeStaging": staging,
		"scheme":      scheme,
	})
}

// putTLS saves the mode and re-applies the proxy so the change reaches the UI
// site and every installed app.
func putTLS(c *echo.Context) error {
	var req tlsRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if err := store.SaveTLSSettings(req.TLS, req.Email, req.ACMEStaging); err != nil {
		return err
	}
	if err := store.RequireDomain(); err != nil {
		return err
	}
	if err := store.InstallCaddy(c.Request().Context()); err != nil {
		return err
	}
	scheme, err := store.PublicScheme()
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"tls": req.TLS, "scheme": scheme})
}

// getRootCA downloads Caddy's local authority, so a client can trust https in
// internal mode.
func getRootCA(c *echo.Context) error {
	cert, err := store.RootCA(c.Request().Context())
	if err != nil {
		return err
	}
	return c.Blob(http.StatusOK, "application/x-pem-file", cert)
}

type domainRequest struct {
	Domain string `json:"domain"`
}

func putDomain(c *echo.Context) error {
	var req domainRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if err := store.SaveDomain(req.Domain); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"domain": req.Domain})
}

func setup(c *echo.Context) error {
	var req domainRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if req.Domain != "" {
		if err := store.SaveDomain(req.Domain); err != nil {
			return err
		}
	}
	if err := store.RequireDomain(); err != nil {
		return err
	}
	if err := store.InstallCaddy(c.Request().Context()); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"ok": true, "port": store.CaddyPort()})
}

func update(c *echo.Context) error {
	ctx := c.Request().Context()
	if err := store.RefreshStore(ctx); err != nil {
		return timezoneGuard(err)
	}
	updates, err := store.CheckAppUpdates()
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"updates": updates})
}

type backupRequest struct {
	Path string `json:"path"`
}

func backupExport(c *echo.Context) error {
	var req backupRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	result, err := store.BackupExport(c.Request().Context(), req.Path)
	if err != nil {
		if len(result.Stopped) > 0 {
			return appsLeftStopped("export", result.Stopped)
		}
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{
		"volumes": len(result.Volumes), "stopped": result.Stopped, "apps": result.Apps,
		"leftovers": result.Leftovers,
	})
}

func backupImport(c *echo.Context) error {
	var req backupRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if req.Path == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "path is required")
	}
	result, err := store.BackupImport(c.Request().Context(), req.Path)
	if err != nil {
		if len(result.Stopped) > 0 {
			return appsLeftStopped("import", result.Stopped)
		}
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{
		"imported": result.Volumes, "stopped": result.Stopped, "apps": result.Apps,
		"leftovers": result.Leftovers,
	})
}

// appsLeftStopped reports a failed backup without the underlying error, which
// may carry command output. The app names are safe to show.
func appsLeftStopped(action string, stopped []string) error {
	return echo.NewHTTPError(http.StatusInternalServerError,
		fmt.Sprintf("%s failed; these apps were left stopped: %s. Restart them or run the %s again.", action, strings.Join(stopped, ", "), action))
}

type purgeRequest struct {
	Confirm string `json:"confirm"`
}

func purgeVolumes(c *echo.Context) error {
	var req purgeRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}
	if req.Confirm != "purge" {
		return echo.NewHTTPError(http.StatusBadRequest, `send {"confirm":"purge"} to remove every podme volume`)
	}
	if err := store.PurgeVolumesDeferCaddy(c.Request().Context()); err != nil {
		return err
	}
	if err := c.NoContent(http.StatusNoContent); err != nil {
		return err
	}
	if flusher, ok := c.Response().(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		time.Sleep(250 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := store.PurgeCaddyVolumes(ctx); err != nil {
			slog.Error("finishing purge of caddy volumes failed", slog.String("error", store.RedactSensitive(err.Error())))
		}
	}()
	return nil
}

// bindJSON treats an empty body as an empty request so handlers can accept both
// "no options" and a JSON object.
// maxBodyBytes bounds every JSON request. The auth endpoints are public, so an
// unbounded body would let anyone allocate memory through the proxy.
const maxBodyBytes = 64 << 10

func bindJSON(c *echo.Context, dst any) error {
	if c.Request().ContentLength == 0 {
		return nil
	}
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxBodyBytes)
	if err := c.Bind(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return echo.NewHTTPError(http.StatusRequestEntityTooLarge, "request body is too large")
		}
		return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON body")
	}
	return nil
}
