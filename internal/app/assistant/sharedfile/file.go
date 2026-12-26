package sharedfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type File struct {
	Path string
	mu   sync.Mutex
}

func (f *File) name() string {
	return filepath.Base(f.Path)
}

func (f *File) load() ([]byte, error) {
	b, err := os.ReadFile(f.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s を読めません: %w", f.name(), err)
	}
	return b, nil
}

func (f *File) Current() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load()
}

func (f *File) Edit(version string, change func([]byte) ([]byte, error)) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, err := f.load()
	if err != nil {
		return nil, err
	}
	if Version(b) != version {
		return nil, fmt.Errorf("読んだときから %s が変わったので、書いていません。読み直して、新しい版でやり直してください", f.name())
	}
	next, err := change(b)
	if err != nil {
		return nil, fmt.Errorf("%s は書き換えていません: %w", f.name(), err)
	}
	path := f.Path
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

func Version(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}
