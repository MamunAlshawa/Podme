package web

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/store"

	"github.com/labstack/echo/v5"
)

const (
	sessionCookie       = "__Host-podme_session"
	legacySessionCookie = "podme_session"
)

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
	var tokens []string
	for _, cookie := range c.Request().Cookies() {
		if cookie.Name == sessionCookie {
			tokens = append(tokens, cookie.Value)
		}
	}
	if len(tokens) != 1 {
		return false
	}
	return store.SessionValid(tokens[0], time.Now())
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
	key := clientIP(c)
	if wait := loginLimits.wait(key); wait > 0 {
		return loginThrottled(c, wait)
	}

	var req passwordRequest
	if err := bindJSON(c, &req); err != nil {
		return err
	}

	// Reserve the single bcrypt slot before touching bcrypt so parallel
	// requests cannot spawn unbounded password hashing work.
	select {
	case loginSlot <- struct{}{}:
		defer func() { <-loginSlot }()
	default:
		return loginThrottled(c, time.Second)
	}
	if wait := loginLimits.wait(key); wait > 0 {
		return loginThrottled(c, wait)
	}

	ok, err := store.CheckPassword(req.Password)
	if err != nil {
		return err
	}
	if !ok {
		loginLimits.noteFailure(key)
		// Slow down guessing without leaking whether a password exists.
		time.Sleep(400 * time.Millisecond)
		return echo.NewHTTPError(http.StatusUnauthorized, "wrong password")
	}
	loginLimits.clear(key)
	return startSession(c)
}

func loginThrottled(c *echo.Context, wait time.Duration) error {
	seconds := int(wait.Seconds()) + 1
	if seconds < 1 {
		seconds = 1
	}
	c.Response().Header().Set("Retry-After", strconv.Itoa(seconds))
	return echo.NewHTTPError(http.StatusTooManyRequests, "too many attempts, try again shortly")
}

func authLogout(c *echo.Context) error {
	// Only a request carrying a valid session may revoke sessions; the endpoint
	// stays public so the UI can clear expired cookies, but an unauthenticated
	// caller must not be able to sign the owner out.
	if authenticated(c) {
		if err := store.RevokeSessions(); err != nil {
			return err
		}
	}
	clearSessionCookies(c)
	return c.NoContent(http.StatusNoContent)
}

func clearSessionCookies(c *echo.Context) {
	expireCookie(c, sessionCookie, "/", "")
	domain, ok := store.Domain()
	if !ok {
		domain = ""
	}
	// Clear legacy host-only and parent-domain cookies, including any path
	// variant an app subdomain may have set, while logging out.
	for _, path := range []string{"/", "/api"} {
		expireCookie(c, legacySessionCookie, path, "")
		if domain != "" {
			expireCookie(c, legacySessionCookie, path, domain)
		}
	}
}

func expireCookie(c *echo.Context, name, path, domain string) {
	cookie := &http.Cookie{ //nolint:gosec // Secure is always set for session cookies
		Name:     name,
		Value:    "",
		Path:     path,
		Domain:   domain,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		Secure:   true,
	}
	http.SetCookie(c.Response(), cookie)
}

func startSession(c *echo.Context) error {
	token, err := store.IssueSession(time.Now())
	if err != nil {
		return err
	}
	cookie := &http.Cookie{ //nolint:gosec // __Host- cookie: Secure, Path=/, no Domain
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(store.SessionTTL.Seconds()),
		Secure:   true,
	}
	http.SetCookie(c.Response(), cookie)
	_, timezoneSet := store.Timezone()
	return c.JSON(http.StatusOK, authStatusResponse{Authenticated: true, PasswordSet: true, TimezoneSet: timezoneSet})
}

// clientIP returns the network peer address, or the real client address Caddy
// forwards for loopback connections. Caddy overwrites the header on the UI site
// with the client's remote host, so one client cannot lock out another.
func clientIP(c *echo.Context) string {
	remote := c.Request().RemoteAddr
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = strings.Trim(remote, "[]")
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		header := strings.TrimSpace(c.Request().Header.Get(store.ClientIPHeader))
		if len(header) > 0 && len(header) <= 64 {
			header = strings.Trim(header, "[]")
			if parsed := net.ParseIP(header); parsed != nil {
				return parsed.String()
			}
			if host, _, splitErr := net.SplitHostPort(header); splitErr == nil {
				if parsed := net.ParseIP(strings.Trim(host, "[]")); parsed != nil {
					return parsed.String()
				}
			}
		}
	}
	if ip != nil {
		return ip.String()
	}
	return host
}

const (
	maxLoginClients  = 4096
	maxLoginFailures = 5
	loginWindow      = time.Minute
	loginCooldown    = time.Minute
)

type loginClient struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
	lastSeen     time.Time
}

type loginLimiter struct {
	mu      sync.Mutex
	clients map[string]*loginClient
}

var loginLimits = &loginLimiter{clients: map[string]*loginClient{}}

func (l *loginLimiter) wait(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.pruneLocked(now)
	state := l.clients[key]
	if state == nil {
		return 0
	}
	if state.blockedUntil.After(now) {
		return state.blockedUntil.Sub(now)
	}
	return 0
}

func (l *loginLimiter) noteFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.pruneLocked(now)
	state := l.clients[key]
	if state == nil {
		if len(l.clients) >= maxLoginClients {
			l.evictOldestLocked()
		}
		state = &loginClient{}
		l.clients[key] = state
	}
	if state.windowStart.IsZero() || now.Sub(state.windowStart) > loginWindow {
		state.failures = 0
		state.windowStart = now
	}
	state.failures++
	state.lastSeen = now
	if state.failures >= maxLoginFailures {
		state.blockedUntil = now.Add(loginCooldown)
		state.failures = 0
		state.windowStart = now
	}
}

func (l *loginLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.clients, key)
}

func (l *loginLimiter) pruneLocked(now time.Time) {
	for key, state := range l.clients {
		if !state.blockedUntil.After(now) && now.Sub(state.lastSeen) > 2*loginWindow {
			delete(l.clients, key)
		}
	}
}

func (l *loginLimiter) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for key, state := range l.clients {
		if oldestKey == "" || state.lastSeen.Before(oldest) {
			oldestKey = key
			oldest = state.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.clients, oldestKey)
	}
}

var loginSlot = make(chan struct{}, 1)
