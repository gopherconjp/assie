package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLockUntilExit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := LockUntilExit(dir); err != nil {
		t.Fatal(err)
	}
	if err := LockUntilExit(dir); !errors.Is(err, ErrLocked) {
		t.Errorf("second lock: %v", err)
	}
	if err := LockUntilExit(filepath.Join(t.TempDir(), "other")); err != nil {
		t.Errorf("another state dir: %v", err)
	}
}

func TestLockUntilExitReportsUnusableDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "daemon.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := LockUntilExit(dir); err == nil || errors.Is(err, ErrLocked) {
		t.Errorf("lock path is a directory: %v", err)
	}
	if err := LockUntilExit(filepath.Join(dir, "daemon.lock", "\x00")); err == nil {
		t.Error("invalid state dir was accepted")
	}
}
