package store

import (
	"fmt"
	"path/filepath"
	"strings"
)

// proxySite renders one site block. Caddy terminates TLS on every site, so the
// address is always the bare host and Caddy adds the http-to-https redirect.
func proxySite(comment, host, bind, upstream, mode, extraHeaders, proxyExtra string) string {
	var b strings.Builder
	b.WriteString(comment)
	b.WriteString(host + " {\n")
	b.WriteString("\tbind " + bind + "\n")
	if mode == TLSInternal {
		b.WriteString("\ttls internal\n")
	}
	b.WriteString("\n\tencode zstd gzip\n\n\theader {\n")
	b.WriteString("\t\t-Server\n\t\t-X-Powered-By\n\t\t-Alt-Svc\n\t\t-Via\n")
	if mode == TLSAcme {
		// A long max-age would strand clients on https after a switch to the
		// local CA. Stay short while Podme is alpha.
		b.WriteString("\t\tStrict-Transport-Security \"max-age=300\"\n")
	}
	b.WriteString(extraHeaders)
	b.WriteString("\t}\n\n\treverse_proxy " + upstream + " {\n")
	b.WriteString(proxyExtra)
	b.WriteString("\t\theader_up Host {host}\n")
	b.WriteString("\t\theader_up X-Podme-Client-IP {remote_host}\n")
	b.WriteString("\t\theader_up X-Real-IP 127.0.0.1\n")
	b.WriteString("\t\theader_up X-Forwarded-For 127.0.0.1\n")
	b.WriteString("\t\theader_up X-Forwarded-Host {host}\n")
	b.WriteString("\t\theader_up -Forwarded\n")
	b.WriteString("\t\theader_up -Via\n")
	b.WriteString("\t}\n}\n")
	return b.String()
}

// caddyUISite publishes the web UI at the bare domain. Apps stay on
// <app>.<domain>, so the UI does not need a subdomain of its own.
func caddyUISite(domain, bind, mode string) string {
	if domain == "" {
		return ""
	}
	proxyExtra := "\t\ttransport http {\n" +
		"\t\t\ttls_trust_pool file " + caddyUICAFile + "\n" +
		"\t\t\ttls_server_name 127.0.0.1\n" +
		"\t\t}\n"
	return proxySite("# Podme web UI, served by 'podmecli serve' over authenticated loopback TLS.\n", domain, bind, "https://"+WebUIAddr, mode, uiHeaders, proxyExtra) + "\n"
}

// caddyGlobalOptions holds the global directives: the unix admin endpoint, and
// the ACME account settings that only acme mode uses.
func caddyGlobalOptions(mode, email string, staging bool) string {
	options := "\tadmin unix//" + caddyAdminSocket + "\n"
	if mode != TLSAcme {
		return options
	}
	if email != "" {
		options += "\temail " + email + "\n"
	}
	if staging {
		options += "\tacme_ca " + acmeStagingCA + "\n"
	}
	return options
}
func caddySite(app, domain string, port int, bind, mode string) string {
	comment := fmt.Sprintf("# Managed by podmecli for the %q app. Do not edit; run 'podmecli install/uninstall %s'.\n", app, app)
	return proxySite(comment, app+"."+domain, bind, fmt.Sprintf("127.0.0.1:%d", port), mode, "", "")
}
func getCaddyDir() (string, error) {
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "caddy"), nil
}
func caddySitePath(app string) (string, error) {
	if err := validateAppName(app); err != nil {
		return "", err
	}
	return configPathFor("caddy", "conf.d", app+".caddy")
}
func validateSiteHost(app, domain string) error {
	if !dnsLabelPattern.MatchString(app) {
		return fmt.Errorf("app name %q is not a valid host label", app)
	}
	return validateDomain(domain)
}
func validateDomain(domain string) error {
	if domain == "" {
		return fmt.Errorf("domain is empty")
	}
	for label := range strings.SplitSeq(domain, ".") {
		if !dnsLabelPattern.MatchString(label) {
			return fmt.Errorf("domain %q contains an invalid label %q", domain, label)
		}
	}
	return nil
}
