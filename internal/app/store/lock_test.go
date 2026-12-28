package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLockUntilExit(t *testing.T) {
	t.Parallel()
	t.Run("one holder per lock", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "state")
		if err := LockUntilExit(dir, DaemonLock); err != nil {
			t.Fatal(err)
		}
		if err := LockUntilExit(dir, DaemonLock); !errors.Is(err, ErrLocked) {
			t.Errorf("second lock: %v", err)
		}
		for _, c := range []struct{ name, dir, lock string }{{"another state dir", filepath.Join(t.TempDir(), "other"), DaemonLock}, {"another lock", dir, SupervisorLock}} {
			if err := LockUntilExit(c.dir, c.lock); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		}
	})

	t.Run("reports unusable dir", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "daemon.lock"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := LockUntilExit(dir, DaemonLock); err == nil || errors.Is(err, ErrLocked) {
			t.Errorf("lock path is a directory: %v", err)
		}
		if err := LockUntilExit(filepath.Join(dir, "daemon.lock", "\x00"), DaemonLock); err == nil {
			t.Error("invalid state dir was accepted")
		}
	})

	t.Run("private and not inherited", func(t *testing.T) {
		t.Parallel()
		if lock := os.Getenv(inheritedLockEnv); lock != "" {
			failIfOpen(t, lock)
			return
		}
		dir := filepath.Join(t.TempDir(), "state")
		if err := LockUntilExit(dir, DaemonLock); err != nil {
			t.Fatal(err)
		}
		lock := filepath.Join(dir, "daemon.lock")
		for path, want := range map[string]os.FileMode{dir: 0o700, lock: 0o600} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
				t.Errorf("mode of %s: %v, %v", path, info, err)
			}
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), inheritedLockEnv+"="+lock, "GORACE=atexit_sleep_ms=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("child process: %v\n%s", err, out)
		}
	})
}

const inheritedLockEnv = "STORE_TEST_LOCK"

func failIfOpen(t *testing.T, path string) {
	t.Helper()
	var want, got syscall.Stat_t
	if err := syscall.Stat(path, &want); err != nil {
		t.Fatal(err)
	}
	for fd := range 64 {
		if syscall.Fstat(fd, &got) == nil && got.Dev == want.Dev && got.Ino == want.Ino {
			t.Errorf("fd %d is the inherited lock", fd)
		}
	}
}

func TestRejectDuplicate(t *testing.T) {
	t.Parallel()
	if err := RejectDuplicate("/state"); !strings.Contains(err.Error(), "すでに動いています") || !strings.Contains(err.Error(), "/state") {
		t.Errorf("err=%v", err)
	}
}
