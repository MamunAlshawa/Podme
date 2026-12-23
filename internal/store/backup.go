package store

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	maxEntrySize        = 100 << 30
	maxConfigEntrySize  = 8 << 20
	maxConfigArchiveLen = 16 << 20
	volumeNameRegex     = `^podme-[a-zA-Z0-9_-]+$`

	// configEntry carries config.json, apps/*.json and the list of apps that
	// were installed. Its name deliberately fails the volume pattern, so a
	// Podme too old for config backups refuses the archive before touching a
	// volume instead of importing it as data.
	configEntry = "config.tar"
	// installedList names the member of configEntry that lists the apps.
	installedList = "installed.txt"
)

var (
	validVolumeName      = regexp.MustCompile(volumeNameRegex)
	internalSecretFormat = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// BackupResult reports what a backup touched. Volumes holds volume names,
// Apps the apps that were installed when an archive was made (import only),
// and Stopped the apps stopped for a consistent snapshot and still stopped.
type BackupResult struct {
	Volumes []string
	Apps    []string
	Stopped []string
}

func DefaultBackupPath() string {
	homeDir, _ := os.UserHomeDir()
	return filepath.Join(homeDir, "Podme", "backup", "podme.tar.zst")
}

func stopAllApps(ctx context.Context) ([]string, error) {
	installedApps, err := InstalledAppNames()
	if err != nil {
		return nil, fmt.Errorf("failed to get installed apps for backup stop: %w", err)
	}
	names := make([]string, 0, len(installedApps))
	for appName := range installedApps {
		names = append(names, appName)
	}
	slices.Sort(names)
	stopped := make([]string, 0, len(names))
	for _, appName := range names {
		status, err := AppStatus(ctx, appName)
		if err != nil {
			return stopped, fmt.Errorf("failed to check status of %s: %w", appName, err)
		}
		if status.ActiveState == "inactive" {
			slog.Debug("app already stopped, skipping stop for backup", slog.String("app", appName))
			continue
		}
		if err := StopApp(ctx, appName); err != nil {
			return stopped, fmt.Errorf("failed to stop %s for backup: %w", appName, err)
		}
		stopped = append(stopped, appName)
		slog.Debug("stopped app for backup", slog.String("app", appName))
	}
	return stopped, nil
}

// BackupExport stops every app for a consistent snapshot and writes all Podme
// volumes, together with the saved configuration, to dest. The apps are left
// stopped.
func BackupExport(ctx context.Context, dest string) (BackupResult, error) {
	var result BackupResult
	unlock, err := lockStore()
	if err != nil {
		return result, err
	}
	defer unlock()

	if dest == "" {
		dest = DefaultBackupPath()
	}

	if err := os.MkdirAll(filepath.Dir(dest), dirPerm); err != nil {
		return result, fmt.Errorf("failed to create backup directory: %w", err)
	}

	// Stage the tar files beside the destination, so they use the same
	// filesystem and not a possibly small /tmp tmpfs.
	tmpDir, err := os.MkdirTemp(filepath.Dir(dest), ".podme-backup-")
	if err != nil {
		return result, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	volumes, err := listVolumes(ctx, volumePrefix)
	if err != nil {
		return result, err
	}
	if len(volumes) == 0 {
		slog.Debug("no podme volumes found to backup")
		return result, nil
	}

	// Written before anything is stopped, so a failure here leaves the apps
	// running.
	installed, err := installedAppList()
	if err != nil {
		return result, err
	}
	if err := writeConfigArchive(filepath.Join(tmpDir, configEntry), installed); err != nil {
		return result, fmt.Errorf("saving the configuration: %w", err)
	}

	result.Stopped, err = stopAllApps(ctx)
	if err != nil {
		return result, err
	}

	slog.Debug("starting backup", slog.Int("volumes", len(volumes)))

	var exported []string
	var failed []string
	for _, volume := range volumes {
		tmpPath := filepath.Join(tmpDir, volume+".tar")
		f, err := os.Create(tmpPath)
		if err != nil {
			slog.Error("failed to create tmp file", slog.String("volume", volume), slog.Any("error", err))
			failed = append(failed, volume)
			continue
		}
		// stderr stays out of the tar: sharing the file with podman would
		// interleave any warning into the archive at the same offset.
		stderr := &limitedBuffer{limit: 1 << 20}
		runErr := runTo(ctx, 5*time.Minute, f, stderr, "podman", "volume", "export", volume)
		_ = f.Close()
		if runErr != nil {
			_ = os.Remove(tmpPath)
			if text := strings.TrimSpace(stderr.String()); text != "" {
				runErr = fmt.Errorf("%w: %s", runErr, text)
			}
			slog.Error("failed to export volume", slog.String("volume", volume), slog.Any("error", runErr))
			failed = append(failed, volume)
			continue
		}
		if text := strings.TrimSpace(stderr.String()); text != "" {
			slog.Debug("podman volume export warning", slog.String("volume", volume), slog.String("stderr", text))
		}
		exported = append(exported, volume)
		slog.Info("volume exported", slog.String("volume", volume))
	}

	if len(failed) > 0 {
		return result, fmt.Errorf("failed to export %d of %d volumes: %v", len(failed), len(volumes), failed)
	}

	entries := make([]string, 0, len(exported)+1)
	for _, volume := range exported {
		entries = append(entries, volume+".tar")
	}
	tmpArchive, err := os.CreateTemp(filepath.Dir(dest), ".podme-backup-*.tmp")
	if err != nil {
		return result, fmt.Errorf("failed to create backup archive: %w", err)
	}
	tmpArchiveName := tmpArchive.Name()
	keepArchive := false
	defer func() {
		if !keepArchive {
			_ = os.Remove(tmpArchiveName)
		}
	}()
	if err := packZstd(ctx, tmpArchive, tmpDir, append([]string{configEntry}, entries...)); err != nil {
		_ = tmpArchive.Close()
		return result, err
	}
	if err := tmpArchive.Close(); err != nil {
		return result, fmt.Errorf("failed to close backup archive: %w", err)
	}
	if err := os.Rename(tmpArchiveName, dest); err != nil {
		return result, fmt.Errorf("failed to finalize archive: %w", err)
	}
	keepArchive = true

	result.Volumes = exported
	result.Apps = installed
	slog.Debug("backup complete", slog.Int("volumes", len(exported)), slog.String("path", dest))
	return result, nil
}

// BackupImport stops every app and restores volumes and the saved
// configuration from an archive made by BackupExport. The apps are left
// stopped; their units are not part of a backup, so they are reinstalled.
func BackupImport(ctx context.Context, src string) (BackupResult, error) {
	var result BackupResult
	unlock, err := lockStore()
	if err != nil {
		return result, err
	}
	defer unlock()

	f, err := os.Open(src)
	if err != nil {
		return result, err
	}
	defer func() { _ = f.Close() }()

	result.Stopped, err = stopAllApps(ctx)
	if err != nil {
		return result, err
	}
	volumes, apps, err := importFromArchive(ctx, f)
	if err != nil {
		return result, err
	}
	if len(volumes) == 0 {
		return result, errors.New("archive contains no podme volume entries")
	}
	result.Volumes = volumes
	result.Apps = apps
	return result, nil
}

// installedAppList returns the installed app names, sorted.
func installedAppList() ([]string, error) {
	installed, err := InstalledAppNames()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(installed))
	for name := range installed {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// writeConfigArchive stores config.json and apps/*.json with the installed-app
// list in one inner tar. auth.json is left out on purpose: a restored host
// keeps the password it was set up with. The Caddy files are regenerated by
// setup, and the lock file is runtime state.
func writeConfigArchive(path string, installed []string) error {
	root, err := configRoot()
	if err != nil {
		return err
	}
	members := []string{configFileName}
	for _, app := range installed {
		members = append(members, filepath.Join("apps", app+".json"))
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, member := range members {
		data, err := os.ReadFile(filepath.Join(root, member))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := writeTarMember(tw, member, data); err != nil {
			return err
		}
	}
	if err := writeTarMember(tw, installedList, []byte(strings.Join(installed, "\n")+"\n")); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), filePerm)
}

func writeTarMember(tw *tar.Writer, name string, data []byte) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: int64(filePerm), Size: int64(len(data))}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// restoreConfigArchive validates and writes config.json and apps/*.json back,
// returning the apps that were installed when the archive was made. Members it
// does not know are ignored, so an archive from a newer Podme still restores.
// Nothing is written until every known member has validated.
func restoreConfigArchive(r io.Reader) ([]string, error) {
	type pendingWrite struct {
		path func() (string, error)
		data []byte
	}
	var apps []string
	var pending []pendingWrite
	total := 0
	readMember := func(hdr *tar.Header, tr io.Reader) ([]byte, error) {
		if hdr.Size > maxConfigEntrySize {
			return nil, fmt.Errorf("%s exceeds max size", hdr.Name)
		}
		if total+int(hdr.Size) > maxConfigArchiveLen {
			return nil, fmt.Errorf("saved configuration exceeds max size")
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", hdr.Name, err)
		}
		total += len(data)
		return data, nil
	}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the saved configuration: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		switch {
		case hdr.Name == installedList:
			data, err := readMember(hdr, tr)
			if err != nil {
				return nil, err
			}
			for line := range strings.SplitSeq(string(data), "\n") {
				if name := strings.TrimSpace(line); validateAppName(name) == nil {
					apps = append(apps, name)
				}
			}
		case hdr.Name == configFileName:
			data, err := readMember(hdr, tr)
			if err != nil {
				return nil, err
			}
			data, err = validateRestoredConfig(data)
			if err != nil {
				return nil, fmt.Errorf("restoring %s: %w", hdr.Name, err)
			}
			pending = append(pending, pendingWrite{path: configPath, data: data})
		case strings.HasPrefix(hdr.Name, "apps/") && strings.HasSuffix(hdr.Name, ".json"):
			app := strings.TrimSuffix(strings.TrimPrefix(hdr.Name, "apps/"), ".json")
			if err := validateAppName(app); err != nil {
				return nil, fmt.Errorf("restoring %s: %w", hdr.Name, err)
			}
			data, err := readMember(hdr, tr)
			if err != nil {
				return nil, err
			}
			data, err = validateRestoredAppConfig(app, data)
			if err != nil {
				return nil, fmt.Errorf("restoring %s: %w", hdr.Name, err)
			}
			pending = append(pending, pendingWrite{
				path: func() (string, error) { return appConfigPath(app) },
				data: data,
			})
		}
	}
	for _, item := range pending {
		if err := writeConfigMember(item.path, item.data); err != nil {
			return nil, fmt.Errorf("restoring configuration: %w", err)
		}
	}
	return apps, nil
}

