package store

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	importVolumePrefix   = "podme-import-"
	importStagePrefix    = importVolumePrefix + "stage-"
	importRollbackPrefix = importVolumePrefix + "old-"
	importJournalDirName = "imports"
	importJournalPrefix  = "import-"
)

// RollbackLeftover is an old volume kept aside by an import that was
// interrupted before it could finish or roll back. It is reported rather than
// deleted because it may hold the only copy of the previous data.
type RollbackLeftover struct {
	Volume      string `json:"volume"`
	Destination string `json:"destination,omitempty"`
	ImportID    string `json:"import_id,omitempty"`
}

type backupConfigWrite struct {
	app  string
	path string
	data []byte
}

type backupPlan struct {
	apps    []string
	config  []backupConfigWrite
	volumes []string
}

type archiveBudget struct {
	entries       int
	volumeEntries int
	expanded      int64
}

func (b *archiveBudget) addOuter(hdr *tar.Header) error {
	if hdr.Size < 0 {
		return fmt.Errorf("invalid archive entry size for %q", hdr.Name)
	}
	b.entries++
	if b.entries > maxArchiveEntries {
		return fmt.Errorf("archive contains more than %d entries", maxArchiveEntries)
	}
	if hdr.Size > maxTotalExpandedSize-b.expanded {
		return fmt.Errorf("archive expands beyond the %d byte limit", int64(maxTotalExpandedSize))
	}
	b.expanded += hdr.Size
	return nil
}

func (b *archiveBudget) addVolumeEntry() error {
	b.volumeEntries++
	if b.volumeEntries > maxVolumeTarEntries {
		return fmt.Errorf("archive contains more than %d volume entries", maxVolumeTarEntries)
	}
	return nil
}

type importJournal struct {
	ID      string                `json:"id"`
	Volumes []importJournalVolume `json:"volumes"`
}

type importJournalVolume struct {
	Volume   string `json:"volume"`
	Staging  string `json:"staging"`
	Rollback string `json:"rollback"`
}

type importVolumeState struct {
	Volume        string
	Staging       string
	Rollback      string
	InUse         bool
	HadDest       bool
	RollbackMoved bool
	Swapped       bool
}

type importTransaction struct {
	Journal importJournal
	States  []importVolumeState
}

// BackupImport validates the complete archive before stopping apps, stages
// every volume into temporary volumes, and only then replaces idle volumes by
// rename. Configuration is written last and rolled back if commit fails.
func BackupImport(ctx context.Context, src string) (BackupResult, error) {
	var result BackupResult
	unlock, err := lockStore()
	if err != nil {
		return result, err
	}
	defer unlock()

	plan, err := inspectBackupArchive(ctx, src)
	if err != nil {
		return result, err
	}
	if err := validateValkeyAllocations(plan); err != nil {
		return result, err
	}

	leftovers, err := cleanupInterruptedImports(ctx)
	if err != nil {
		return result, fmt.Errorf("checking previous imports: %w", err)
	}
	result.Leftovers = leftovers

	result.Stopped, err = stopAllApps(ctx)
	if err != nil {
		return result, err
	}

	tx, err := newImportTransaction(plan.volumes)
	if err != nil {
		return result, err
	}
	if err := writeImportJournal(tx.Journal); err != nil {
		return result, fmt.Errorf("recording import state: %w", err)
	}

	if err := stageBackupArchive(ctx, src, plan, tx); err != nil {
		cleanupErr := cleanupFailedImport(ctx, tx)
		return result, errors.Join(err, cleanupErr)
	}
	if err := commitBackupImport(ctx, plan, tx); err != nil {
		cleanupErr := cleanupFailedImport(ctx, tx)
		if leftovers, err := FindRollbackLeftovers(ctx); err == nil {
			result.Leftovers = mergeLeftovers(result.Leftovers, leftovers)
		}
		return result, errors.Join(err, cleanupErr)
	}

	if err := cleanupCommittedImport(ctx, tx); err != nil {
		slog.Warn("cleaning up backup import volumes", slog.Any("error", err))
	} else if err := removeImportJournal(tx.Journal.ID); err != nil {
		slog.Warn("removing backup import journal", slog.Any("error", err))
	}
	if current, err := FindRollbackLeftovers(ctx); err == nil {
		result.Leftovers = mergeLeftovers(result.Leftovers, current)
	} else {
		slog.Warn("checking for rollback volumes after import", slog.Any("error", err))
	}

	result.Volumes = plan.volumes
	result.Apps = plan.apps
	return result, nil
}

