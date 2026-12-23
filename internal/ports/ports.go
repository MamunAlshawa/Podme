// Package ports holds the host ports Podme reserves for itself.
package ports

const (
	// CaddyHTTP is the proxy's plain HTTP listener.
	CaddyHTTP = 1212
	// CaddyHTTPS is the proxy's TLS listener.
	CaddyHTTPS = 1213
	// WebUI is where 'podmecli serve' listens.
	WebUI = 8090
	// Lowest is the first unprivileged port an app may publish.
	Lowest = 1024
	// Highest is the largest TCP port.
	Highest = 65535
)

// Reserved reports whether port is owned by Podme itself.
func Reserved(port int) bool {
	return port == CaddyHTTP || port == CaddyHTTPS || port == WebUI
}