func validateRestoredConfig(data []byte) ([]byte, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("saved config is not valid JSON: %w", err)
	}
	if cfg.Domain != "" {
		if err := validateDomain(cfg.Domain); err != nil {
			return nil, err
		}
	}
	if cfg.Bind != "" {
		if err := validateBind(cfg.Bind); err != nil {
			return nil, err
		}
	}
	if cfg.Scheme != "" && cfg.Scheme != "http" && cfg.Scheme != "https" {
		return nil, fmt.Errorf("scheme %q is not http or https", cfg.Scheme)
	}
	switch cfg.TLS {
	case "", TLSInternal, TLSAcme, "off":
	default:
		return nil, fmt.Errorf("tls mode %q is not acme or internal", cfg.TLS)
	}
	if cfg.Email != "" {
		email, err := validateEmail(cfg.Email)
		if err != nil {
			return nil, err
		}
		cfg.Email = email
	}
	if cfg.Timezone != "" {
		timezone, err := validateTimezone(cfg.Timezone)
		if err != nil {
			return nil, err
		}
		cfg.Timezone = timezone
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return out, nil
}

func validateRestoredAppConfig(app string, data []byte) ([]byte, error) {
	var cfg appConfigFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("saved config for %s is not valid JSON: %w", app, err)
	}
	for key, value := range cfg.Env {
		if !envKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("env key %q is not valid", key)
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("env %s contains a newline or NUL", key)
		}
		if strings.HasPrefix(key, internalEnvPrefix) && !internalSecretFormat.MatchString(value) {
			return nil, fmt.Errorf("internal env %s has an invalid value", key)
		}
	}
	seenTargets := make(map[string]bool, len(cfg.Mounts))
	for i := range cfg.Mounts {
		m := &cfg.Mounts[i]
		if m.Source == "" || !filepath.IsAbs(m.Source) {
			return nil, fmt.Errorf("mount source %q must be an absolute path", m.Source)
		}
		if m.Target == "" || !filepath.IsAbs(m.Target) || m.Target == "/" {
			return nil, fmt.Errorf("mount target %q must be an absolute path other than /", m.Target)
		}
		if strings.ContainsAny(m.Source+m.Target, "\r\n\x00") {
			return nil, fmt.Errorf("mount paths cannot contain newlines or NUL")
		}
		if seenTargets[m.Target] {
			return nil, fmt.Errorf("mount target %s is mounted twice", m.Target)
		}
		seenTargets[m.Target] = true
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return out, nil
}

