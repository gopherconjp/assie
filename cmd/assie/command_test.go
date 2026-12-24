package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
)

func execute(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv(config.StateDirEnv, t.TempDir())
	root := newRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{}, args...))
	err := root.Execute()
	return out.String(), err
}

func TestHelpShowsEveryCommand(t *testing.T) {
	help, err := execute(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	public, internal, ok := strings.Cut(help, "内部用:")
	if !ok {
		t.Fatalf("no internal section: %s", help)
	}
	for _, c := range newRoot().Commands() {
		section := public
		if c.GroupID == internalGroup {
			section = internal
		}
		for _, want := range append(strings.Split(c.Long, "\n"), "\n  "+c.Use+"\n", c.Short) {
			if !strings.Contains(section, want) {
				t.Errorf("%s: missing %q: %s", c.Name(), want, help)
			}
		}
	}
	if strings.Contains(help, "completion") {
		t.Errorf("completion must not be offered: %s", help)
	}
	if out, err := execute(t); out != "" || err == nil || err.Error() != strings.TrimSpace(help) {
		t.Errorf("no arguments must fail with the help: out=%q err=%v", out, err)
	}
}

func TestCommandHelpDoesNotRunTheCommand(t *testing.T) {
	for _, args := range [][]string{
		{"close", "3", "--help"},
		{"close", "3", "-h"},
		{"close", "--help", "3", "送った"},
		{"help", "close"},
	} {
		out, err := execute(t, args...)
		if err != nil || !strings.Contains(out, `assie close <番号> "<何をして済んだか>"`) {
			t.Errorf("%q: out=%q err=%v", args, out, err)
		}
	}
}

func TestCommandsReachTheDaemon(t *testing.T) {
	for _, args := range [][]string{
		{"fetch", "1"},
		{"fetch", "1", "--limit", "5"},
		{"routines"},
		{"status"},
		{"deploy"},
		{"board"},
		{"resend", "--all"},
		{"resend", "3", "#4"},
		{"close", "3", "送った"},
		{"close", "#3", "送った"},
		{"ask", "どれにしますか", "A=早い", "B=x=y"},
		{"ask", "--recommend", "1", "どれにしますか", "A=早い", "B=安い"},
		{"ask", "--then", "はいなら進める", "進めますか", "はい=進める", "いいえ=やめる"},
		{"ask", "--replace", "1,2", "どれにしますか", "A=早い", "B=安い"},
		{"ask", "--list"},
		{"ask", "--withdraw", "1", "#2"},
		{"notes"},
		{"notes", "--version", "v", "--old", "- 今の文", "--new", "- 新しい文"},
		{"notes", "--version", "v", "--old", "", "--new", "末尾に足す文"},
		{"routines", "--file"},
		{"routines", "--version", "v", "--add", "--name", "朝", "--at", "09:00", "--days", "1,5", "--prompt", "p"},
		{"routines", "--version", "v", "--change", "1", "--current", "朝", "--every", "4h"},
		{"routines", "--version", "v", "--change", "1", "--current", "朝", "--after-gap", "30m"},
		{"routines", "--version", "v", "--remove", "#1", "--current", ""},
	} {
		if _, err := execute(t, args...); err == nil || !strings.Contains(err.Error(), "常駐プロセスに頼めません") {
			t.Errorf("%q: err=%v", args, err)
		}
	}
}

func TestVersionNeedsNeitherDaemonNorConfig(t *testing.T) {
	if out, err := execute(t, "version"); err != nil || out != agent.Version()+"\n" {
		t.Errorf("out=%q err=%v, want %q", out, err, agent.Version())
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, c := range []struct {
		want string
		args []string
	}{
		{"知らないコマンド", []string{"fetchh"}},
		{"知らないコマンド", []string{"completion"}},
		{"知らないコマンド", []string{"help", "fetchh"}},
		{"フラグを読めません", []string{"--config", "x.yaml"}},
		{"フラグを読めません", []string{"fetch", "--limit", "x", "1"}},
		{"フラグを読めません", []string{"close", "3", "--force"}},
		{"フラグを読めません", []string{"--version"}},
		{"余分な引数", []string{"daemon", "x"}},
		{"余分な引数", []string{"board", "x"}},
		{"余分な引数", []string{"version", "x"}},
		{"余分な引数", []string{"permission-mcp", "x"}},
		{"番号を渡して", []string{"resend", "3", "x"}},
		{"どちらかを渡して", []string{"resend"}},
		{"どちらかを渡して", []string{"resend", "--all", "3"}},
		{"1 つ渡して", []string{"fetch"}},
		{"1 つ渡して", []string{"fetch", "1", "2"}},
		{"引用符で囲んで", []string{"close"}},
		{"引用符で囲んで", []string{"close", "3"}},
		{"引用符で囲んで", []string{"close", "3", " "}},
		{"引用符で囲んで", []string{"close", "3", "4", "両方送った"}},
		{"引用符で囲んで", []string{"close", "x", "送った"}},
		{"引用符で囲んで", []string{"ask"}},
		{"ラベル=説明", []string{"ask", "どれにしますか", "A=早い", "B"}},
		{"--list は単独", []string{"ask", "--list", "1"}},
		{"--list は単独", []string{"ask", "--list", "--withdraw", "1"}},
		{"--list は単独", []string{"ask", "--withdraw"}},
		{"--list は単独", []string{"ask", "--withdraw", "1", "--replace", "2"}},
		{"質問の番号を渡して", []string{"ask", "--withdraw", "x"}},
		{"フラグを読めません", []string{"ask", "--replace", "x", "どれにしますか"}},
		{"フラグを読めません", []string{"ask", "--recommend", "A", "どれにしますか"}},
		{"--version", []string{"notes", "--old", "今の文", "--new", "新しい文"}},
		{"--version", []string{"notes", "--version", "v"}},
		{"--version", []string{"notes", "--version", "v", "--old", "今の文"}},
		{"余分な引数", []string{"notes", "x"}},
		{"余分な引数", []string{"routines", "x"}},
		{"どれか 1 つ", []string{"routines", "--version", "v"}},
		{"どれか 1 つ", []string{"routines", "--name", "x"}},
		{"どれか 1 つ", []string{"routines", "--version", "v", "--add", "--remove", "1"}},
		{"--file は単独", []string{"routines", "--file", "--version", "v"}},
		{"--version", []string{"routines", "--add", "--name", "x"}},
		{"空の値", []string{"routines", "--version", "v", "--change", "1", "--name", "x", "--prompt", ""}},
		{"空の値", []string{"routines", "--version", "v", "--change", "1", "--name", "x", "--every", "0"}},
		{"空の値", []string{"routines", "--version", "v", "--change", "1", "--name", "x", "--after-gap", "0"}},
		{"--current", []string{"routines", "--version", "v", "--remove", "1"}},
		{"--current", []string{"routines", "--version", "v", "--change", "1", "--name", "x"}},
		{"--remove には", []string{"routines", "--version", "v", "--remove", "1", "--current", "a", "--name", "x"}},
		{"番号を渡して", []string{"routines", "--version", "v", "--remove", "x", "--current", "a"}},
		{"フラグを読めません", []string{"routines", "--version", "v", "--change", "1", "--days", "mon"}},
	} {
		out, err := execute(t, c.args...)
		if out != "" || err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: out=%q err=%v", c.args, out, err)
		}
	}
}
