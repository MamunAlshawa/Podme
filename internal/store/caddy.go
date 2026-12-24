package store

import (
	"errors"
	"regexp"

	"github.com/MamunAlshawa/PodmeCli/internal/ports"
)

const (
	caddyPort = ports.CaddyHTTP

	caddyTLSPort = ports.CaddyHTTPS

	// caddyImage is pinned to one release, like the store apps, so a setup is
	// reproducible. Bump it with a release after checking that the tag exists
	// on Docker Hub: it is the version behind the floating "2-alpine" tag.
	caddyImage = "docker.io/library/caddy:2.11.9-alpine"

	caddyComposeName = "podme-caddy"

	caddyContainerPath = "/etc/caddy/Caddyfile"

	caddyConfDir = "/etc/caddy/conf.d"

	// The admin API stays off the host loopback: network_mode host shares the
	// host netns, so a TCP admin endpoint would let any local user reconfigure
	// the proxy. A unix socket inside the private mount is reachable only
	// through 'podman exec'.
	caddyAdminSocket = "run/caddy/admin.sock"

	caddyAdminDir = "run"

	lowestHostPort = ports.Lowest

	defaultCaddyBind = "127.0.0.1"

	// WebUIAddr is where 'podmecli serve' listens on loopback. The backend is
	// HTTPS with a Podme-generated certificate so Caddy authenticates it and a
	// local user who preempts the port cannot capture the password.
	WebUIAddr = "127.0.0.1:8090"

	webUIPort = ports.WebUI

	// ClientIPHeader is set by Caddy from the real remote address and only
	// trusted by podmecli serve for loopback connections.
	ClientIPHeader = "X-Podme-Client-IP"
)

const (
	caddyUnit       = caddyComposeName + ".service"
	caddyDataVolume = caddyComposeName + "-data"
	caddyCfgVolume  = caddyComposeName + "-config"
)

const caddyFileTemplate = `{
	http_port %[1]d
	https_port %[2]d
%[3]s}

# Catch-all so the proxy always answers, even before any app is installed,
# and so an unknown or missing Host header gets a clear 404.
:%[1]d {
	bind %[5]s
	header {
		-Server
		-X-Powered-By
		-Alt-Svc
		-Via
	}
	respond "no route for this host" 404
}

%[6]s# Per-app sites, one file per app, managed by podmecli.
import %[4]s/*.caddy
`

// uiCSP is the UI Content Security Policy. Nuxt's static export uses inline
// bootstrap scripts/styles, so unsafe-inline remains necessary there; inline
// event-handler attributes are still blocked and forms may only post same-site.
const uiCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; script-src-attr 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

// UIContentSecurityPolicy returns the policy shared by Caddy and direct serve.
func UIContentSecurityPolicy() string {
	return uiCSP
}

// uiHeaders harden the web UI. App sites keep their own headers, because an
// app may legitimately need inline scripts or framing.
const uiHeaders = `		X-Content-Type-Options "nosniff"
		X-Frame-Options "DENY"
		Referrer-Policy "same-origin"
		Content-Security-Policy "` + uiCSP + `"
`

// dnsLabelPattern matches one DNS label; app names and domain labels both
// have to pass it before they reach a path or a Caddyfile.
var dnsLabelPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?$`)

var ErrCaddySetupRequired = errors.New("podme caddy is not set up, run 'podmecli setup' first")
