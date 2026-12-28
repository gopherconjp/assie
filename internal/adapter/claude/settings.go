package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type limits struct {
	Deny []string `json:"deny,omitempty"`
	Ask  []string `json:"ask,omitempty"`
}

type settings struct {
	Permissions limits `json:"permissions"`
}

var rootedPath = regexp.MustCompile(`^(Read|Edit|Write|Grep|Glob|NotebookEdit)\(/([^/].*)$`)

type Machine struct{}

func (Machine) ConfigDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", fmt.Errorf("CLAUDE_CONFIG_DIR is not an absolute path: %q", dir)
		}
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

func (m Machine) LimitsOnly(dir string) (string, error) {
	kept, err := m.readLimits(dir)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(kept)
	return string(b), err
}

func (m Machine) LimitRules(dir string) (ask, deny []string, err error) {
	kept, err := m.readLimits(dir)
	return kept.Permissions.Ask, kept.Permissions.Deny, err
}

func (m Machine) readLimits(dir string) (settings, error) {
	configDir, err := m.ConfigDir()
	if err != nil {
		return settings{}, err
	}
	var kept settings
	for _, f := range []struct{ path, root string }{
		{filepath.Join(configDir, "settings.json"), configDir},
		{filepath.Join(dir, ".claude", "settings.json"), dir},
		{filepath.Join(dir, ".claude", "settings.local.json"), dir},
	} {
		file, readErr := os.ReadFile(f.path)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return settings{}, readErr
		}
		var s settings
		if err = json.Unmarshal(file, &s); err != nil {
			return settings{}, fmt.Errorf("%s: %w", f.path, err)
		}
		kept.Permissions.Deny = append(kept.Permissions.Deny, absoluteRules(s.Permissions.Deny, f.root)...)
		kept.Permissions.Ask = append(kept.Permissions.Ask, absoluteRules(s.Permissions.Ask, f.root)...)
	}
	return kept, nil
}

func absoluteRules(rules []string, root string) []string {
	out := make([]string, len(rules))
	for i, rule := range rules {
		out[i] = rule
		if m := rootedPath.FindStringSubmatch(rule); m != nil {
			out[i] = m[1] + "(/" + strings.TrimSuffix(filepath.ToSlash(root), "/") + "/" + m[2]
		}
	}
	return out
}
