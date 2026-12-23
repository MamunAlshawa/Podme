package store

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func CaddyPort() int {
	return caddyPort
}

// CaddyBind is the address the proxy listens on. Loopback keeps the proxy
// private; 0.0.0.0 (or a LAN address) exposes it to the network.
func CaddyBind() (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	if cfg.Bind == "" {
		return defaultCaddyBind, nil
	}
	return cfg.Bind, nil
}
func SaveBind(addr string) error { //nolint:dupl // single-field config setters mirror each other

	if err := validateBind(addr); err != nil {
		return invalid(err)
	}
	return updateConfig(func(cfg *Config) error {
		cfg.Bind = addr
		return nil
	})
}
func validateBind(addr string) error {
	if addr == "" {
		return errors.New("bind address is empty")
	}
	if net.ParseIP(addr) == nil {
		return fmt.Errorf("bind address %q is not an IP address", addr)
	}
	return nil
}
func parseAppPort(raw string) (int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, fmt.Errorf("no \"Port\" declared in podme-app.json")
	}
	port, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("\"Port\" %q is not a number", raw)
	}
	if port < lowestHostPort || port > 65535 {
		return 0, fmt.Errorf("\"Port\" %d is out of range, use an unprivileged port between %d and 65535", port, lowestHostPort)
	}
	switch port {
	case caddyPort:
		return 0, fmt.Errorf("\"Port\" %d is reserved for the Podme caddy proxy", caddyPort)
	case caddyTLSPort:
		return 0, fmt.Errorf("\"Port\" %d is reserved for the Podme caddy HTTPS listener", caddyTLSPort)
	case webUIPort:
		return 0, fmt.Errorf("\"Port\" %d is reserved for the Podme web UI", webUIPort)
	}
	return port, nil
}
func AppPort(app string) (int, error) {
	storeDir, err := GetStoreDir()
	if err != nil {
		return 0, err
	}
	raw := ReadAppMeta(filepath.Join(storeDir, app)).Port
	port, err := parseAppPort(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", app, err)
	}
	return port, nil
}
func composeHostPorts(compose string) []int {
	ports := make([]int, 0)
	inPorts := false
	for line := range strings.SplitSeq(compose, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if inPorts {
			entry, ok := strings.CutPrefix(trimmed, "- ")
			if !ok {
				inPorts = false
				continue
			}
			if port, ok := hostPortOf(entry); ok {
				ports = append(ports, port)
			}
			continue
		}
		if trimmed == "ports:" {
			inPorts = true
		}
	}
	return ports
}
func hostPortOf(entry string) (int, bool) {
	value := scalarValue(entry)
	if value == "" {
		return 0, false
	}
	proto := ""
	if idx := strings.LastIndex(value, "/"); idx >= 0 {
		proto = value[idx+1:]
		value = value[:idx]
	}
	fields := strings.Split(value, ":")
	if len(fields) < 2 {
		return 0, false
	}
	host := fields[len(fields)-2]
	if host == "" {
		return 0, false
	}
	port, err := strconv.Atoi(host)
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	if proto != "" && !strings.EqualFold(proto, "tcp") {
		return 0, false
	}
	return port, true
}
func warnPortDrift(app string, port int, compose string) {
	published := composeHostPorts(compose)
	if len(published) == 0 {
		if composeUsesHostNetwork(compose) {
			slog.Debug("app joins the host network, so the proxy reaches it on its declared port without a published port",
				slog.String("app", app), slog.Int("port", port))
			return
		}
		slog.Warn("app publishes no ports, verify it listens on its declared port",
			slog.String("app", app), slog.Int("port", port))
		return
	}
	if slices.Contains(published, port) {
		return
	}
	slog.Warn("declared port is not published by the compose file",
		slog.String("app", app),
		slog.Int("declared_port", port),
		slog.Any("published_ports", published))
}