// inspectBackupArchive validates the entire archive without touching config,
// Volumes, apps, or Podman. It consumes the zstd stream through EOF so a
// checksum error is detected here rather than during commit.
func validateValkeyAllocations(plan backupPlan) error {
	envs := map[string]map[string]string{}
	root, err := configRoot()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(root, "apps"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		app := strings.TrimSuffix(entry.Name(), ".json")
		if validateAppName(app) != nil {
			continue
		}
		cfg, err := loadAppConfig(app)
		if err != nil {
			return err
		}
		envs[app] = cfg.Env
	}
	for _, write := range plan.config {
		if write.app == "" {
			continue
		}
		var cfg appConfigFile
		if err := json.Unmarshal(write.data, &cfg); err != nil {
			return fmt.Errorf("restoring %s: %w", write.path, err)
		}
		envs[write.app] = cfg.Env
	}
	used := map[int]string{}
	for app, env := range envs {
		for _, key := range []string{valkeyDBKey, valkeyDB2Key} {
			if raw := env[key]; raw != "" {
				id, err := parseValkeyDatabase(app, key, raw)
				if err != nil {
					return err
				}
				if previous := used[id]; previous != "" {
					return fmt.Errorf("valkey database %d is assigned to both %s and %s", id, previous, app)
				}
				used[id] = app
			}
		}
	}
	return nil
}

func inspectBackupArchive(ctx context.Context, src string) (backupPlan, error) {
	var plan backupPlan
	seenConfig := false
	seenVolumes := map[string]bool{}
	budget := &archiveBudget{}
	err := walkBackupArchive(ctx, src, func(hdr *tar.Header, r io.Reader) error {
		if hdr.Name == "" || hdr.Name != path.Base(hdr.Name) {
			return fmt.Errorf("invalid archive entry: path traversal not allowed")
		}
		switch {
		case hdr.Name == configEntry:
			if seenConfig {
				return fmt.Errorf("archive contains more than one %s", configEntry)
			}
			if hdr.Size > maxConfigTarSize {
				return fmt.Errorf("entry %s exceeds max size", configEntry)
			}
			seenConfig = true
			apps, writes, err := parseConfigArchive(r)
			if err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, io.LimitReader(r, maxConfigTarSize)); err != nil {
				return fmt.Errorf("reading %s: %w", configEntry, err)
			}
			plan.apps = apps
			plan.config = writes
		case strings.HasSuffix(hdr.Name, ".tar"):
			if hdr.Size > maxEntrySize {
				return fmt.Errorf("entry %s exceeds max size", hdr.Name)
			}
			if len(plan.volumes) >= maxImportVolumes {
				return fmt.Errorf("archive contains more than %d volumes", maxImportVolumes)
			}
			volumeName := strings.TrimSuffix(hdr.Name, ".tar")
			if !validVolumeName.MatchString(volumeName) {
				return fmt.Errorf("invalid volume name in archive: %s", volumeName)
			}
			if seenVolumes[volumeName] {
				return fmt.Errorf("archive contains duplicate volume %s", volumeName)
			}
			if err := validateVolumeTar(r, budget); err != nil {
				return fmt.Errorf("invalid volume archive %s: %w", hdr.Name, err)
			}
			seenVolumes[volumeName] = true
			plan.volumes = append(plan.volumes, volumeName)
		default:
			return fmt.Errorf("unexpected archive entry %q", hdr.Name)
		}
		return nil
	})
	if err != nil {
		return plan, err
	}
	if !seenConfig {
		return plan, fmt.Errorf("archive is missing %s", configEntry)
	}
	if len(plan.volumes) == 0 {
		return plan, fmt.Errorf("archive contains no podme volume entries")
	}
	return plan, nil
}

