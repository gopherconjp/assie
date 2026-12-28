package handover

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type fakeWorkers struct {
	t      *testing.T
	dir    string
	stop   context.CancelFunc
	result chan error
}

const (
	ready   = `echo '{"type":"ready","version":"'$name'"}'`
	serving = `echo '{"type":"serving"}'`
	deploy  = `mv next source; echo '{"type":"deploy"}'`
	hang    = `exec sleep 60`
)

type script struct {
	begin, start, leave, stay, stop string
}

func (f *fakeWorkers) write(file, name string, s script) {
	f.t.Helper()
	if s.begin == "" {
		s.begin = ready
	}
	if s.start == "" {
		s.start = serving
	}
	if s.leave == "" {
		s.leave = "exit 0"
	}
	if s.stop == "" {
		s.stop = "exit 0"
	}
	body := "name=" + name + "\necho $name begin >> log\n" + s.begin + `
while read -r line; do
  case "$line" in
  *'"start"'*) echo $name start >> log
    ` + s.start + ` ;;
  *'"leave"'*) echo $name leave >> log
    ` + s.leave + ` ;;
  *'"stay"'*) echo $name stay >> log
    ` + s.stay + ` ;;
  *'"stop"'*) echo $name stop >> log
    ` + s.stop + ` ;;
  *) echo "$name $line" >> status ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(f.dir, file), []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeWorkers) read(file string) string {
	b, _ := os.ReadFile(filepath.Join(f.dir, file))
	return string(b)
}

func (f *fakeWorkers) wait(file, want string) {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(f.read(file), want); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("no %q in %s:\n%s\nlog:\n%s", want, file, f.read(file), f.read("log"))
		}
	}
}

func (f *fakeWorkers) ended() error {
	f.t.Helper()
	select {
	case err := <-f.result:
		return err
	case <-time.After(10 * time.Second):
		f.t.Fatalf("the supervisor did not end:\n%s", f.read("log"))
		return nil
	}
}

func (f *fakeWorkers) finish(want ...string) {
	f.t.Helper()
	f.stop()
	if err := f.ended(); err != nil {
		f.t.Errorf("err=%v", err)
	}
	if got := strings.Split(strings.TrimSpace(f.read("log")), "\n"); !slices.Equal(got, want) {
		f.t.Errorf("log=%q\nwant %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "copies")); !os.IsNotExist(err) {
		f.t.Errorf("copies are left behind: %v", err)
	}
}

func supervise(t *testing.T, limits Limits, scripts ...script) *fakeWorkers {
	t.Helper()
	f := &fakeWorkers{t: t, dir: t.TempDir(), result: make(chan error, 1)}
	for i, s := range scripts {
		f.write([]string{"source", "next", "later"}[i], []string{"v1", "v2", "v3"}[i], s)
	}
	def := func(d *time.Duration) {
		if *d == 0 {
			*d = 10 * time.Second
		}
	}
	def(&limits.Prepare)
	def(&limits.Start)
	def(&limits.Leave)
	def(&limits.Settle)
	f.run(limits)
	return f
}

func (f *fakeWorkers) run(limits Limits) {
	t := f.t
	s := Runner{
		Source: filepath.Join(f.dir, "source"), Dir: filepath.Join(f.dir, "copies"), State: filepath.Join(f.dir, "state"), Version: "v0", Log: slog.New(slog.DiscardHandler), Limits: limits,
		Command: func(bin string, _ bool) *exec.Cmd {
			cmd := exec.CommandContext(context.WithoutCancel(f.t.Context()), "/bin/sh", bin)
			cmd.Dir = f.dir
			return cmd
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.stop = cancel
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.result <- s.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the supervisor is still running")
		}
	})
}

var asksDeploy = script{start: serving + "\n" + deploy}

const failedStatus = `"state":"failed"`

func TestRunner_Run(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		limits  Limits
		scripts []script
		wait    string
		want    []string
	}{
		{"stops the worker", Limits{}, []script{{}}, "v1 start", []string{"v1 begin", "v1 start", "v1 stop"}},
		{"old worker stays when the waiting one dies", Limits{}, []script{{start: asksDeploy.start, leave: "if [ -e left ]; then exit 0; fi; : > left", stay: `mv later source; echo '{"type":"deploy"}'`}, {begin: ready + "; exit 1"}, {}}, "v3 start", []string{"v1 begin", "v1 start", "v2 begin", "v1 leave", "v1 stay", "v3 begin", "v1 leave", "v3 start", "v3 stop"}},
		{"crash after staying restarts the old worker", Limits{}, []script{{start: deployOnce, leave: "true", stay: "exit 1"}, {begin: ready + "; exit 1"}}, "v1 stay\nv1 begin\nv1 start", []string{"v1 begin", "v1 start", "v2 begin", "v1 leave", "v1 stay", "v1 begin", "v1 start", "v1 stop"}},
		{"swaps even if the old worker hangs while leaving", Limits{Leave: 100 * time.Millisecond}, []script{{start: asksDeploy.start, leave: `echo '{"type":"leaving"}'; ` + hang}, {}}, "v2 start", []string{"v1 begin", "v1 start", "v2 begin", "v1 leave", "v2 start", "v2 stop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := supervise(t, c.limits, c.scripts...)
			f.wait("log", c.wait)
			f.finish(c.want...)
		})
	}

	t.Run("swaps after the old worker leaves", func(t *testing.T) {
		t.Parallel()
		const tells = `echo "$name $line" >> status` + "\n"
		f := supervise(t, Limits{}, script{start: tells + asksDeploy.start, leave: "while [ ! -e go ]; do sleep 0.02; done; exit 0"}, script{start: tells + serving})
		f.wait("log", "v1 leave")
		time.Sleep(100 * time.Millisecond)
		if strings.Contains(f.read("log"), "v2 start") {
			t.Fatal("the new worker started before the old one left")
		}
		if err := os.WriteFile(filepath.Join(f.dir, "go"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		f.wait("status", `v2 {"type":"deploy"}`)
		status := f.read("status")
		for _, want := range []string{`v1 {"type":"start","version":"v0"}`, `v2 {"type":"start","version":"v0"}`, `v1 {"type":"deploy","deploy":{"state":"preparing"`, `v2 {"type":"deploy","deploy":{"state":"waiting","version":"v2"`} {
			if !strings.Contains(status, want) {
				t.Errorf("missing %s in %s", want, status)
			}
		}
		f.finish("v1 begin", "v1 start", "v2 begin", "v1 leave", "v2 start", "v2 stop")
	})

	t.Run("keeps the old worker when preparation fails", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			next   script
			reason string
		}{
			"reported": {script{begin: `echo '{"type":"failed","error":"broken config"}'; exit 1`}, "broken config"},
			"silent":   {script{begin: "exit 3"}, "exit status 3"},
			"clean":    {script{begin: "exit 0"}, "途中で終わりました"},
			"hanging":  {script{begin: hang}, "時間内に終わりませんでした"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := supervise(t, Limits{Prepare: time.Second}, asksDeploy, c.next)
				f.wait("status", c.reason)
				if got := f.read("status"); !strings.Contains(got, "v1 ") || !strings.Contains(got, failedStatus) {
					t.Errorf("status=%s", got)
				}
				f.finish("v1 begin", "v1 start", "v2 begin", "v1 stop")
			})
		}
	})

	t.Run("keeps the old worker when the executable is missing", func(t *testing.T) {
		t.Parallel()
		f := supervise(t, Limits{}, script{start: serving + "\nrm source; echo '{\"type\":\"deploy\"}'"})
		f.wait("status", failedStatus)
		if got := f.read("status"); !strings.Contains(got, `"state":"preparing"`) {
			t.Errorf("the deploy must be shown before the executable is copied: %s", got)
		}
		f.finish("v1 begin", "v1 start", "v1 stop")
	})

	t.Run("goes back when the new worker fails", func(t *testing.T) {
		t.Parallel()
		for name, next := range map[string]script{
			"at start":      {start: "exit 1"},
			"hanging":       {start: hang},
			"after serving": {start: serving + "\nsleep 0.1; exit 1"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				first := script{start: serving + "\nif [ -e next ]; then " + deploy + "; fi"}
				f := supervise(t, Limits{Start: time.Second}, first, next)
				f.wait("status", failedStatus)
				f.wait("log", "v2 start\nv1 begin\nv1 start")
				f.finish("v1 begin", "v1 start", "v2 begin", "v1 leave", "v2 start", "v1 begin", "v1 start", "v1 stop")
			})
		}
	})

	t.Run("ends with the worker when there is nothing to go back to", func(t *testing.T) {
		t.Parallel()
		f := supervise(t, Limits{}, script{start: "exit 1"})
		if err := f.ended(); err == nil {
			t.Error("the failure must be reported")
		}
		f = supervise(t, Limits{Settle: 50 * time.Millisecond}, asksDeploy, script{start: serving + "\nsleep 0.5; exit 1"})
		if err := f.ended(); err == nil {
			t.Error("the failure after settling must be reported")
		}
	})

	t.Run("deploy again replaces the waiting worker", func(t *testing.T) {
		t.Parallel()
		again := `if [ -e later ]; then mv later source; echo '{"type":"deploy"}'; else exit 0; fi`
		f := supervise(t, Limits{}, script{start: asksDeploy.start, leave: again}, script{}, script{})
		f.wait("log", "v3 start")
		f.stop()
		if err := f.ended(); err != nil {
			t.Error(err)
		}
		if got := f.read("log"); strings.Contains(got, "v2 start") {
			t.Errorf("the replaced worker started: %s", got)
		}
	})

	t.Run("limits do not outlive their step", func(t *testing.T) {
		t.Parallel()
		first := script{start: asksDeploy.start, leave: "sleep 1.5; exit 0"}
		f := supervise(t, Limits{Prepare: time.Second, Start: time.Second, Settle: 100 * time.Millisecond}, first, script{})
		f.wait("log", "v2 start")
		time.Sleep(1500 * time.Millisecond)
		if n := f.copies(); n != 1 {
			t.Errorf("%d copies are left after the swap settled", n)
		}
		f.finish("v1 begin", "v1 start", "v2 begin", "v1 leave", "v2 start", "v2 stop")
	})

	t.Run("replaced workers are stopped and removed", func(t *testing.T) {
		t.Parallel()
		const stuck = "echo $$ > pid.new; mv pid.new pid; " + hang
		for name, c := range map[string]struct{ begin, leave string }{
			"preparing": {stuck, "exit 0"},
			"waiting":   {ready + "\n" + stuck, "if [ -e left ]; then exit 0; fi; : > left"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				first := script{start: asksDeploy.start + "\nwhile [ ! -e pid ]; do sleep 0.02; done; mv later source; echo '{\"type\":\"deploy\"}'", leave: c.leave}
				f := supervise(t, Limits{}, first, script{begin: c.begin}, script{})
				f.wait("log", "v3 start")
				f.waitGone("pid")
				if n := f.copies(); n != 2 {
					t.Errorf("copies=%d, want the running and the previous one", n)
				}
			})
		}
	})

	t.Run("stop ends the waiting worker", func(t *testing.T) {
		t.Parallel()
		f := supervise(t, Limits{}, script{start: asksDeploy.start, leave: "true"}, script{begin: ready + "\necho $$ > pid; " + hang})
		f.wait("log", "v1 leave")
		f.wait("pid", "\n")
		f.stop()
		if err := f.ended(); err != nil {
			t.Error(err)
		}
		f.waitGone("pid")
	})

	t.Run("deploy again restarts the preparation", func(t *testing.T) {
		t.Parallel()
		first := script{start: serving + "\n" + deploy + "\nwhile ! grep -q 'v2 begin' log; do sleep 0.02; done; mv later source; echo '{\"type\":\"deploy\"}'"}
		f := supervise(t, Limits{}, first, script{begin: hang}, script{})
		f.wait("log", "v3 start")
	})

	t.Run("failed deploy still shows the waiting worker", func(t *testing.T) {
		t.Parallel()
		again := `if [ -e later ]; then mv later source; echo '{"type":"deploy"}'; else exit 0; fi`
		f := supervise(t, Limits{}, script{start: asksDeploy.start, leave: again}, script{}, script{begin: `echo '{"type":"failed","error":"broken config"}'; exit 1`})
		f.wait("status", "broken config")
		lines := strings.Split(strings.TrimSpace(f.read("status")), "\n")
		if last := lines[len(lines)-1]; !strings.Contains(last, `"state":"waiting","version":"v2"`) {
			t.Errorf("status=%s", last)
		}
	})

	t.Run("failed deploy stays in the status after the swap", func(t *testing.T) {
		t.Parallel()
		again := `if [ -e later ]; then mv later source; echo '{"type":"deploy"}'; while ! grep -q 'broken config' status; do read -r line; echo "$name $line" >> status; done; fi; exit 0`
		f := supervise(t, Limits{}, script{start: asksDeploy.start, leave: again}, script{}, script{begin: `echo '{"type":"failed","error":"broken config"}'; exit 1`})
		f.wait("status", `v2 {"type":"deploy","deploy":{"state":"failed"`)
		lines := strings.Split(strings.TrimSpace(f.read("status")), "\n")
		if last := lines[len(lines)-1]; !strings.Contains(last, "broken config") || strings.Contains(last, `"version"`) {
			t.Errorf("status=%s", last)
		}
	})

	t.Run("crashed worker leaves nothing running", func(t *testing.T) {
		t.Parallel()
		f := supervise(t, Limits{}, script{start: "(while :; do echo x >> alive; sleep 0.05; done) >/dev/null &\nsleep 0.3; exit 1"})
		if err := f.ended(); err == nil {
			t.Error("the failure must be reported")
		}
		before := f.read("alive")
		time.Sleep(300 * time.Millisecond)
		if before == "" || f.read("alive") != before {
			t.Error("a child of the crashed worker is still running")
		}
	})

	t.Run("old worker comes back when the waiting one dies", func(t *testing.T) {
		t.Parallel()
		const (
			leaving = `echo '{"type":"leaving"}'; : > said`
			dropped = "while ! grep -q failed status; do read -r line; echo \"$line\" >> status; done"
		)
		for name, c := range map[string]struct{ leave, next string }{
			"after it closed":  {leaving + "; " + dropped, "while [ ! -e said ]; do sleep 0.1; done; sleep 0.1; exit 1"},
			"before it closed": {dropped + "; " + leaving, "exit 1"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				first := script{start: deployOnce, leave: c.leave + "; exit 0"}
				f := supervise(t, Limits{}, first, script{begin: ready + "; " + c.next})
				f.wait("log", "v1 leave\nv1 begin\nv1 start")
				f.finish("v1 begin", "v1 start", "v2 begin", "v1 leave", "v1 begin", "v1 start", "v1 stop")
			})
		}
	})

	t.Run("stop reports the worker failure", func(t *testing.T) {
		t.Parallel()
		f := supervise(t, Limits{}, script{stop: "exit 1"})
		f.wait("log", "v1 start")
		f.stop()
		if err := f.ended(); err == nil {
			t.Error("the failure must be reported")
		}
	})

	t.Run("events from an older worker are ignored", func(t *testing.T) {
		t.Parallel()
		const says = `echo '{"type":"event","event":{"t":"MESSAGE_CREATE"}}'`
		first := script{start: asksDeploy.start, leave: says + "; exit 0"}
		f := supervise(t, Limits{}, first, script{begin: ready + "\n" + says})
		f.wait("status", `v2 {"type":"deploy"}`)
		if got := f.read("status"); strings.Contains(got, `"event"`) {
			t.Errorf("status=%s", got)
		}
		f.finish("v1 begin", "v1 start", "v2 begin", "v1 leave", "v2 start", "v2 stop")
	})
}

func (f *fakeWorkers) copies() int {
	entries, _ := os.ReadDir(filepath.Join(f.dir, "copies"))
	return len(entries)
}

func (f *fakeWorkers) waitGone(file string) {
	f.t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(f.read(file)))
	if err != nil {
		f.t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("process %d is still running", pid)
		}
	}
}

func Test_copyInto(t *testing.T) {
	t.Parallel()
	source := filepath.Join(t.TempDir(), "assie")
	if err := os.WriteFile(source, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin, err := copyInto(filepath.Join(t.TempDir(), "copies"), source)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("only the owner may run the copy: %v err=%v", info, err)
	}
	if b, err := os.ReadFile(bin); err != nil || string(b) != "binary" {
		t.Errorf("copied %q err=%v", b, err)
	}
}
