package main

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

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

func TestHelpShowsEveryCommandInItsGroup(t *testing.T) {
	help, err := execute(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	head, rest, ok := strings.Cut(help, "\n人が使う:\n")
	human, rest, ok2 := strings.Cut(rest, "\n本体が使う:\n")
	forAgent, internal, ok3 := strings.Cut(rest, "\n内部用:\n")
	if !ok || !ok2 || !ok3 {
		t.Fatalf("the groups are missing: %s", help)
	}
	if !strings.Contains(head, "assie help <コマンド>") {
		t.Errorf("the way to read more is missing: %s", head)
	}
	for _, c := range []struct {
		section string
		want    []string
	}{
		{human, []string{"daemon", "deploy", "status", "version"}},
		{forAgent, []string{"board", "board resend", "board close", "ask", "ask list", "ask withdraw", "routines", "routines file", "routines add", "routines change", "routines remove", "notes", "notes edit", "fetch"}},
		{internal, []string{"permission-mcp", "guest-mcp", "worker"}},
	} {
		var got []string
		for line := range strings.Lines(c.section) {
			if usage, ok := strings.CutPrefix(line, "  assie "); ok {
				got = append(got, commandWords.FindString(usage))
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	if strings.Contains(help, "completion") {
		t.Errorf("completion must not be offered: %s", help)
	}
	if out, err := execute(t); out != "" || err == nil || err.Error() != strings.TrimSpace(help) {
		t.Errorf("no arguments must fail with the help: out=%q err=%v", out, err)
	}
}

var commandWords = regexp.MustCompile(`^[a-z-]+( [a-z]+)*`)

func TestEveryCommandHasItsOwnHelp(t *testing.T) {
	top, err := execute(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	var check func(*cobra.Command)
	check = func(c *cobra.Command) {
		if c.Hidden {
			return
		}
		path := strings.Fields(c.CommandPath())[1:]
		out, err := execute(t, append([]string{"help"}, path...)...)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		if same, err := execute(t, append(path, "--help")...); err != nil || same != out {
			t.Errorf("%q: help and --help differ: %q err=%v", path, same, err)
		}
		usage := c.Parent().CommandPath() + " " + c.Use
		for _, want := range append(strings.Split(c.Long, "\n"), usage, c.Short) {
			if !strings.Contains(out, want) {
				t.Errorf("%q: missing %q: %s", path, want, out)
			}
		}
		if !strings.Contains(top, usage+"\n") || !strings.Contains(top, c.Short) || c.Long != "" && strings.Contains(top, c.Long) {
			t.Errorf("%q: the list must have the usage and the summary only: %s", path, top)
		}
		for _, sub := range c.Commands() {
			if !strings.Contains(out, c.CommandPath()+" "+sub.Use) {
				t.Errorf("%q: missing %q: %s", path, sub.Use, out)
			}
			check(sub)
		}
	}
	for _, c := range newRoot().Commands() {
		check(c)
	}
}

func TestCommandHelpDoesNotRunTheCommand(t *testing.T) {
	for _, args := range [][]string{
		{"board", "close", "3", "--help"},
		{"board", "close", "3", "-h"},
		{"board", "close", "--help", "3", "送った"},
		{"help", "board", "close"},
	} {
		out, err := execute(t, args...)
		if err != nil || !strings.Contains(out, `assie board close <番号> "<何をして済んだか>"`) {
			t.Errorf("%q: out=%q err=%v", args, out, err)
		}
	}
}

func TestOldNamesTellTheNewOnes(t *testing.T) {
	for _, c := range []struct {
		want string
		args []string
	}{
		{"assie board resend", []string{"resend", "3"}},
		{"assie board resend", []string{"resend", "--all"}},
		{"assie board resend", []string{"resend", "--help"}},
		{"assie board close", []string{"close", "3", "送った"}},
		{"assie board close", []string{"close"}},
		{"assie ask list", []string{"ask", "--list"}},
		{"assie ask withdraw", []string{"ask", "--withdraw", "1", "#2"}},
		{"assie routines file", []string{"routines", "--file"}},
		{"assie routines add", []string{"routines", "--version", "v", "--add", "--name", "朝", "--every", "4h", "--prompt", "p"}},
		{"assie routines change", []string{"routines", "--version", "v", "--change", "1", "--current", "朝", "--every", "4h"}},
		{"assie routines remove", []string{"routines", "--remove", "1", "--version", "v", "--current", "朝"}},
		{"assie notes edit", []string{"notes", "--version", "v", "--old", "- 今の文", "--new", "- 新しい文"}},
	} {
		out, err := execute(t, c.args...)
		if out != "" || err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: out=%q err=%v", c.args, out, err)
		}
	}
}

func TestHelpForOldNamesTellsTheNewOnes(t *testing.T) {
	for _, name := range []string{"resend", "close"} {
		if out, err := execute(t, "help", name); err != nil || !strings.Contains(out, "assie board "+name) {
			t.Errorf("%s: out=%q err=%v", name, out, err)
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
		{"board", "resend", "--all"},
		{"board", "resend", "3", "#4"},
		{"board", "close", "3", "送った"},
		{"board", "close", "#3", "送った"},
		{"ask", "どれにしますか", "A=早い", "B=x=y"},
		{"ask", "--recommend", "1", "どれにしますか", "A=早い", "B=安い"},
		{"ask", "--then", "はいなら進める", "進めますか", "はい=進める", "いいえ=やめる"},
		{"ask", "--replace", "1,2", "どれにしますか", "A=早い", "B=安い"},
		{"ask", "list"},
		{"ask", "withdraw", "1", "#2"},
		{"notes"},
		{"notes", "edit", "--version", "v", "--old", "- 今の文", "--new", "- 新しい文"},
		{"notes", "edit", "--version", "v", "--old", "", "--new", "末尾に足す文"},
		{"routines", "file"},
		{"routines", "add", "--version", "v", "--name", "朝", "--at", "09:00", "--days", "1,5", "--prompt", "p"},
		{"routines", "change", "1", "--version", "v", "--current", "朝", "--every", "4h"},
		{"routines", "change", "1", "--version", "v", "--current", "朝", "--after-gap", "30m"},
		{"routines", "remove", "#1", "--version", "v", "--current", ""},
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
		{"フラグを読めません", []string{"board", "close", "3", "--force"}},
		{"フラグを読めません", []string{"--version"}},
		{"余分な引数", []string{"daemon", "x"}},
		{"余分な引数", []string{"board", "x"}},
		{"余分な引数", []string{"version", "x"}},
		{"余分な引数", []string{"permission-mcp", "x"}},
		{"番号を渡して", []string{"board", "resend", "3", "x"}},
		{"どちらかを渡して", []string{"board", "resend"}},
		{"どちらかを渡して", []string{"board", "resend", "--all", "3"}},
		{"1 つ渡して", []string{"fetch"}},
		{"1 つ渡して", []string{"fetch", "1", "2"}},
		{"引用符で囲んで", []string{"board", "close"}},
		{"引用符で囲んで", []string{"board", "close", "3"}},
		{"引用符で囲んで", []string{"board", "close", "3", " "}},
		{"引用符で囲んで", []string{"board", "close", "3", "4", "両方送った"}},
		{"引用符で囲んで", []string{"board", "close", "x", "送った"}},
		{"引用符で囲んで", []string{"ask"}},
		{"ラベル=説明", []string{"ask", "どれにしますか", "A=早い", "B"}},
		{"ask -- list", []string{"ask", "list", "A=早い", "B=安い"}},
		{"ask -- withdraw", []string{"ask", "withdraw", "A=早い", "B=安い"}},
		{"ask -- withdraw のように -- を前に置きます（使い方: assie ask withdraw --help）", []string{"ask", "withdraw", "1", "2=安い"}},
		{"フラグを読めません", []string{"ask", "--recommend", "1", "list", "A=早い", "B=安い"}},
		{"フラグを読めません", []string{"ask", "withdraw", "1", "--replace", "2"}},
		{"番号を渡して", []string{"ask", "withdraw"}},
		{"質問の番号を渡して", []string{"ask", "withdraw", "x"}},
		{"フラグを読めません", []string{"ask", "--replace", "x", "どれにしますか"}},
		{"フラグを読めません", []string{"ask", "--recommend", "A", "どれにしますか"}},
		{"--version", []string{"notes", "edit"}},
		{"--version", []string{"notes", "edit", "--old", "今の文", "--new", "新しい文"}},
		{"--version", []string{"notes", "edit", "--version", "v"}},
		{"--version", []string{"notes", "edit", "--version", "v", "--old", "今の文"}},
		{"余分な引数", []string{"notes", "edit", "x"}},
		{"余分な引数", []string{"notes", "x"}},
		{"余分な引数", []string{"routines", "x"}},
		{"余分な引数", []string{"routines", "file", "x"}},
		{"余分な引数", []string{"routines", "add", "1", "--version", "v", "--name", "x"}},
		{"フラグを読めません", []string{"routines", "file", "--version", "v"}},
		{"フラグを読めません", []string{"routines", "add", "--version", "v", "--current", "a", "--name", "x"}},
		{"--version", []string{"routines", "add", "--name", "x"}},
		{"--version", []string{"routines", "change", "1", "--current", "a", "--name", "x"}},
		{"--version", []string{"routines", "remove", "1", "--current", "a"}},
		{"空の値", []string{"routines", "add", "--version", "v", "--name", ""}},
		{"空の値", []string{"routines", "change", "1", "--version", "v", "--current", "a", "--name", "x", "--prompt", ""}},
		{"空の値", []string{"routines", "change", "1", "--version", "v", "--current", "a", "--name", "x", "--every", "0"}},
		{"空の値", []string{"routines", "change", "1", "--version", "v", "--current", "a", "--name", "x", "--after-gap", "0"}},
		{"--current", []string{"routines", "remove", "1", "--version", "v"}},
		{"--current", []string{"routines", "change", "1", "--version", "v", "--name", "x"}},
		{"フラグを読めません", []string{"routines", "remove", "1", "--version", "v", "--current", "a", "--name", "x"}},
		{"番号を 1 つ", []string{"routines", "change", "--version", "v", "--current", "a"}},
		{"番号を 1 つ", []string{"routines", "remove", "1", "2", "--version", "v", "--current", "a"}},
		{"番号を渡して", []string{"routines", "remove", "x", "--version", "v", "--current", "a"}},
		{"フラグを読めません", []string{"routines", "change", "1", "--version", "v", "--days", "mon"}},
	} {
		out, err := execute(t, c.args...)
		if out != "" || err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: out=%q err=%v", c.args, out, err)
		}
	}
}