func walkBackupArchive(ctx context.Context, src string, fn func(*tar.Header, io.Reader) error) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	cmd := exec.CommandContext(ctx, "zstd", "--decompress", "-c", "-")
	cmd.Stdin = f
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("zstd stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting zstd: %w", err)
	}
	fail := func(err error) error {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}

	budget := &archiveBudget{}
	tr := tar.NewReader(stdout)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(fmt.Errorf("reading tar: %w", err))
		}
		if hdr.Typeflag != tar.TypeReg {
			return fail(fmt.Errorf("invalid archive entry %q: only regular files are allowed", hdr.Name))
		}
		if err := budget.addOuter(hdr); err != nil {
			return fail(err)
		}
		if err := fn(hdr, tr); err != nil {
			return fail(err)
		}
	}
	// tar.Reader stops at the end marker; drain the remaining zstd output up
	// to a small bound so Wait can verify the frame checksum without blocking on
	// a full pipe or accepting an unbounded trailing payload.
	drained, err := io.Copy(io.Discard, io.LimitReader(stdout, maxTrailingBytes+1))
	if err != nil {
		return fail(fmt.Errorf("reading zstd output: %w", err))
	}
	if drained > maxTrailingBytes {
		return fail(errors.New("zstd stream contains excessive trailing data"))
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("zstd decompression: %w", err)
	}
	return nil
}

func validateVolumeTar(r io.Reader, budget *archiveBudget) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := budget.addVolumeEntry(); err != nil {
			return err
		}
		if hdr.Name == "" {
			return errors.New("empty entry name")
		}
		clean := path.Clean(hdr.Name)
		if path.IsAbs(hdr.Name) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("invalid path %q", hdr.Name)
		}
		if _, err := io.Copy(io.Discard, tr); err != nil { //nolint:gosec // outer entry size is capped by maxEntrySize before validation
			return err
		}
	}
	// Consume the remainder of the outer entry (tar padding/trailing bytes).
	_, err := io.Copy(io.Discard, r)
	return err
}

func parseConfigArchive(r io.Reader) ([]string, []backupConfigWrite, error) {
	const maxConfigMembers = 4096
	members := map[string][]byte{}
	total := 0
	tr := tar.NewReader(r)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading the saved configuration: %w", err)
		}
		count++
		if count > maxConfigMembers {
			return nil, nil, fmt.Errorf("saved configuration has too many members")
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if hdr.Size < 0 || hdr.Size > maxConfigEntrySize {
			return nil, nil, fmt.Errorf("%s exceeds max size", hdr.Name)
		}
		if total+int(hdr.Size) > maxConfigArchiveLen {
			return nil, nil, fmt.Errorf("saved configuration exceeds max size")
		}
		if _, exists := members[hdr.Name]; exists {
			return nil, nil, fmt.Errorf("duplicate saved configuration file %s", hdr.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxConfigEntrySize+1))
		if err != nil {
			return nil, nil, fmt.Errorf("reading %s: %w", hdr.Name, err)
		}
		if len(data) > maxConfigEntrySize {
			return nil, nil, fmt.Errorf("%s exceeds max size", hdr.Name)
		}
		total += len(data)
		members[hdr.Name] = data
	}

	installedData, ok := members[installedList]
	if !ok {
		return nil, nil, fmt.Errorf("saved configuration is missing %s", installedList)
	}
	delete(members, installedList)
	var apps []string
	installed := map[string]bool{}
	for line := range strings.SplitSeq(string(installedData), "\n") {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if err := validateAppName(name); err != nil {
			return nil, nil, fmt.Errorf("invalid app name %q in %s", name, installedList)
		}
		if !installed[name] {
			installed[name] = true
			apps = append(apps, name)
		}
	}
	slices.Sort(apps)

	var pending []backupConfigWrite
	if data, ok := members[configFileName]; ok {
		delete(members, configFileName)
		validated, err := validateRestoredConfig(data)
		if err != nil {
			return nil, nil, fmt.Errorf("restoring %s: %w", configFileName, err)
		}
		target, err := configPath()
		if err != nil {
			return nil, nil, err
		}
		pending = append(pending, backupConfigWrite{path: target, data: validated})
	}

	storeDir, err := GetStoreDir()
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !strings.HasPrefix(name, "apps/") || !strings.HasSuffix(name, ".json") {
			return nil, nil, fmt.Errorf("unexpected saved configuration file %s", name)
		}
		app := strings.TrimSuffix(strings.TrimPrefix(name, "apps/"), ".json")
		if err := validateAppName(app); err != nil {
			return nil, nil, fmt.Errorf("restoring %s: %w", name, err)
		}
		if !installed[app] {
			return nil, nil, fmt.Errorf("saved config for %s is not listed in %s", app, installedList)
		}
		if _, err := os.Stat(filepath.Join(storeDir, app, composeFileName)); err != nil {
			return nil, nil, fmt.Errorf("restoring %s: app %s is not in the store; run 'podmecli update' first", name, app)
		}
		meta := ReadAppMeta(filepath.Join(storeDir, app))
		validated, err := validateRestoredAppConfig(app, meta, members[name])
		if err != nil {
			return nil, nil, fmt.Errorf("restoring %s: %w", name, err)
		}
		target, err := appConfigPath(app)
		if err != nil {
			return nil, nil, err
		}
		pending = append(pending, backupConfigWrite{app: app, path: target, data: validated})
	}
	return apps, pending, nil
}

