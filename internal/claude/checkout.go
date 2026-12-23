package claude

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const sandboxExec = "/usr/bin/sandbox-exec"

const checkoutProfile = `(version 1)
(allow default)
(deny file-write* (require-all
  (subpath (param "WORKDIR"))
  (regex #"/\.git/((HEAD|index)(\.lock)?|(rebase-apply|rebase-merge|sequencer)(/.*)?)$")))
(allow process-exec (with no-sandbox)
  (literal "/bin/ps")
  (literal "/usr/bin/at")
  (literal "/usr/bin/atq")
  (literal "/usr/bin/atrm")
  (literal "/usr/bin/batch")
  (literal "/usr/bin/crontab")
  (literal "/usr/bin/log")
  (literal "/usr/bin/quota")
  (literal "/usr/bin/sandbox-exec")
  (literal "/usr/bin/sudo")
  (literal "/usr/bin/top")
  (literal "/usr/sbin/postdrop")
  (literal "/usr/sbin/postqueue")
  (literal "/usr/sbin/traceroute")
  (literal "/usr/sbin/traceroute6")
  (regex #"/(Google Chrome[^/]*|Chromium|Microsoft Edge[^/]*|Brave Browser[^/]*|firefox|chrome-headless-shell)$"))
`

const gitDirRule = `(deny file-write*
  (literal (string-append (param "%[1]s") "/HEAD"))
  (literal (string-append (param "%[1]s") "/HEAD.lock"))
  (literal (string-append (param "%[1]s") "/index"))
  (literal (string-append (param "%[1]s") "/index.lock"))
  (subpath (string-append (param "%[1]s") "/rebase-apply"))
  (subpath (string-append (param "%[1]s") "/rebase-merge"))
  (subpath (string-append (param "%[1]s") "/sequencer")))
`

func KeepCheckouts(ctx context.Context, dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	dirs := []string{root}
	for _, e := range entries {
		if e.Type()&fs.ModeSymlink != 0 {
			dirs = append(dirs, filepath.Join(root, e.Name()))
		}
	}
	wrap := []string{sandboxExec, "-D", "WORKDIR=" + root}
	var profile strings.Builder
	profile.WriteString(checkoutProfile)
	for i, d := range dirs {
		if g := gitDir(ctx, d); g != "" {
			name := fmt.Sprintf("GITDIR%d", i)
			wrap = append(wrap, "-D", name+"="+g)
			fmt.Fprintf(&profile, gitDirRule, name)
		}
	}
	wrap = append(wrap, "-p", profile.String())
	probe := command(ctx, sandboxExec, append(wrap[1:len(wrap):len(wrap)], "/usr/bin/true")...)
	if out, err := probe.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sandbox-exec: %w: %s", err, out)
	}
	return wrap, nil
}

func gitDir(ctx context.Context, dir string) string {
	out, err := command(ctx, "git", "-C", dir, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(out), "\n")
}

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay
	return cmd
}