func writeConfigMember(path func() (string, error), data []byte) error {
	target, err := path()
	if err != nil {
		return err
	}
	return writeFileAtomic(target, data, filePerm)
}

func importFromArchive(ctx context.Context, r io.Reader) ([]string, []string, error) {
	cmd := exec.CommandContext(ctx, "zstd", "--decompress", "-c", "-")
	cmd.Stdin = r

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("zstd stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("starting zstd: %w", err)
	}

	fail := func(err error) ([]string, []string, error) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, err
	}

	tr := tar.NewReader(stdout)
	var imported, apps []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(fmt.Errorf("reading tar: %w", err))
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if hdr.Size > maxEntrySize {
			return fail(fmt.Errorf("entry %s exceeds max size", hdr.Name))
		}
		name := filepath.Base(hdr.Name)
		if name != hdr.Name {
			return fail(fmt.Errorf("invalid archive entry: path traversal not allowed"))
		}
		if name == configEntry {
			if apps, err = restoreConfigArchive(tr); err != nil {
				return fail(err)
			}
			continue
		}
		if !strings.HasSuffix(name, ".tar") {
			continue
		}
		volumeName := strings.TrimSuffix(name, ".tar")
		if !validVolumeName.MatchString(volumeName) {
			return fail(fmt.Errorf("invalid volume name in archive: %s", volumeName))
		}
		if err := restoreVolume(ctx, volumeName, tr); err != nil {
			return fail(err)
		}
		imported = append(imported, volumeName)
	}
	if err := cmd.Wait(); err != nil {
		return nil, nil, fmt.Errorf("zstd decompression: %w", err)
	}
	return imported, apps, nil
}

