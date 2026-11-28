package logfactory

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

const maxFileBytes = 5 << 20

// Factory creates structured component loggers with one synchronized file writer.
type Factory struct {
	file   *rollingFile
	logger *slog.Logger
}

// Open creates log/log.txt under workDir. Failure prevents the caller from serving requests.
func Open(workDir string) (*Factory, error) {
	dir := filepath.Join(workDir, "log")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	r := &rollingFile{path: filepath.Join(dir, "log.txt"), limit: maxFileBytes}
	if err := r.open(); err != nil {
		return nil, err
	}
	return &Factory{file: r, logger: slog.New(slog.NewJSONHandler(r, nil))}, nil
}

// Logger labels events with the component; pass only allowlisted, sanitized fields.
func (f *Factory) Logger(component string) *slog.Logger { return f.logger.With("component", component) }

// Close releases the log file after all request and worker activity has finished.
func (f *Factory) Close() error {
	f.file.mu.Lock()
	defer f.file.mu.Unlock()
	if f.file.out == nil {
		return nil
	}
	err := f.file.out.Close()
	f.file.out = nil
	return err
}

type rollingFile struct {
	mu    sync.Mutex
	path  string
	limit int64
	size  int64
	out   *os.File
}

func (r *rollingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	r.out, r.size = f, info.Size()
	return nil
}

func (r *rollingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.out == nil {
		if err := r.open(); err != nil {
			return reportWriteError(err)
		}
	}
	// 1. Rotate only at a line boundary; keep one backup and reopen the active path.
	if r.size > 0 && r.size+int64(len(p)) > r.limit {
		if err := r.out.Close(); err != nil {
			r.out = nil
			return reportWriteError(err)
		}
		r.out = nil
		backup := r.path + ".1"
		if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
			return reportWriteError(err)
		}
		if err := os.Rename(r.path, backup); err != nil {
			return reportWriteError(err)
		}
		if err := r.open(); err != nil {
			return reportWriteError(err)
		}
	}
	// 2. Append the structured event. Report disk failures without sending event data to stderr.
	n, err := r.out.Write(p)
	r.size += int64(n)
	if err != nil {
		_, _ = reportWriteError(err)
	}
	return n, err
}

func reportWriteError(err error) (int, error) {
	_, _ = io.WriteString(os.Stderr, "knowledge log write failed\n")
	return 0, err
}