func newImportTransaction(volumes []string) (*importTransaction, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generating import id: %w", err)
	}
	id := hex.EncodeToString(raw)
	tx := &importTransaction{Journal: importJournal{ID: id}}
	for i, volume := range volumes {
		state := importVolumeState{
			Volume:   volume,
			Staging:  fmt.Sprintf("%s%s-%d", importStagePrefix, id, i),
			Rollback: fmt.Sprintf("%s%s-%d", importRollbackPrefix, id, i),
		}
		tx.States = append(tx.States, state)
		tx.Journal.Volumes = append(tx.Journal.Volumes, importJournalVolume{
			Volume:   state.Volume,
			Staging:  state.Staging,
			Rollback: state.Rollback,
		})
	}
	return tx, nil
}

func stageBackupArchive(ctx context.Context, src string, plan backupPlan, tx *importTransaction) error {
	expected := make(map[string]int, len(plan.volumes))
	for i, volume := range plan.volumes {
		expected[volume] = i
	}
	seen := make(map[string]bool, len(plan.volumes))
	seenConfig := 0
	err := walkBackupArchive(ctx, src, func(hdr *tar.Header, r io.Reader) error {
		if hdr.Name == configEntry {
			if hdr.Size > maxConfigTarSize {
				return fmt.Errorf("entry %s exceeds max size", configEntry)
			}
			seenConfig++
			if seenConfig > 1 {
				return fmt.Errorf("archive changed: duplicate %s", configEntry)
			}
			_, err := io.Copy(io.Discard, io.LimitReader(r, maxConfigTarSize))
			return err
		}
		if !strings.HasSuffix(hdr.Name, ".tar") {
			return fmt.Errorf("archive changed: unexpected entry %q", hdr.Name)
		}
		volumeName := strings.TrimSuffix(hdr.Name, ".tar")
		idx, ok := expected[volumeName]
		if !ok {
			return fmt.Errorf("archive changed: unexpected volume %s", volumeName)
		}
		if seen[volumeName] {
			return fmt.Errorf("archive changed: duplicate volume %s", volumeName)
		}
		state := &tx.States[idx]
		if err := createStagingVolume(ctx, state.Staging); err != nil {
			return err
		}
		if err := importVolumeStream(ctx, state.Staging, r); err != nil {
			return fmt.Errorf("importing volume %s: %w", volumeName, err)
		}
		seen[volumeName] = true
		return nil
	})
	if err != nil {
		return err
	}
	if seenConfig != 1 {
		return fmt.Errorf("archive changed: %s is missing", configEntry)
	}
	if len(seen) != len(plan.volumes) {
		return fmt.Errorf("archive changed: volume set differs from preflight")
	}
	return nil
}

func createStagingVolume(ctx context.Context, name string) error {
	exists, err := podmanVolumeExists(ctx, name)
	if err != nil {
		return fmt.Errorf("checking staging volume %s: %w", name, err)
	}
	if exists {
		return fmt.Errorf("staging volume %s already exists", name)
	}
	if err := run(ctx, 30*time.Second, "podman", "volume", "create", name); err != nil {
		return fmt.Errorf("creating staging volume %s: %w", name, err)
	}
	return nil
}

func volumeCommandError(action, name string, err error, timedOut bool, stderr *limitedBuffer) error {
	if timedOut {
		return fmt.Errorf("%s %s: timed out", action, name)
	}
	if text := strings.TrimSpace(stderr.String()); text != "" {
		return fmt.Errorf("%s %s: %w: %s", action, name, err, text)
	}
	return fmt.Errorf("%s %s: %w", action, name, err)
}