func restoreVolume(ctx context.Context, volumeName string, data io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	if err := run(ctx, 30*time.Second, "podman", "volume", "exists", volumeName); err != nil {
		slog.Debug("volume does not exist, creating", slog.String("volume", volumeName))
		if err := run(ctx, 5*time.Minute, "podman", "volume", "create", volumeName); err != nil {
			return fmt.Errorf("create volume %s: %w", volumeName, err)
		}
	} else {
		// Import merges into existing files. Clear an idle volume first so a
		// restore matches the archive instead of keeping stale data.
		inUse, err := runOut(ctx, 30*time.Second, "podman", "ps", "--quiet", "--filter", "volume="+volumeName)
		if err != nil {
			return fmt.Errorf("checking whether volume %s is in use: %w", volumeName, err)
		}
		if strings.TrimSpace(string(inUse)) != "" {
			// shortcut: an in-use volume (such as the running proxy's) keeps
			// old files on restore; upgrade if live volumes must be snapshotted.
			slog.Warn("not clearing an in-use volume before import", slog.String("volume", volumeName))
		} else {
			out, err := runOut(ctx, 30*time.Second, "podman", "volume", "inspect", volumeName, "--format", "{{.Mountpoint}}")
			if err != nil {
				return fmt.Errorf("inspecting volume %s: %w", volumeName, err)
			}
			mountpoint := strings.TrimSpace(string(out))
			if mountpoint == "" || !filepath.IsAbs(mountpoint) {
				return fmt.Errorf("volume %s has an invalid mountpoint", volumeName)
			}
			if err := run(ctx, 5*time.Minute, "podman", "unshare", "rm", "-rf", "--", mountpoint); err != nil {
				return fmt.Errorf("clearing volume %s: %w", volumeName, err)
			}
			// An empty archive does not recreate the volume directory, so put
			// the _data directory back before importing.
			if err := run(ctx, 30*time.Second, "podman", "unshare", "mkdir", "-p", "--", mountpoint); err != nil {
				return fmt.Errorf("recreating volume directory %s: %w", volumeName, err)
			}
		}
	}

	importCmd := exec.CommandContext(ctx, "podman", "volume", "import", volumeName, "-")
	importCmd.Stdin = data
	if err := importCmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("import volume %s: timed out", volumeName)
		}
		return fmt.Errorf("import volume %s: %w", volumeName, err)
	}
	slog.Debug("volume restored", slog.String("volume", volumeName))
	return nil
}

// packZstd tars the entries in tmpDir, in the given order, into an already
// opened private archive file. The file is created with mode 0600 by the
// caller, so secrets never sit in a world-readable temporary path.
func packZstd(ctx context.Context, out *os.File, tmpDir string, entries []string) error {
	pr, pw := io.Pipe()

	cmd := exec.CommandContext(ctx, "zstd", "--compress", "-10", "-")
	cmd.Stdin = pr
	cmd.Stdout = out
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return fmt.Errorf("starting zstd: %w", err)
	}

	tw := tar.NewWriter(pw)
	var tarErr error
	for _, name := range entries {
		mode := int64(0o644)
		if name == configEntry {
			mode = int64(filePerm)
		}
		if tarErr = addToTar(tw, filepath.Join(tmpDir, name), name, mode); tarErr != nil {
			break
		}
	}
	if tarErr == nil {
		tarErr = tw.Close()
	}
	_ = pw.CloseWithError(tarErr)

	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("zstd compression: %w", err)
	}
	if tarErr != nil {
		return tarErr
	}
	if err := out.Chmod(filePerm); err != nil {
		return fmt.Errorf("restricting backup archive permissions: %w", err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("flushing backup archive: %w", err)
	}
	return nil
}

func addToTar(tw *tar.Writer, srcPath, nameInArchive string, mode int64) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:    nameInArchive,
		Mode:    mode,
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
