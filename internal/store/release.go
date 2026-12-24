package store

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
)

const (
	releaseRepo     = "MamunAlshawa/Podme"
	releaseAsset    = "podme-linux-amd64.zip"
	releaseChecksum = releaseAsset + ".sha256"
	releaseAPI      = "https://api.github.com/repos/" + releaseRepo + "/releases/latest"

	maxReleaseJSON    = 2 << 20
	maxReleaseArchive = 64 << 20
	maxReleaseBinary  = 128 << 20
)

// ReleaseInfo is a Podme release on GitHub. Version is the tag without its
// leading v, so it compares against the version stamped into this binary.
type ReleaseInfo struct {
	Version     string
	Tag         string
	URL         string
	ChecksumURL string
}

func validateReleaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("release URL is not https")
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com") {
		return fmt.Errorf("release URL host %q is not trusted", host)
	}
	return nil
}

func releaseClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return validateReleaseURL(req.URL.String())
		},
	}
}

// LatestRelease resolves the newest published release. Releases marked as
// prereleases are ignored by GitHub's "latest" endpoint, so every published
// version must be a normal release even when the tag carries -alpha.
func LatestRelease(ctx context.Context) (ReleaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseAPI, nil)
	if err != nil {
		return ReleaseInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "podmecli/"+Version)

	resp, err := releaseClient().Do(req)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("checking GitHub releases: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, fmt.Errorf("checking GitHub releases: %s", resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseJSON+1))
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("reading the GitHub release: %w", err)
	}
	if len(data) > maxReleaseJSON {
		return ReleaseInfo{}, fmt.Errorf("reading the GitHub release: response is too large")
	}
	var body struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name    string `json:"name"`
			Browser string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return ReleaseInfo{}, fmt.Errorf("reading the GitHub release: %w", err)
	}
	if body.TagName == "" {
		return ReleaseInfo{}, fmt.Errorf("the latest GitHub release has no tag")
	}

	url, checksumURL := "", ""
	for _, asset := range body.Assets {
		switch asset.Name {
		case releaseAsset:
			url = asset.Browser
		case releaseChecksum:
			checksumURL = asset.Browser
		}
	}
	if url == "" {
		return ReleaseInfo{}, fmt.Errorf("release %s has no %s asset", body.TagName, releaseAsset)
	}
	if err := validateReleaseURL(url); err != nil {
		return ReleaseInfo{}, fmt.Errorf("release %s asset: %w", body.TagName, err)
	}
	if checksumURL != "" {
		if err := validateReleaseURL(checksumURL); err != nil {
			return ReleaseInfo{}, fmt.Errorf("release %s checksum: %w", body.TagName, err)
		}
	}

	return ReleaseInfo{
		Version:     strings.TrimPrefix(body.TagName, "v"),
		Tag:         body.TagName,
		URL:         url,
		ChecksumURL: checksumURL,
	}, nil
}

// UpdateAvailable reports the latest release and whether it is newer than this
// binary.
func UpdateAvailable(ctx context.Context) (ReleaseInfo, bool, error) {
	release, err := LatestRelease(ctx)
	if err != nil {
		return ReleaseInfo{}, false, err
	}

	current, err := semver.NewVersion(Version)
	if err != nil {
		// Development build without a stamped version: any release is newer.
		return release, true, nil
	}
	latest, err := semver.NewVersion(release.Version)
	if err != nil {
		return ReleaseInfo{}, false, fmt.Errorf("release tag %q is not a version", release.Tag)
	}
	return release, latest.GreaterThan(current), nil
}

// InstallRelease downloads the release asset and atomically replaces this
// executable. The directory must be writable by the current user, which is why
// the installer puts the binary in ~/.local/bin.
func downloadReleaseAsset(ctx context.Context, url string) ([]byte, error) {
	if err := validateReleaseURL(url); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "podmecli/"+Version)
	resp, err := releaseClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil {
		return nil, err
	}
	if len(data) > 4096 {
		return nil, fmt.Errorf("downloading %s: response is too large", url)
	}
	return data, nil
}

func verifyReleaseChecksum(ctx context.Context, release ReleaseInfo, archivePath string) error {
	if release.ChecksumURL == "" {
		return fmt.Errorf("release %s has no checksum asset; refusing to install an unverified archive", release.Tag)
	}
	data, err := downloadReleaseAsset(ctx, release.ChecksumURL)
	if err != nil {
		return fmt.Errorf("downloading checksum for %s: %w", release.Tag, err)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 || fields[1] != releaseAsset {
		return fmt.Errorf("invalid checksum file for %s", release.Tag)
	}
	decoded, err := hex.DecodeString(fields[0])
	if err != nil || len(decoded) != sha256.Size {
		return fmt.Errorf("invalid checksum for %s", release.Tag)
	}
	want := strings.ToLower(fields[0])
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", release.Tag, got, want)
	}
	return nil
}