func importVolumeStream(ctx context.Context, volumeName string, data io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "podman", "volume", "import", volumeName, "-")
	cmd.Stdin = data
	stderr := &limitedBuffer{limit: 1 << 20}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return volumeCommandError("podman volume import", volumeName, err, errors.Is(ctx.Err(), context.DeadlineExceeded), stderr)
	}
	return nil
}

func renameVolume(ctx context.Context, from, to, action string) error {
	if err := run(ctx, 30*time.Second, "podman", "volume", "rename", from, to); err != nil {
		return fmt.Errorf("%s %s: %w", action, from, err)
	}
	return nil
}

func commitBackupImport(ctx context.Context, plan backupPlan, tx *importTransaction) error {
	for i := range tx.States {
		state := &tx.States[i]
		inUse, err := backupVolumeInUse(ctx, state.Volume)
		if err != nil {
			return err
		}
		state.InUse = inUse
		if inUse {
			continue
		}
		exists, err := podmanVolumeExists(ctx, state.Volume)
		if err != nil {
			return fmt.Errorf("checking volume %s: %w", state.Volume, err)
		}
		state.HadDest = exists
	}

	for i := range tx.States {
		state := &tx.States[i]
		if state.InUse {
			continue
		}
		if state.HadDest {
			if err := renameVolume(ctx, state.Volume, state.Rollback, "moving volume aside"); err != nil {
				return errors.Join(err, rollbackImportVolumes(ctx, tx))
			}
			state.RollbackMoved = true
		}
		if err := renameVolume(ctx, state.Staging, state.Volume, "replacing volume"); err != nil {
			return errors.Join(err, rollbackImportVolumes(ctx, tx))
		}
		state.Swapped = true
	}

	for i := range tx.States {
		state := &tx.States[i]
		if !state.InUse {
			continue
		}
		if err := mergeStagedVolume(ctx, state.Staging, state.Volume); err != nil {
			return errors.Join(fmt.Errorf("merging into in-use volume %s: %w", state.Volume, err), rollbackImportVolumes(ctx, tx))
		}
	}

	saved, err := saveConfigFiles(plan.config)
	if err != nil {
		return errors.Join(fmt.Errorf("saving current configuration: %w", err), rollbackImportVolumes(ctx, tx))
	}
	if err := writeConfigFiles(plan.config); err != nil {
		restoreErr := restoreConfigFiles(saved)
		return errors.Join(err, restoreErr, rollbackImportVolumes(ctx, tx))
	}
	return nil
}

func rollbackImportVolumes(ctx context.Context, tx *importTransaction) error {
	var errs []error
	for i := len(tx.States) - 1; i >= 0; i-- {
		state := &tx.States[i]
		if state.Swapped {
			if err := run(ctx, 30*time.Second, "podman", "volume", "rename", state.Volume, state.Staging); err != nil {
				errs = append(errs, fmt.Errorf("moving imported volume %s back: %w", state.Volume, err))
				continue
			}
			state.Swapped = false
		}
		if state.RollbackMoved {
			if err := run(ctx, 30*time.Second, "podman", "volume", "rename", state.Rollback, state.Volume); err != nil {
				errs = append(errs, fmt.Errorf("restoring volume %s from %s: %w", state.Volume, state.Rollback, err))
				continue
			}
			state.RollbackMoved = false
		}
	}
	return errors.Join(errs...)
}

func cleanupCommittedImport(ctx context.Context, tx *importTransaction) error {
	var errs []error
	for i := range tx.States {
		state := &tx.States[i]
		if err := removeVolumeIfExists(ctx, state.Staging); err != nil {
			errs = append(errs, err)
		}
		if state.RollbackMoved {
			if err := removeVolumeIfExists(ctx, state.Rollback); err != nil {
				errs = append(errs, err)
				continue
			}
			state.RollbackMoved = false
		}
	}
	return errors.Join(errs...)
}

