package lock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Holder describes who currently owns the global Ollama hardware lock.
type Holder struct {
	PID       int       `json:"pid"`
	Project   string    `json:"project"`
	TaskID    string    `json:"task_id"`
	Stage     string    `json:"stage"`
	Model     string    `json:"model"`
	AcquiredAt time.Time `json:"acquired_at"`
}

// FileLock provides a cross-process advisory flock to protect 24 GB unified memory
// so only one local Ollama model turn executes at a time across all projects.
type FileLock struct {
	path string
	file *os.File
}

func New(path string) *FileLock {
	return &FileLock{path: path}
}

// Acquire blocks until the lock is granted or ctx is canceled.
func (l *FileLock) Acquire(ctx context.Context, meta Holder) error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open lock file: %w", err)
	}

	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return fmt.Errorf("flock %s: %w", l.path, err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}

	meta.PID = os.Getpid()
	meta.AcquiredAt = time.Now().UTC()
	if err := f.Truncate(0); err == nil {
		_, _ = f.Seek(0, 0)
		data, _ := json.Marshal(meta)
		_, _ = f.Write(data)
		_ = f.Sync()
	}
	l.file = f
	return nil
}

func (l *FileLock) Release() error {
	if l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	_ = f.Truncate(0)
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return f.Close()
}

// Inspect checks whether the lock is currently held and returns holder metadata if available.
func Inspect(path string) (bool, *Holder) {
	f, err := os.OpenFile(path, os.O_RDONLY, 0o644)
	if err != nil {
		return false, nil
	}
	defer f.Close()

	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return false, nil
	}

	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return true, nil
	}
	var h Holder
	if err := json.Unmarshal(data, &h); err != nil {
		return true, nil
	}
	return true, &h
}