func copyExecutable(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".podmecli-backup-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return syncDir(dir)
}

func executablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

func verifyReleaseBinary(ctx context.Context, path, wantVersion string) error {
	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(checkCtx, path, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("checking the downloaded binary: %w", err)
	}
	wantLine := "PodmeCli " + wantVersion
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) == wantLine {
			return nil
		}
	}
	return fmt.Errorf("downloaded binary did not report %q", wantLine)
}

// RollbackRelease restores the executable saved as <exe>.old by
// InstallRelease, syncing the replacement before returning.
func RollbackRelease() error {
	exe, err := executablePath()
	if err != nil {
		return err
	}
	backup := exe + ".old"
	data, err := os.ReadFile(backup)
	if err != nil {
		return fmt.Errorf("reading the previous binary: %w", err)
	}
	next, err := os.CreateTemp(filepath.Dir(exe), ".podmecli-rollback-*")
	if err != nil {
		return fmt.Errorf("restoring %s: %w", exe, err)
	}
	nextName := next.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(nextName)
		}
	}()
	if _, err := next.Write(data); err != nil {
		_ = next.Close()
		return err
	}
	if err := next.Chmod(0o755); err != nil {
		_ = next.Close()
		return err
	}
	if err := next.Sync(); err != nil {
		_ = next.Close()
		return err
	}
	if err := next.Close(); err != nil {
		return err
	}
	if err := os.Rename(nextName, exe); err != nil {
		return fmt.Errorf("restoring %s: %w", exe, err)
	}
	cleanup = false
	if err := syncDir(filepath.Dir(exe)); err != nil {
		return fmt.Errorf("flushing the restored binary: %w", err)
	}
	return nil
}

func InstallRelease(ctx context.Context, release ReleaseInfo) error {
	exe, err := executablePath()
	if err != nil {
		return err
	}

	if err := validateReleaseURL(release.URL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, release.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "podmecli/"+Version)

	resp, err := releaseClient().Do(req)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", release.Tag, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", release.Tag, resp.Status)
	}

	archive, err := os.CreateTemp("", "podme-release-*.zip")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(archive.Name()) }()

	written, err := io.Copy(archive, io.LimitReader(resp.Body, maxReleaseArchive+1))
	if err != nil {
		_ = archive.Close()
		return fmt.Errorf("downloading %s: %w", release.Tag, err)
	}
	if written > maxReleaseArchive {
		_ = archive.Close()
		return fmt.Errorf("downloading %s: archive is too large", release.Tag)
	}
	if err := archive.Close(); err != nil {
		return err
	}

	if err := verifyReleaseChecksum(ctx, release, archive.Name()); err != nil {
		return err
	}

	binary, err := readReleaseBinary(archive.Name())
	if err != nil {
		return err
	}

	next, err := os.CreateTemp(filepath.Dir(exe), ".podmecli-update-*")
	if err != nil {
		return fmt.Errorf("replacing %s: %w (reinstall with install.sh)", exe, err)
	}
	nextName := next.Name()
	defer func() { _ = os.Remove(nextName) }()

	if _, err := next.Write(binary); err != nil {
		_ = next.Close()
		return err
	}
	if err := next.Chmod(0o755); err != nil {
		_ = next.Close()
		return err
	}
	if err := next.Sync(); err != nil {
		_ = next.Close()
		return err
	}
	if err := next.Close(); err != nil {
		return err
	}
	if err := verifyReleaseBinary(ctx, nextName, release.Version); err != nil {
		return err
	}
	backup := exe + ".old"
	if err := copyExecutable(exe, backup); err != nil {
		return fmt.Errorf("saving previous binary to %s: %w", backup, err)
	}
	if err := os.Rename(nextName, exe); err != nil {
		return fmt.Errorf("replacing %s: %w (reinstall with install.sh)", exe, err)
	}
	if err := syncDir(filepath.Dir(exe)); err != nil {
		return fmt.Errorf("flushing the replaced binary: %w", err)
	}
	return nil
}

func readReleaseBinary(archive string) ([]byte, error) {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return nil, fmt.Errorf("reading the release archive: %w", err)
	}
	defer func() { _ = reader.Close() }()

	for _, file := range reader.File {
		if file.FileInfo().IsDir() || filepath.Base(file.Name) != "podmecli" {
			continue
		}
		if file.UncompressedSize64 > maxReleaseBinary {
			return nil, fmt.Errorf("the release binary is too large")
		}
		opened, err := file.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = opened.Close() }()
		data, err := io.ReadAll(io.LimitReader(opened, maxReleaseBinary+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxReleaseBinary {
			return nil, fmt.Errorf("the release binary is too large")
		}
		return data, nil
	}
	return nil, fmt.Errorf("the release archive does not contain a podmecli binary")
}