func cleanupFailedImport(ctx context.Context, tx *importTransaction) error {
	var errs []error
	for i := range tx.States {
		state := &tx.States[i]
		if err := removeVolumeIfExists(ctx, state.Staging); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		recoverable := false
		for _, state := range tx.States {
			if state.Swapped || state.RollbackMoved {
				recoverable = true
				break
			}
		}
		if !recoverable {
			if err := removeImportJournal(tx.Journal.ID); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func backupVolumeInUse(ctx context.Context, volumeName string) (bool, error) {
	out, err := runOut(ctx, 30*time.Second, "podman", "ps", "--quiet", "--filter", "volume="+volumeName)
	if err != nil {
		return false, fmt.Errorf("checking whether volume %s is in use: %w", volumeName, err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func podmanVolumeExists(ctx context.Context, volumeName string) (bool, error) {
	_, err := runOut(ctx, 30*time.Second, "podman", "volume", "exists", volumeName)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func removeVolumeIfExists(ctx context.Context, volumeName string) error {
	if volumeName == "" {
		return nil
	}
	exists, err := podmanVolumeExists(ctx, volumeName)
	if err != nil {
		return fmt.Errorf("checking volume %s: %w", volumeName, err)
	}
	if !exists {
		return nil
	}
	if err := run(ctx, 30*time.Second, "podman", "volume", "rm", volumeName); err != nil {
		return fmt.Errorf("removing volume %s: %w", volumeName, err)
	}
	return nil
}

func mergeStagedVolume(ctx context.Context, staging, destination string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	export := exec.CommandContext(ctx, "podman", "volume", "export", staging)
	stdout, err := export.StdoutPipe()
	if err != nil {
		return fmt.Errorf("podman volume export pipe: %w", err)
	}
	exportStderr := &limitedBuffer{limit: 1 << 20}
	export.Stderr = exportStderr
	if err := export.Start(); err != nil {
		return fmt.Errorf("starting podman volume export: %w", err)
	}

	importCmd := exec.CommandContext(ctx, "podman", "volume", "import", destination, "-")
	importCmd.Stdin = stdout
	importStderr := &limitedBuffer{limit: 1 << 20}
	importCmd.Stderr = importStderr
	startErr := importCmd.Start()
	if startErr != nil {
		_ = stdout.Close()
		_ = export.Wait()
		return fmt.Errorf("starting podman volume import %s: %w", destination, startErr)
	}
	importErr := importCmd.Wait()
	_ = stdout.Close()
	exportErr := export.Wait()

	if importErr != nil {
		return volumeCommandError("podman volume import", destination, importErr, errors.Is(ctx.Err(), context.DeadlineExceeded), importStderr)
	}
	if exportErr != nil {
		return volumeCommandError("podman volume export", staging, exportErr, errors.Is(ctx.Err(), context.DeadlineExceeded), exportStderr)
	}
	return nil
}

type savedConfigFile struct {
	path    string
	existed bool
	data    []byte
}

func saveConfigFiles(writes []backupConfigWrite) ([]savedConfigFile, error) {
	saved := make([]savedConfigFile, 0, len(writes))
	for _, item := range writes {
		data, err := os.ReadFile(item.path)
		if errors.Is(err, fs.ErrNotExist) {
			saved = append(saved, savedConfigFile{path: item.path})
			continue
		}
		if err != nil {
			return nil, err
		}
		saved = append(saved, savedConfigFile{path: item.path, existed: true, data: data})
	}
	return saved, nil
}

func writeConfigFiles(writes []backupConfigWrite) error {
	for _, item := range writes {
		if err := writeFileAtomic(item.path, item.data, filePerm); err != nil {
			return fmt.Errorf("writing %s: %w", item.path, err)
		}
	}
	return nil
}

func restoreConfigFiles(saved []savedConfigFile) error {
	var errs []error
	for _, item := range saved {
		if item.existed {
			if err := writeFileAtomic(item.path, item.data, filePerm); err != nil {
				errs = append(errs, fmt.Errorf("restoring %s: %w", item.path, err))
			}
			continue
		}
		if err := os.Remove(item.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("removing %s: %w", item.path, err))
		}
	}
	return errors.Join(errs...)
}

func importJournalDir() (string, error) {
	return configPathFor(importJournalDirName)
}

func importJournalPath(id string) (string, error) {
	dir, err := importJournalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, importJournalPrefix+id+".json"), nil
}

func writeImportJournal(journal importJournal) error {
	dir, err := importJournalDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	target, err := importJournalPath(journal.ID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".import-*.tmp")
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
	if err := tmp.Chmod(filePerm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func removeImportJournal(id string) error {
	target, err := importJournalPath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func readImportJournals() []importJournal {
	dir, err := importJournalDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("reading import journals", slog.Any("error", err))
		}
		return nil
	}
	var journals []importJournal
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), importJournalPrefix) || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			slog.Warn("reading import journal", slog.String("file", entry.Name()), slog.Any("error", err))
			continue
		}
		var journal importJournal
		if err := json.Unmarshal(data, &journal); err != nil || journal.ID == "" {
			slog.Warn("ignoring invalid import journal", slog.String("file", entry.Name()))
			continue
		}
		journals = append(journals, journal)
	}
	return journals
}

// cleanupInterruptedImports removes incomplete staging volumes and reports
// rollback volumes left by an interrupted import. Rollback volumes are kept.
func cleanupInterruptedImports(ctx context.Context) ([]RollbackLeftover, error) {
	volumes, err := listVolumes(ctx, importVolumePrefix)
	if err != nil {
		return nil, err
	}
	for _, volumeName := range volumes {
		if !strings.HasPrefix(volumeName, importStagePrefix) {
			continue
		}
		if err := run(ctx, 30*time.Second, "podman", "volume", "rm", volumeName); err != nil {
			slog.Warn("removing stale staging volume", slog.String("volume", volumeName), slog.Any("error", err))
		}
	}
	remaining, err := listVolumes(ctx, importVolumePrefix)
	if err != nil {
		return nil, err
	}
	rollbacks := make(map[string]bool, len(remaining))
	for _, volumeName := range remaining {
		if strings.HasPrefix(volumeName, importRollbackPrefix) {
			rollbacks[volumeName] = true
		}
	}
	for _, journal := range readImportJournals() {
		hasRollback := false
		for _, volume := range journal.Volumes {
			if rollbacks[volume.Rollback] {
				hasRollback = true
				break
			}
		}
		if !hasRollback {
			if err := removeImportJournal(journal.ID); err != nil {
				slog.Warn("removing stale import journal", slog.Any("error", err))
			}
		}
	}
	return findRollbackLeftovers(ctx)
}

// FindRollbackLeftovers reports old volumes retained by an interrupted import
// without modifying them.
func FindRollbackLeftovers(ctx context.Context) ([]RollbackLeftover, error) {
	return findRollbackLeftovers(ctx)
}

func findRollbackLeftovers(ctx context.Context) ([]RollbackLeftover, error) {
	volumes, err := listVolumes(ctx, importVolumePrefix)
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(volumes))
	for _, volumeName := range volumes {
		present[volumeName] = true
	}
	seen := map[string]bool{}
	var leftovers []RollbackLeftover
	for _, journal := range readImportJournals() {
		for _, volume := range journal.Volumes {
			if !strings.HasPrefix(volume.Rollback, importRollbackPrefix) || !present[volume.Rollback] {
				continue
			}
			if seen[volume.Rollback] {
				continue
			}
			seen[volume.Rollback] = true
			leftovers = append(leftovers, RollbackLeftover{
				Volume:      volume.Rollback,
				Destination: volume.Volume,
				ImportID:    journal.ID,
			})
		}
	}
	for _, volumeName := range volumes {
		if !strings.HasPrefix(volumeName, importRollbackPrefix) || seen[volumeName] {
			continue
		}
		seen[volumeName] = true
		leftovers = append(leftovers, RollbackLeftover{
			Volume:   volumeName,
			ImportID: importIDFromRollback(volumeName),
		})
	}
	slices.SortFunc(leftovers, func(a, b RollbackLeftover) int {
		return strings.Compare(a.Volume, b.Volume)
	})
	return leftovers, nil
}

func importIDFromRollback(name string) string {
	rest := strings.TrimPrefix(name, importRollbackPrefix)
	if i := strings.LastIndex(rest, "-"); i > 0 {
		return rest[:i]
	}
	return ""
}

func mergeLeftovers(existing, current []RollbackLeftover) []RollbackLeftover {
	seen := map[string]bool{}
	out := make([]RollbackLeftover, 0, len(existing)+len(current))
	for _, item := range append(existing, current...) {
		if item.Volume == "" || seen[item.Volume] {
			continue
		}
		seen[item.Volume] = true
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b RollbackLeftover) int {
		return strings.Compare(a.Volume, b.Volume)
	})
	return out
}

func isInternalImportVolume(name string) bool {
	return strings.HasPrefix(name, importVolumePrefix)
}
