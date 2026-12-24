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

	"github.com/MamunAlshawa/PodmeCli/internal/dbservice"
	"github.com/MamunAlshawa/PodmeCli/internal/envtoken"
	"github.com/MamunAlshawa/PodmeCli/internal/validate"
)

const (
	maxEntrySize         = 100 << 30
	maxConfigEntrySize   = 8 << 20
	maxConfigArchiveLen  = 16 << 20
	maxConfigTarSize     = 20 << 20
	maxArchiveEntries    = 4096
	maxImportVolumes     = 1024
	maxTotalExpandedSize = 256 << 30
	maxVolumeTarEntries  = 2_000_000
	maxTrailingBytes     = 1 << 20
	volumeNameRegex      = `^podme-[a-zA-Z0-9_-]+$`

	// configEntry carries config.json, apps/*.json and the list of apps that
	// were installed. Its name deliberately fails the volume pattern, so a
	// Podme too old for config backups refuses the archive before touching a
	// volume instead of importing it as data.
	configEntry = "config.tar"
	// installedList names the member of configEntry that lists the apps.
	installedList = "installed.txt"
)

var (
	validVolumeName     = regexp.MustCompile(volumeNameRegex)
	internalMeiliKey    = regexp.MustCompile(`^[A-Za-z0-9_-]{16,512}$`)
	internalResetMarker = "1"
)

