package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}
	m.Run()
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := tryGit(t, nil, dir, args...)
	if err != nil {
		t.Fatalf("git %q: %v: %s", args, err, out)
	}
	return out
}

func tryGit(t *testing.T, wrap []string, dir string, args ...string) (string, error) {
	t.Helper()
	argv := append(append([]string{}, wrap...), "git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false")
	argv = append(argv, args...)
	out, err := exec.CommandContext(t.Context(), argv[0], argv[1:]...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func repo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "f"), "1")
	git(t, dir, "add", "f")
	git(t, dir, "commit", "-qm", "first")
	write(t, filepath.Join(dir, "f"), "2")
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func keep(t *testing.T, dir string) []string {
	t.Helper()
	if err := exec.CommandContext(t.Context(), sandboxExec, "-p", "(version 1)(allow default)", "/usr/bin/true").Run(); err != nil {
		t.Skipf("sandbox-exec を使えない環境: %v", err)
	}
	wrap, err := KeepCheckouts(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return wrap
}

func TestKeepCheckoutsStopsGitInSharedCheckouts(t *testing.T) {
	parent := filepath.Join(t.TempDir(), `仕事 (x) "q"`)
	single := filepath.Join(t.TempDir(), "single")
	origin := filepath.Join(t.TempDir(), "origin")
	repo(t, filepath.Join(parent, "a"))
	repo(t, filepath.Join(parent, "deep", "b"))
	repo(t, single)
	repo(t, origin)
	if err := os.Mkdir(filepath.Join(single, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, origin, "worktree", "add", "-q", "--detach", linked)
	link := filepath.Join(t.TempDir(), "link")
	linking, outside := t.TempDir(), filepath.Join(t.TempDir(), "outside")
	repo(t, outside)
	for from, to := range map[string]string{link: parent, filepath.Join(linking, "a"): outside} {
		if err := os.Symlink(to, from); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct{ workdir, checkout string }{
		"親ディレクトリの下":          {parent, filepath.Join(parent, "a")},
		"親ディレクトリの深い所":        {parent, filepath.Join(parent, "deep", "b")},
		"シンボリックリンクの workdir": {link, filepath.Join(parent, "a")},
		"リンクで置いたリポジトリ":       {linking, filepath.Join(linking, "a")},
		"リポジトリそのもの":          {single, single},
		"リポジトリの中のディレクトリ":     {filepath.Join(single, "sub"), single},
		"リンクされた worktree":    {linked, linked},
	} {
		t.Run(name, func(t *testing.T) {
			wrap := keep(t, c.workdir)
			head, status := git(t, c.checkout, "rev-parse", "HEAD"), git(t, c.checkout, "status", "--porcelain", "--branch")
			for _, args := range [][]string{{"add", "."}, {"commit", "-qam", "x"}, {"stash"}, {"checkout", "-q", "-b", "other"}, {"symbolic-ref", "HEAD", "refs/heads/other"}} {
				if out, err := tryGit(t, wrap, c.checkout, args...); err == nil || !strings.Contains(out, "Operation not permitted") {
					t.Errorf("git %q: err=%v out=%s", args, err, out)
				}
			}
			if got := git(t, c.checkout, "rev-parse", "HEAD"); got != head {
				t.Errorf("HEAD moved: %s", got)
			}
			if got := git(t, c.checkout, "status", "--porcelain", "--branch"); got != status {
				t.Errorf("status=%q want %q", got, status)
			}
		})
	}
}

func TestKeepCheckoutsLeavesOtherWorkAlone(t *testing.T) {
	parent := t.TempDir()
	a := filepath.Join(parent, "a")
	repo(t, a)
	wrap := keep(t, parent)
	tree := filepath.Join(parent, "a-tree")
	for _, step := range []struct {
		dir  string
		args []string
	}{
		{a, []string{"status", "--short"}},
		{a, []string{"worktree", "add", "-q", "-b", "topic", tree}},
		{tree, []string{"commit", "-q", "--allow-empty", "-m", "topic"}},
		{a, []string{"worktree", "remove", tree}},
		{parent, []string{"clone", "-q", a, filepath.Join(t.TempDir(), "clone")}},
	} {
		if out, err := tryGit(t, wrap, step.dir, step.args...); err != nil {
			t.Errorf("git %q: %v: %s", step.args, err, out)
		}
	}
	for _, script := range []string{"echo x > note.md", "echo x > a/f", "ps -p $$", "sandbox-exec -p '(version 1)(allow default)' /usr/bin/true"} {
		cmd := exec.CommandContext(t.Context(), wrap[0], append(wrap[1:], "/bin/sh", "-c", script)...)
		cmd.Dir = parent
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", script, err, out)
		}
	}
}

func TestKeepCheckoutsLeavesNoHalfDoneWork(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	repo(t, a)
	git(t, a, "commit", "-qam", "second")
	head := git(t, a, "rev-parse", "HEAD")
	patch := filepath.Join(dir, "second.patch")
	write(t, patch, git(t, a, "format-patch", "-1", "--stdout")+"\n")
	wrap := keep(t, dir)
	for _, args := range [][]string{{"am", patch}, {"cherry-pick", "HEAD~1", "HEAD"}, {"rebase", "--force-rebase", "HEAD~1"}} {
		if out, _ := tryGit(t, wrap, a, args...); !strings.Contains(out, "Operation not permitted") {
			t.Errorf("git %q: %s", args, out)
		}
	}
	if got := git(t, a, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved: %s", got)
	}
	for _, name := range []string{"rebase-apply", "rebase-merge", "sequencer"} {
		if _, err := os.Stat(filepath.Join(a, ".git", name)); !os.IsNotExist(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeepCheckoutsTakesARelativeWorkdir(t *testing.T) {
	dir := t.TempDir()
	repo(t, filepath.Join(dir, "work", "a"))
	t.Chdir(dir)
	if out, err := tryGit(t, keep(t, "work"), filepath.Join(dir, "work", "a"), "add", "."); err == nil {
		t.Errorf("add passed: %s", out)
	}
}

func TestKeepCheckoutsFailsWithoutWorkdir(t *testing.T) {
	if wrap, err := KeepCheckouts(t.Context(), filepath.Join(t.TempDir(), "gone")); err == nil || wrap != nil {
		t.Errorf("wrap=%q err=%v", wrap, err)
	}
}

func TestRunWrapsTheCommand(t *testing.T) {
	cli := stub(t, `cat >/dev/null; echo "{\"result\":\"$WRAPPED $*\"}"`)
	res, err := cli.Run(t.Context(), Request{Dir: t.TempDir(), Model: "opus", Wrap: []string{"/usr/bin/env", "WRAPPED=yes"}})
	if err != nil || !strings.HasPrefix(res.Text, "yes -p") || !strings.Contains(res.Text, "--model opus") {
		t.Errorf("res=%+v err=%v", res, err)
	}
	if res, err := (CLI{Bin: "./claude"}).Run(t.Context(), Request{Dir: filepath.Dir(cli.Bin), Wrap: []string{"/usr/bin/env", "WRAPPED=yes"}}); err != nil || !strings.HasPrefix(res.Text, "yes -p") {
		t.Errorf("relative bin: res=%+v err=%v", res, err)
	}
	if _, err := (CLI{Bin: "no-such-claude"}).Run(t.Context(), Request{Dir: t.TempDir(), Wrap: []string{"/usr/bin/env"}}); err == nil || !strings.Contains(err.Error(), "no-such-claude") {
		t.Errorf("err=%v", err)
	}
}
