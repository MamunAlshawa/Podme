package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
)

// dist holds the generated Nuxt SPA. `just ui` replaces it with the real build;
// the committed .gitkeep keeps `//go:embed` working without Bun installed, and
// requests fall back to the "ui is not built" 404 until then.
//
//go:embed all:dist
var distFS embed.FS

func registerUI(e *echo.Echo) {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	files := http.FileServerFS(sub)

	// RouteNotFound doubles as the SPA fallback: any path that is not a real
	// asset is served index.html so client-side routes deep-link correctly.
	e.RouteNotFound("/*", func(c *echo.Context) error {
		p := strings.TrimPrefix(c.Request().URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if strings.HasPrefix(p, "api/") {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}

		if _, err := fs.Stat(sub, p); err == nil {
			if strings.HasPrefix(p, "_nuxt/") {
				c.Response().Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(c.Response(), c.Request())
			return nil
		}

		data, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "ui is not built (run 'just ui')")
		}
		c.Response().Header().Set("Cache-Control", "no-cache")
		return c.HTMLBlob(http.StatusOK, data)
	})
}
