package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const sandboxExec = "/usr/bin/sandbox-exec"

const checkoutProfile = `(version 1)
(allow default)
(deny file-write*
  (require-all (subpath (param "WORKDIR")) (regex #"/\.git/(HEAD|index)(\.lock)?$"))
  (literal (string-append (param "GITDIR") "/HEAD"))
  (literal (string-append (param "GITDIR") "/HEAD.lock"))
  (literal (string-append (param "GITDIR") "/index"))
  (literal (string-append (param "GITDIR") "/index.lock")))
(allow process-exec (with no-sandbox)
  (literal "/bin/ps")
  (literal "/usr/bin/at")
  (literal "/usr/bin/atq")
  (literal "/usr/bin/atrm")
  (literal "/usr/bin/batch")
  (literal "/usr/bin/crontab")
  (literal "/usr/bin/quota")
  (literal "/usr/bin/sudo")
  (literal "/usr/bin/top")
  (literal "/usr/sbin/traceroute")
  (literal "/usr/sbin/traceroute6"))`

func KeepCheckouts(ctx context.Context, dir string) ([]string, error) {
	path, err := sandboxedBy(dir)
	if err != nil {
		return nil, err
	}
	if path != "" {
		return nil, fmt.Errorf("claude のサンドボックスが有効です（入れ子にできません）: %s", path)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	wrap := []string{sandboxExec, "-D", "WORKDIR=" + root, "-D", "GITDIR=" + gitDir(ctx, root), "-p", checkoutProfile}
	probe := slices.Concat(wrap, []string{"/usr/bin/true"})
	if out, err := exec.CommandContext(ctx, probe[0], probe[1:]...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sandbox-exec: %w: %s", err, out)
	}
	return wrap, nil
}

func gitDir(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return filepath.Join(dir, ".git")
	}
	return strings.TrimSuffix(string(out), "\n")
}

func sandboxedBy(dir string) (string, error) {
	user := os.Getenv("CLAUDE_CONFIG_DIR")
	if user == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		user = filepath.Join(home, ".claude")
	}
	for _, path := range []string{
		"/Library/Application Support/ClaudeCode/managed-settings.json",
		filepath.Join(user, "settings.json"),
		filepath.Join(dir, ".claude", "settings.json"),
		filepath.Join(dir, ".claude", "settings.local.json"),
	} {
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		var settings struct {
			Sandbox struct {
				Enabled bool `json:"enabled"`
			} `json:"sandbox"`
		}
		if err := json.Unmarshal(b, &settings); err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		if settings.Sandbox.Enabled {
			return path, nil
		}
	}
	return "", nil
}
