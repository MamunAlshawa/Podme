package storegen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MamunAlshawa/PodmeCli/internal/ports"
	inputcheck "github.com/MamunAlshawa/PodmeCli/internal/validate"
)

const (
	catalogURL = "https://api.linuxserver.io/api/v1/images"
	rawBase    = "https://raw.githubusercontent.com/linuxserver/docker-"
	firstPort  = 9300
)

var (
	webPortDesc = regexp.MustCompile(`(?i)web|http|ui|gui|interface|console|dashboard|portal|admin|browser`)
	webPorts    = []string{"80", "443", "3000", "5000", "8000", "8080", "8081", "8096", "9000"}
	portEntry   = regexp.MustCompile(`external_port:\s*"([0-9]+)"[^\n]*internal_port:\s*"([0-9]+)(?:/udp)?"[^\n]*port_desc:\s*"([^"]*)"`)
)

type catalogueApp struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	ProjectURL  string `json:"project_url"`
	ProjectLogo string `json:"project_logo"`
	Description string `json:"description"`
	Stable      bool   `json:"stable"`
	Deprecated  bool   `json:"deprecated"`
}

type catalogue struct {
	Data struct {
		Repositories struct {
			Linuxserver []catalogueApp `json:"linuxserver"`
		} `json:"repositories"`
	} `json:"data"`
}

func httpGet(rawURL string) ([]byte, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", rawURL, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

const maxIconSize = 2 << 20

// httpGetIcon downloads a store logo from a public HTTPS endpoint only. The
// manifest is untrusted input, so redirects stay on HTTPS and the dialer
// refuses loopback, private, and link-local targets (SSRF protection).
func httpGetIcon(rawURL string) ([]byte, error) {
	if err := inputcheck.CheckText("logo URL", rawURL, 2048); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("logo URL must be a public https URL without credentials")
	}
	transport := &http.Transport{
		Proxy:               nil,
		TLSHandshakeTimeout: 15 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			dialer := &net.Dialer{Timeout: 15 * time.Second}
			var lastErr error
			for _, candidate := range ips {
				ip := candidate.IP
				if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
					ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
					lastErr = fmt.Errorf("logo host %q resolves to a non-public address", host)
					continue
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("logo host %q has no addresses", host)
			}
			return nil, lastErr
		},
	}
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many logo redirects")
			}
			if req.URL.Scheme != "https" || req.URL.Host == "" {
				return fmt.Errorf("logo redirect must stay on https")
			}
			return inputcheck.CheckText("logo redirect URL", req.URL.String(), 2048)
		},
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", rawURL, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIconSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxIconSize {
		return nil, fmt.Errorf("logo is larger than %d bytes", maxIconSize)
	}
	return data, nil
}

// NormalizeImage turns any accepted spelling into the store id and the image
// name. The id must be a valid app name; images with dots or underscores keep
// their real name and get a hyphenated id.
func NormalizeImage(input string) (id, image string, err error) {
	name := strings.TrimSpace(input)
	for _, prefix := range []string{"lscr.io/", "docker.io/", "ghcr.io/"} {
		name = strings.TrimPrefix(name, prefix)
	}
	name = strings.TrimPrefix(name, "linuxserver/")
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name = name[:i]
	}
	if name == "" {
		return "", "", fmt.Errorf("no image name")
	}
	if !inputcheck.SingleLine(name) || strings.Contains(name, "..") || strings.ContainsAny(name, "\\") {
		return "", "", fmt.Errorf("%q is not a usable image name", input)
	}
	id = strings.NewReplacer(".", "-", "_", "-").Replace(strings.ToLower(name))
	id = strings.Trim(id, "-")
	if !appName.MatchString(id) {
		return "", "", fmt.Errorf("%q is not a usable app name", input)
	}
	return id, name, nil
}

// AddImage converts one image into a store app. It appends a manifest entry
// when the app is new and regenerates the files either way.
func AddImage(input, storeDir string) error {
	id, image, err := NormalizeImage(input)
	if err != nil {
		return err
	}
	if err := requireCheckout(storeDir); err != nil {
		return err
	}
	manifestPath := filepath.Join(storeDir, ManifestPath)
	m, err := LoadManifest(manifestPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w (point --store at a store checkout)", manifestPath, err)
	}

	for _, a := range m.Apps {
		if a.Name != id {
			continue
		}
		return writeApp(m, a, storeDir, true)
	}

	meta, err := fetchCatalogue(image)
	if err != nil {
		return err
	}
	if !meta.Stable || meta.Deprecated {
		return fmt.Errorf("%s is not a stable upstream image", image)
	}
	containerPort, err := fetchWebPort(image)
	if err != nil {
		return err
	}

	entry := App{
		Tag:           meta.Version,
		Port:          nextFreePort(m),
		ContainerPort: containerPort,
		Website:       meta.ProjectURL,
		Description:   shorten(meta.Description),
		Logo:          meta.ProjectLogo,
	}
	entry.Name = id
	if image != "linuxserver/"+id {
		entry.Image = image
	}

	candidate := m
	candidate.Apps = append(append([]App(nil), m.Apps...), entry)
	if err := validate(candidate); err != nil {
		return err
	}
	if err := appendEntry(manifestPath, entry); err != nil {
		return err
	}
	fmt.Printf("added %s to %s on port %d\n", id, ManifestPath, entry.Port)
	return writeApp(candidate, entry, storeDir, true)
}

