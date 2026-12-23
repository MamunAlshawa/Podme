package web

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/labstack/echo/v5"
)

const sessionCookie = "podme_session"

// requireAuth gates every API route that touches the host. The login/setup
// endpoints and /api/health stay public so the UI can render the sign-in page.
func requireAuth(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if !authenticated(c) {
			return echo.NewHTTPError(http.StatusUnauthorized, "sign in required")
		}
		return next(c)
	}
}

func authenticated(c *echo.Context) bool {
	cookie, err := c.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	return store.SessionValid(cookie.Value, time.Now())
}

// registerAuth adds the public auth endpoints. The privileged routes live under
// the requireAuth group in registerAPI. Password setup is deliberately not an
// HTTP endpoint; it happens in the CLI before serve starts listening.
func registerAuth(g *echo.Group) {
	g.GET("/auth/status", authStatus)
	g.POST("/auth/login", authLogin)
	g.POST("/auth/logout", authLogout)
}

type authStatusResponse struct {
	Authenticated bool `json:"authenticated"`
	PasswordSet   bool `json:"passwordSet"`
	TimezoneSet   bool `json:"timezoneSet"`
}

func authStatus(c *echo.Context) error {
	set, err := store.PasswordSet()
	if err != nil {
		return err
	}
	_, timezoneSet := store.Timezone()
	return c.JSON(http.StatusOK, authStatusResponse{
		Authenticated: set && authenticated(c),
		PasswordSet:   set,
		TimezoneSet:   timezoneSet,
	})
}

type passwordRequest struct {
	Password string `json:"password"`
}

func authLogin(c *echo.Context) error {
	// Caddy proxies every request from loopback, so per-IP limits would key on
	// 127.0.0.1 for all clients. Throttle the single account instead.
	if wait := loginWait(); wait > 0 {
		return loginThrottled(c, wait)
	}

	var req passwordRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}

	// Reserve the only login slot before touching bcrypt. Without this,
	// parallel requests all pass loginWait() before the first failure updates
	// the counter, bypassing the attempt limit and spawning unbounded bcrypt
	// work.
	select {
	case loginSlot <- struct{}{}:
		defer func() { <-loginSlot }()
	default:
		return loginThrottled(c, time.Second)
	}
	if wait := loginWait(); wait > 0 {
		return loginThrottled(c, wait)
	}

	ok, err := store.CheckPassword(req.Password)
	if err != nil {
		return err
	}
	if !ok {
		noteLoginFailure()
		// Slow down guessing without leaking whether a password exists.
		time.Sleep(400 * time.Millisecond)
		return echo.NewHTTPError(http.StatusUnauthorized, "wrong password")
	}
	clearLoginFailures()
	return startSession(c)
}

func loginThrottled(c *echo.Context, wait time.Duration) error {
	c.Response().Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	return echo.NewHTTPError(http.StatusTooManyRequests, "too many attempts, try again shortly")
}

func authLogout(c *echo.Context) error {
	c.SetCookie(&http.Cookie{ //nolint:gosec // Secure comes from secureCookie() below
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Secure:   secureCookie(),
	})
	return c.NoContent(http.StatusNoContent)
}

func startSession(c *echo.Context) error {
	token, err := store.IssueSession(time.Now())
	if err != nil {
		return err
	}
	c.SetCookie(&http.Cookie{ //nolint:gosec // Secure comes from secureCookie() below
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(store.SessionTTL.Seconds()),
		Secure:   secureCookie(),
	})
	_, timezoneSet := store.Timezone()
	return c.JSON(http.StatusOK, authStatusResponse{Authenticated: true, PasswordSet: true, TimezoneSet: timezoneSet})
}

// secureCookie keeps the session off plain HTTP once the advertised URL is
// https. A front proxy that terminates TLS sets Scheme, so it is covered too.
func secureCookie() bool {
	scheme, err := store.PublicScheme()
	return err == nil && scheme == "https"
}

const (
	maxLoginFailures = 5
	loginCooldown    = time.Minute
)

// loginGuard counts failures for the single account. Anyone who can reach the
// UI can also lock the owner out for a minute; that is the cost of a cheap
// brute-force brake on a single-user server.
var loginGuard struct {
	sync.Mutex
	failures int
	window   time.Time
	until    time.Time
}

var loginSlot = make(chan struct{}, 1)

func loginWait() time.Duration {
	loginGuard.Lock()
	defer loginGuard.Unlock()
	if wait := time.Until(loginGuard.until); wait > 0 {
		return wait
	}
	return 0
}

func noteLoginFailure() {
	loginGuard.Lock()
	defer loginGuard.Unlock()
	now := time.Now()
	if now.After(loginGuard.window) {
		loginGuard.failures = 0
		loginGuard.window = now.Add(loginCooldown)
	}
	loginGuard.failures++
	if loginGuard.failures >= maxLoginFailures {
		loginGuard.until = now.Add(loginCooldown)
		loginGuard.failures = 0
	}
}

func clearLoginFailures() {
	loginGuard.Lock()
	defer loginGuard.Unlock()
	loginGuard.failures = 0
	loginGuard.window = time.Time{}
	loginGuard.until = time.Time{}
}