// BackupResult reports what a backup touched. Volumes holds volume names,
// Apps the apps that were installed when an archive was made (import only),
// Stopped the apps stopped for a consistent snapshot and still stopped, and
// Leftovers any old volumes retained by an interrupted import.
type BackupResult struct {
	Volumes   []string
	Apps      []string
	Stopped   []string
	Leftovers []RollbackLeftover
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
		if err := stopApp(ctx, appName); err != nil {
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

	if leftovers, err := FindRollbackLeftovers(ctx); err == nil {
		result.Leftovers = leftovers
	} else {
		slog.Warn("checking for leftover rollback volumes", slog.Any("error", err))
	}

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
	volumes = slices.DeleteFunc(volumes, isInternalImportVolume)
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

func validateRestoredAppConfig(app string, meta AppMeta, data []byte) ([]byte, error) {
	var cfg appConfigFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("saved config for %s is not valid JSON: %w", app, err)
	}
	fields := envFieldMap(meta)
	for key, value := range cfg.Env {
		if !envKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("env key %q is not valid", key)
		}
		if err := validateRestoredEnvValue(app, meta, fields, key, value); err != nil {
			return nil, err
		}
	}

	declByTarget := map[string]MountDecl{}
	for _, d := range meta.Mounts {
		declByTarget[d.Target] = d
	}
	if len(cfg.Mounts) > 0 && len(meta.Mounts) == 0 {
		return nil, fmt.Errorf("%s does not declare any host folders", app)
	}
	seenTargets := make(map[string]bool, len(cfg.Mounts))
	for i := range cfg.Mounts {
		m := &cfg.Mounts[i]
		if filepath.Clean(m.Source) != m.Source || filepath.Clean(m.Target) != m.Target {
			return nil, fmt.Errorf("mount paths must be clean")
		}
		if err := checkMountPaths(*m); err != nil {
			return nil, fmt.Errorf("mount %d: %w", i, err)
		}
		decl, ok := declByTarget[m.Target]
		if !ok {
			return nil, fmt.Errorf("mount target %s is not declared by %s", m.Target, app)
		}
		if decl.ReadOnly {
			m.ReadOnly = true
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

// validateRestoredEnvValue keeps a restored app config inside the manifest's
// policy. Editable plain fields and custom env are user input; generated
// secrets must match their generator format; stack values are re-resolved on
// reinstall; plain managed and derived (domain/url) overrides are rejected.
func validateRestoredEnvValue(app string, meta AppMeta, fields map[string]EnvFieldDecl, key, value string) error {
	if strings.HasPrefix(key, internalEnvPrefix) {
		return validateRestoredInternalEnv(app, meta, key, value)
	}
	if err := validate.EnvValue(value); err != nil {
		return fmt.Errorf("env %s: %w", key, err)
	}
	if _, ok := fields[key]; ok {
		return nil
	}
	if meta.CustomEnv {
		if _, managed := meta.Env[key]; !managed {
			return nil
		}
	}
	raw, ok := meta.Env[key]
	if !ok {
		return fmt.Errorf("env %s is not declared by %s", key, app)
	}
	token, err := envtoken.Parse(raw)
	if err != nil {
		return fmt.Errorf("env %s: %w", key, err)
	}
	switch token.Kind {
	case envtoken.Plain:
		return fmt.Errorf("env %s is managed by %s and cannot be restored as an override", key, app)
	case envtoken.Domain, envtoken.URL:
		return fmt.Errorf("env %s is derived from Podme configuration and cannot be restored", key)
	case envtoken.Generate:
		if !envtoken.ValidGenerated(token.Generator, value) {
			return fmt.Errorf("env %s has an invalid generated secret format", key)
		}
		return nil
	case envtoken.Stack:
		// Stack values are re-resolved from hidden credentials on reinstall.
		return nil
	default:
		return fmt.Errorf("env %s has an unsupported token", key)
	}
}

func validateRestoredInternalEnv(app string, meta AppMeta, key, value string) error {
	serviceFor := map[string]string{
		"__mariadb_password":  dbservice.MariaDB,
		"__mongo_password":    dbservice.Mongo,
		"__postgres_password": dbservice.Postgres,
		"__valkey_password":   dbservice.Valkey,
		"__valkey_db":         dbservice.Valkey,
		"__valkey_db2":        dbservice.Valkey,
		"__valkey_db_reset":   dbservice.Valkey,
		"__valkey_db2_reset":  dbservice.Valkey,
		"__meilisearch_key":   dbservice.Meilisearch,
	}
	service, known := serviceFor[key]
	if !known {
		return fmt.Errorf("internal env %s is not recognized", key)
	}
	if !slices.Contains(meta.Requires, service) {
		return fmt.Errorf("internal env %s is not valid for %s", key, app)
	}
	switch key {
	case "__valkey_db", "__valkey_db2":
		if _, err := parseValkeyDatabase(app, key, value); err != nil {
			return err
		}
		return nil
	case "__valkey_db_reset", "__valkey_db2_reset":
		if value != internalResetMarker {
			return fmt.Errorf("internal env %s has an invalid value", key)
		}
		return nil
	case "__meilisearch_key":
		if !internalMeiliKey.MatchString(value) {
			return fmt.Errorf("internal env %s has an invalid value", key)
		}
		return nil
	default:
		if !envtoken.ValidGenerated("password", value) {
			return fmt.Errorf("internal env %s has an invalid value", key)
		}
		return nil
	}
}

// packZstd tars the entries in tmpDir, in the given order, into an already
// opened private archive file. The tar writer runs in a goroutine so a zstd
// process that exits early cannot deadlock the export waiting on a full pipe.
func packZstd(ctx context.Context, out *os.File, tmpDir string, entries []string) error {
	pr, pw := io.Pipe()
	defer func() { _ = pr.Close() }()

	cmd := exec.CommandContext(ctx, "zstd", "--compress", "-10", "-")
	cmd.Stdin = pr
	cmd.Stdout = out
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return fmt.Errorf("starting zstd: %w", err)
	}

	tarDone := make(chan error, 1)
	go func() {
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
		tarDone <- tarErr
	}()

	waitErr := cmd.Wait()
	if waitErr != nil {
		// Unblock a writer stuck on the pipe because zstd exited early.
		_ = pr.CloseWithError(waitErr)
		if tarErr := <-tarDone; tarErr != nil {
			return fmt.Errorf("zstd compression: %w (tar: %v)", waitErr, tarErr)
		}
		return fmt.Errorf("zstd compression: %w", waitErr)
	}
	// Even a zero exit can happen before all stdin was consumed in unusual
	// failure modes; close the read end so a blocked tar writer always wakes.
	_ = pr.CloseWithError(io.ErrClosedPipe)
	if tarErr := <-tarDone; tarErr != nil {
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
