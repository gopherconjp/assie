package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

var ErrLocked = errors.New("state dir is locked by another process")

const (
	DaemonLock     = "daemon.lock"
	SupervisorLock = "supervisor.lock"
	WatchLock      = "watch.lock"
)

func LockUntilExit(dir, name string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	path := filepath.Join(dir, name)
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrLocked
		}
		return fmt.Errorf("lock %s: %w", path, err)
	}
	return nil
}

func RejectDuplicate(stateDir string) error {
	return fmt.Errorf("daemon はすでに動いています（state_dir: %s）。入れ替えるなら assie deploy を使うか、動いている daemon を止めてから起動してください", stateDir)
}
