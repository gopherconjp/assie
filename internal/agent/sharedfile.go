package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type sharedFile struct {
	path string
	mu   sync.Mutex
}

func (f *sharedFile) name() string {
	return filepath.Base(f.path)
}

func (f *sharedFile) load() ([]byte, error) {
	b, err := os.ReadFile(f.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s を読めません: %w", f.name(), err)
	}
	return b, nil
}

func (f *sharedFile) current() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load()
}

func (f *sharedFile) edit(version string, change func([]byte) ([]byte, error)) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, err := f.load()
	if err != nil {
		return nil, err
	}
	if versionOf(b) != version {
		return nil, fmt.Errorf("読んだときから %s が変わったので、書いていません。読み直して、新しい版でやり直してください", f.name())
	}
	next, err := change(b)
	if err != nil {
		return nil, fmt.Errorf("%s は書き換えていません: %w", f.name(), err)
	}
	path := f.path
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, next, 0o600); err != nil {
		return nil, fmt.Errorf("%s に書けません: %w", f.name(), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, fmt.Errorf("%s を置き換えられません: %w", f.name(), err)
	}
	return next, nil
}

func versionOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}
