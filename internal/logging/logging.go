// Package logging configures PodmeCli's console and persistent diagnostic logs.
//
// Console output keeps the human-readable text format on stderr. The persistent
// log is JSON Lines under the user's cache directory, rotated by size, and
// records debug-level detail regardless of the console level so a bug report
// can include the whole command trail without re-running with -v.
package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/MamunAlshawa/PodmeCli/internal/redact"
)

const (
	defaultMaxBytes = 5 << 20
	defaultBackups  = 3
	maxTailBytes    = 2 << 20
)

// Loggers holds the shared logger, a file-only logger for internal completion
// records that should not duplicate CLI stderr, and a close function.
type Loggers struct {
	Logger *slog.Logger
	File   *slog.Logger
	Close  func()
	Err    error
}

// LogPath returns the persistent log path. PODME_LOG_FILE overrides it for
// tests or a custom deployment.
func LogPath() (string, error) {
	if path := os.Getenv("PODME_LOG_FILE"); path != "" {
		return path, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locating the cache directory: %w", err)
	}
	return filepath.Join(cache, "podme", "logs", "podme.log"), nil
}

// New builds the console + persistent logger. A broken log file never prevents
// a command from running: it falls back to console output and exposes Err.
func New(consoleLevel slog.Level, command, version string) Loggers {
	consoleHandler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: consoleLevel})
	fallback := Loggers{
		Logger: slog.New(consoleHandler),
		Close:  func() {},
	}

	path, err := LogPath()
	if err != nil {
		fallback.Err = err
		return fallback
	}
	writer, err := newRotatingWriter(path, defaultMaxBytes, defaultBackups)
	if err != nil {
		fallback.Err = err
		return fallback
	}
	fileHandler := slog.NewJSONHandler(writer, &slog.HandlerOptions{
		Level:     slog.LevelDebug,
		AddSource: true,
	})
	attrs := []any{
		slog.String("command", command),
		slog.String("version", version),
		slog.Int("pid", os.Getpid()),
	}
	fileLogger := slog.New(redactingHandler{inner: fileHandler}).With(attrs...)
	logger := slog.New(redactingHandler{inner: teeHandler{handlers: []slog.Handler{consoleHandler, fileHandler}}}).With(attrs...)
	return Loggers{
		Logger: logger,
		File:   fileLogger,
		Close:  func() { _ = writer.Close() },
	}
}

// Tail returns up to lines trailing lines from path, bounded to the last 2 MiB.
func Tail(path string, lines int) ([]string, error) {
	if lines <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := info.Size() - maxTailBytes
	if start < 0 {
		start = 0
	}
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(data), "\r\n")
	if text == "" {
		return nil, nil
	}
	all := strings.Split(text, "\n")
	if start > 0 && len(all) > 1 {
		// Drop a partial first line created by the bounded tail read.
		all = all[1:]
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return all, nil
}

type teeHandler struct {
	handlers []slog.Handler
}

func (h teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, handler := range h.handlers {
		if handler.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (h teeHandler) Handle(ctx context.Context, record slog.Record) error {
	var errs []error
	for _, handler := range h.handlers {
		if !handler.Enabled(ctx, record.Level) {
			continue
		}
		if err := handler.Handle(ctx, record.Clone()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(h.handlers))
	for i, handler := range h.handlers {
		next[i] = handler.WithAttrs(attrs)
	}
	return teeHandler{handlers: next}
}

func (h teeHandler) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(h.handlers))
	for i, handler := range h.handlers {
		next[i] = handler.WithGroup(name)
	}
	return teeHandler{handlers: next}
}

type rotatingWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	backups  int
	file     *os.File
	lock     *os.File
}

func newRotatingWriter(path string, maxBytes int64, backups int) (*rotatingWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	writer := &rotatingWriter{
		path:     path,
		maxBytes: maxBytes,
		backups:  backups,
		lock:     lock,
	}
	if err := writer.open(); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return writer, nil
}

func (w *rotatingWriter) open() error {
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	w.file = file
	return nil
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := syscall.Flock(int(w.lock.Fd()), syscall.LOCK_EX); err != nil {
		return 0, err
	}
	defer func() { _ = syscall.Flock(int(w.lock.Fd()), syscall.LOCK_UN) }()

	if w.file == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	if info, err := w.file.Stat(); err == nil && w.maxBytes > 0 && info.Size()+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	return w.file.Write(p)
}

func (w *rotatingWriter) rotate() error {
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			return err
		}
		w.file = nil
	}
	if w.backups > 0 {
		_ = os.Remove(fmt.Sprintf("%s.%d", w.path, w.backups))
		for i := w.backups; i >= 1; i-- {
			src := w.path
			if i > 1 {
				src = fmt.Sprintf("%s.%d", w.path, i-1)
			}
			dst := fmt.Sprintf("%s.%d", w.path, i)
			if _, err := os.Stat(src); err == nil {
				if err := os.Rename(src, dst); err != nil {
					return err
				}
			}
		}
	} else if err := os.Remove(w.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return w.open()
}

func (w *rotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var errs []error
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			errs = append(errs, err)
		}
		w.file = nil
	}
	if w.lock != nil {
		if err := w.lock.Close(); err != nil {
			errs = append(errs, err)
		}
		w.lock = nil
	}
	return errors.Join(errs...)
}

// redactingHandler masks credential patterns in every record before the
// console or persistent log handler sees it. Exact saved secrets are redacted
// by the caller/CLI boundary as well.
type redactingHandler struct {
	inner slog.Handler
}

func (h redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h redactingHandler) Handle(ctx context.Context, record slog.Record) error {
	out := slog.NewRecord(record.Time, record.Level, redact.Patterns(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		out.AddAttrs(redactAttr(attr))
		return true
	})
	return h.inner.Handle(ctx, out)
}

func (h redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(attrs))
	for i, attr := range attrs {
		out[i] = redactAttr(attr)
	}
	return redactingHandler{inner: h.inner.WithAttrs(out)}
}

func (h redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{inner: h.inner.WithGroup(name)}
}

func redactAttr(attr slog.Attr) slog.Attr {
	attr.Value = attr.Value.Resolve()
	switch attr.Value.Kind() {
	case slog.KindString:
		attr.Value = slog.StringValue(redact.Patterns(attr.Value.String()))
	case slog.KindAny:
		if err, ok := attr.Value.Any().(error); ok && err != nil {
			attr.Value = slog.StringValue(redact.Patterns(err.Error()))
		}
	case slog.KindGroup:
		group := attr.Value.Group()
		out := make([]slog.Attr, len(group))
		for i, item := range group {
			out[i] = redactAttr(item)
		}
		attr.Value = slog.GroupValue(out...)
	}
	return attr
}
