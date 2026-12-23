// Package web serves the PodmeCli JSON API and the embedded Nuxt UI.
//
// The API is an internal surface for the bundled UI. It requires a password
// session and defaults to loopback, matching the rest of PodmeCli (one user,
// one host).
package web

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

// DefaultAddr keeps the UI on loopback; caddy publishes it at the bare domain.
// Signing in does not make it safe to expose the password over plain HTTP on
// another port, so binding elsewhere stays an explicit opt-in.
const DefaultAddr = store.WebUIAddr

// Serve runs the API and UI until ctx is cancelled.
func Serve(ctx context.Context, addr string) error {
	if addr == "" {
		addr = DefaultAddr
	}

	e := echo.New()
	e.Logger = slog.Default()
	e.HTTPErrorHandler = httpErrorHandler
	// Recover outermost: a panic becomes one logged 500 instead of a dropped
	// connection. RequestID runs before the logger so every line can carry it.
	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	e.Use(requestLogger())
	e.Use(sameOriginGuard)

	resourceCtx, stopResources := context.WithCancel(ctx)
	defer stopResources()
	resources := newResourceSampler()
	resources.start(resourceCtx)

	registerAPI(e, resources)
	registerUI(e)

	return echo.StartConfig{
		Address:         addr,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: 10 * time.Second,
		BeforeServeFunc: func(s *http.Server) error {
			s.ReadHeaderTimeout = 10 * time.Second
			s.ReadTimeout = 2 * time.Minute
			s.IdleTimeout = 2 * time.Minute
			return nil
		},
	}.Start(ctx, e)
}

// IsLoopback reports whether addr binds only to the local machine.
func IsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type errorBody struct {
	Error string `json:"error"`
	// RequestID lets a user quote the matching log line.
	RequestID string `json:"requestId,omitempty"`
}

// httpErrorHandler turns store errors into a stable JSON shape. The store
// messages are already app-prefixed and user-facing, so they are passed through
// unchanged.
func httpErrorHandler(c *echo.Context, err error) {
	if resp, unwrapErr := echo.UnwrapResponse(c.Response()); unwrapErr == nil && resp.Committed {
		return
	}

	code := http.StatusInternalServerError
	message := "internal server error"

	// A store error usually wraps others, so the most specific kind decides:
	// a command failure inside an app error is still a command failure.
	var httpErr *echo.HTTPError
	var cmdErr *store.CmdError
	var validationErr *store.ValidationError
	var appErr *store.AppError
	switch {
	case errors.As(err, &httpErr):
		code = httpErr.Code
		message = httpErr.Message
	case echo.StatusCode(err) != 0:
		code = echo.StatusCode(err)
		message = http.StatusText(code)
	case errors.Is(err, store.ErrNotInstalled):
		code = http.StatusNotFound
		message = err.Error()
	case errors.Is(err, store.ErrCaddySetupRequired):
		code = http.StatusConflict
		message = err.Error()
	case errors.As(err, &cmdErr):
		// The command line and its output carry host paths, so only the
		// program and the reason reach the client.
		code = http.StatusBadGateway
		message = "the system command failed, check the podmecli log for details"
		if errors.As(err, &appErr) {
			message = appErr.App + ": " + cmdErr.Brief()
		}
		slog.Error("system command failed",
			slog.String("error", err.Error()),
			slog.String("request_id", c.Response().Header().Get(echo.HeaderXRequestID)),
			slog.String("method", c.Request().Method),
			slog.String("path", c.Request().URL.Path))
	case errors.As(err, &validationErr):
		code = http.StatusBadRequest
		message = err.Error()
	case errors.As(err, &appErr):
		// Unknown app errors can wrap host paths or command details. Only
		// validation and command failures have safe client-facing messages.
		code = http.StatusInternalServerError
		message = "internal server error"
	case errors.Is(err, context.Canceled):
		code = http.StatusRequestTimeout
		message = err.Error()
	}

	requestID := c.Response().Header().Get(echo.HeaderXRequestID)
	if code == http.StatusInternalServerError {
		slog.Error("request failed", slog.String("error", err.Error()), slog.String("request_id", requestID))
	}
	body := errorBody{Error: message, RequestID: requestID}
	if jsonErr := c.JSON(code, body); jsonErr != nil {
		slog.Error("writing error response", slog.Any("error", jsonErr))
	}
}

// sameOriginGuard blocks drive-by requests from other websites. A session
// cookie would otherwise be attached to a cross-site POST to 127.0.0.1. A
// custom header cannot be set cross-origin without a preflight, which this
// server never allows.
func sameOriginGuard(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		req := c.Request()
		switch req.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return next(c)
		}

		if req.Header.Get("X-Podme-Request") == "" {
			return echo.NewHTTPError(http.StatusForbidden, "missing X-Podme-Request header")
		}
		if origin := req.Header.Get("Origin"); origin != "" && !sameOrigin(origin, req.Host) {
			return echo.NewHTTPError(http.StatusForbidden, "cross-origin request refused")
		}
		if (req.ContentLength > 0 || req.ContentLength < 0 || len(req.TransferEncoding) > 0) &&
			!strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
			return echo.NewHTTPError(http.StatusUnsupportedMediaType, "content-type must be application/json")
		}
		return next(c)
	}
}

// requestLogger writes one line per request. The level follows the status, so a
// binary at the production warn level reports failures only, while -v shows the
// whole stream.
func requestLogger() echo.MiddlewareFunc {
	return middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogRequestID: true,
		LogMethod:    true,
		LogURIPath:   true,
		LogStatus:    true,
		LogLatency:   true,
		LogRemoteIP:  true,
		LogUserAgent: true,
		// Let the logger run the error handler first, so it records the real
		// status after store errors are mapped to 4xx/5xx codes.
		HandleError: true,
		LogValuesFunc: func(c *echo.Context, v middleware.RequestLoggerValues) error {
			level := slog.LevelInfo
			switch {
			case v.Status >= 500:
				level = slog.LevelError
			case v.Status >= 400:
				level = slog.LevelWarn
			}

			attrs := []slog.Attr{
				slog.String("request_id", v.RequestID),
				slog.String("method", v.Method),
				slog.String("path", v.URIPath),
				slog.Int("status", v.Status),
				slog.Duration("latency", v.Latency),
				slog.String("remote_ip", v.RemoteIP),
				slog.String("user_agent", v.UserAgent),
			}
			if v.Error != nil {
				attrs = append(attrs, slog.String("error", v.Error.Error()))
			}
			slog.LogAttrs(c.Request().Context(), level, "request", attrs...)
			return nil
		},
	})
}

func sameOrigin(origin, host string) bool {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(origin, "http://"), "https://")
	return trimmed == host
}