func writeApp(m Manifest, a App, storeDir string, icons bool) error {
	for rel, content := range Render(m, a, storeDir) {
		path := filepath.Join(storeDir, a.Name, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return err
		}
	}
	if icons && a.Logo != "" {
		if err := fetchIcon(a.Logo, filepath.Join(storeDir, a.Name, "icon.png")); err != nil {
			fmt.Fprintf(os.Stderr, "store gen: %s: skipping logo: %v\n", a.Name, err)
		}
	}
	fmt.Printf("wrote %s/\n", a.Name)
	return nil
}

func fetchCatalogue(image string) (catalogueApp, error) {
	body, err := httpGet(catalogURL)
	if err != nil {
		return catalogueApp{}, fmt.Errorf("reading the catalogue: %w", err)
	}
	var c catalogue
	if err := json.Unmarshal(body, &c); err != nil {
		return catalogueApp{}, fmt.Errorf("parsing the catalogue: %w", err)
	}
	for _, a := range c.Data.Repositories.Linuxserver {
		if a.Name == image {
			return a, nil
		}
	}
	return catalogueApp{}, fmt.Errorf("%s is not in the linuxserver.io catalogue", image)
}

// fetchWebPort picks the container port of the web UI from readme-vars.yml.
func fetchWebPort(image string) (int, error) {
	body, err := httpGet(rawBase + image + "/master/readme-vars.yml")
	if err != nil {
		return 0, fmt.Errorf("reading upstream metadata: %w", err)
	}
	matches := portEntry.FindAllStringSubmatch(string(body), -1)
	if len(matches) == 0 {
		return 0, fmt.Errorf("%s publishes no port; add a web UI port to the manifest by hand", image)
	}

	index := -1
	for i, match := range matches {
		if webPortDesc.MatchString(match[3]) {
			index = i
			break
		}
	}
	if index < 0 {
		// The descriptor is sometimes generic ("map the container's port"), so
		// fall back to a standard web port inside the container even when the
		// documented host example port differs.
		for i, match := range matches {
			if slices.Contains(webPorts, match[2]) {
				index = i
				break
			}
		}
	}
	if index < 0 {
		return 0, fmt.Errorf("%s has no obvious web UI port; add one to the manifest by hand", image)
	}

	var port int
	if _, err := fmt.Sscanf(matches[index][2], "%d", &port); err != nil {
		return 0, fmt.Errorf("%s: unreadable port %q", image, matches[index][2])
	}
	return port, nil
}

func nextFreePort(m Manifest) int {
	used := map[int]bool{}
	for _, a := range m.Apps {
		used[a.Port] = true
	}
	port := firstPort
	for used[port] || ports.Reserved(port) {
		port++
	}
	return port
}

func shorten(text string) string {
	text = strings.ReplaceAll(strings.Join(strings.Fields(text), " "), `"`, "'")
	if text == "" {
		return ""
	}
	for _, sep := range []string{". ", "! ", "? "} {
		if i := strings.Index(text, sep); i >= 0 && i < 120 {
			text = text[:i+1]
			break
		}
	}
	if len(text) > 120 {
		text = text[:117]
		text = text[:strings.LastIndex(text, " ")] + "…"
	}
	return text
}

func appendEntry(manifestPath string, a App) error {
	var b strings.Builder
	fmt.Fprintf(&b, "  - name: %s\n", a.Name)
	if a.Image != "" {
		fmt.Fprintf(&b, "    image: %s\n", a.Image)
	}
	fmt.Fprintf(&b, "    tag: %s\n", a.Tag)
	fmt.Fprintf(&b, "    port: %d\n", a.Port)
	fmt.Fprintf(&b, "    containerPort: %d\n", a.ContainerPort)
	if a.Website != "" {
		fmt.Fprintf(&b, "    website: %q\n", a.Website)
	}
	if a.Description != "" {
		fmt.Fprintf(&b, "    description: %q\n", a.Description)
	}
	if a.Logo != "" {
		fmt.Fprintf(&b, "    logo: %s\n", a.Logo)
	}

	current, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	text := strings.TrimRight(string(current), "\n") + "\n" + b.String()
	return os.WriteFile(manifestPath, []byte(text), 0o644)
}
