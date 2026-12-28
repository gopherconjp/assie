package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

type envEntry struct {
	line     int
	key, val string
}

func LoadEnvFile(path string) error {
	entries, err := readEnvFile(path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, set := os.LookupEnv(e.key); set {
			continue
		}
		if err := os.Setenv(e.key, e.val); err != nil {
			return fmt.Errorf("env file %s:%d: %w", path, e.line, err)
		}
	}
	return nil
}

func readEnvFile(path string) ([]envEntry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read env file: %w", err)
	}
	var entries []envEntry
	for n, line := range strings.Split(string(b), "\n") {
		n++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("env file %s:%d: KEY=VALUE の形ではありません", path, n)
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		entries = append(entries, envEntry{line: n, key: key, val: val})
	}
	return entries, nil
}
