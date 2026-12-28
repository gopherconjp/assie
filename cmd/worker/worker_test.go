package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/cmd/cmdtest"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/approval"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func TestMain(m *testing.M) { os.Exit(cmdtest.Isolate(m)) }

func socketPaths(e *cmdtest.Env) map[string]string {
	paths := e.Paths()
	return map[string]string{"fetch": paths.FetchSocket(), "query": paths.QuerySocket(), "permission": paths.PermissionSocket()}
}

const runningItem = `{"items":[{"id":1,"status":"running","message_id":"100"}]}`

func newAdapters(bot Gateway, llm ai.Runner) Adapters {
	return Adapters{
		Connect:         func(config.Discord, string, *slog.Logger) (Gateway, error) { return bot, nil },
		Runner:          func(string) ai.Runner { return llm },
		Machine:         cmdtest.NewMachine(),
		ServePermission: cmdtest.ServePermission,
	}
}

func askHealth(t *testing.T, e *cmdtest.Env) health.Health {
	t.Helper()
	var out bytes.Buffer
	if err := query.Send(t.Context(), e.Paths().QuerySocket(), query.Query{Name: query.Health}, &out); err != nil {
		t.Fatal(err)
	}
	var h health.Health
	if err := json.Unmarshal(out.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	return h
}

type served struct {
	bot  *cmdtest.GatewayMock
	in   *io.PipeWriter
	said chan string
	done chan error
}

func launch(t *testing.T, e *cmdtest.Env, bot *cmdtest.GatewayMock, check bool) *served {
	t.Helper()
	cfg, err := config.Load(e.Config)
	if err != nil {
		t.Fatal(err)
	}
	in, tell := io.Pipe()
	hear, out := io.Pipe()
	w := &served{bot: bot, in: tell, said: make(chan string, 10), done: make(chan error, 1)}
	go func() {
		for lines := bufio.NewScanner(hear); lines.Scan(); {
			w.said <- lines.Text()
		}
	}()
	link, ctx := handover.Connect(t.Context(), in, out)
	failures := &health.FailureLog{}
	opts := Options{Config: e.Config, StateDir: e.State, Self: e.Bin, Check: check}
	go func() {
		err := serve(ctx, cfg, "dummy", opts, newAdapters(bot, e.Runner), link, slog.New(failures), failures)
		_ = out.Close()
		w.done <- err
	}()
	t.Cleanup(func() { _ = tell.Close() })
	return w
}

func serveReady(t *testing.T, e *cmdtest.Env, bot *cmdtest.GatewayMock) *served {
	t.Helper()
	w := launch(t, e, bot, false)
	w.hear(t, "ready")
	w.tell(t, "start")
	w.hear(t, "serving")
	return w
}

func serveBusy(t *testing.T, e *cmdtest.Env, bot *cmdtest.GatewayMock) (w *served, prompts func() string, finish func()) {
	t.Helper()
	prompts, finish = e.BlockingRunner(t)
	w = serveReady(t, e, bot)
	w.dm(t, "50", cmdtest.FirstDM)
	cmdtest.WaitJob(t, prompts)
	return w, prompts, finish
}

func (w *served) tell(t *testing.T, kind string) {
	t.Helper()
	if _, err := io.WriteString(w.in, `{"type":"`+kind+`","version":"v0"}`+"\n"); err != nil {
		t.Fatal(err)
	}
}

func (w *served) hear(t *testing.T, kind string) {
	t.Helper()
	select {
	case got := <-w.said:
		if !strings.Contains(got, `"type":"`+kind+`"`) {
			t.Fatalf("said %s, want %s", got, kind)
		}
	case err := <-w.done:
		t.Fatalf("ended before %s: %v", kind, err)
	case <-time.After(10 * time.Second):
		t.Fatalf("did not say %s", kind)
	}
}

func (w *served) ended(t *testing.T) error {
	t.Helper()
	select {
	case err := <-w.done:
		if n := len(w.bot.CloseCalls()); n != 1 {
			t.Errorf("closed Discord %d times", n)
		}
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the worker kept running")
		return nil
	}
}

func (w *served) stop(t *testing.T) {
	t.Helper()
	w.tell(t, "stop")
	if err := w.ended(t); err != nil {
		t.Error(err)
	}
}

func (w *served) dm(t *testing.T, id, text string) {
	t.Helper()
	if err := w.bot.StartCalls()[0].Owner.Converse(t.Context(), assistant.Msg{Place: talk.OwnerDM, ID: id, Text: text}); err != nil {
		t.Fatal(err)
	}
}

func failToStart(t *testing.T, e *cmdtest.Env, bot *cmdtest.GatewayMock) string {
	t.Helper()
	w := launch(t, e, bot, false)
	w.hear(t, "ready")
	w.tell(t, "start")
	err := w.ended(t)
	if err == nil {
		t.Fatal("must fail")
	}
	return err.Error()
}

func TestOptions_Args(t *testing.T) {
	t.Parallel()
	for _, want := range []Options{
		{Config: "c", StateDir: "s", Self: "a"},
		{Config: "c", StateDir: "s", Self: "a", Check: true},
		{Config: "c", StateDir: "s", Self: "a", Debug: true},
	} {
		var got Options
		flags := flag.NewFlagSet(Command, flag.ContinueOnError)
		got.Bind(flags)
		if err := flags.Parse(want.Args()); err != nil || got != want {
			t.Errorf("got=%+v want=%+v err=%v", got, want, err)
		}
	}
}

func Test_prepare(t *testing.T) {
	t.Run("failures", func(t *testing.T) {
		for _, c := range []struct{ name, env, config, state, token, want string }{
			{"broken env file", "broken\n", "config.yaml", "state", "dummy", "env:1:"},
			{"no config", "", "none.yaml", "state", "dummy", "read config"},
			{"worker refuses a changed state dir", "", "config.yaml", "state-old", "dummy", "state_dir"},
			{"no token", "", "config.yaml", "state", "", "DISCORD_TOKEN"},
		} {
			t.Run(c.name, func(t *testing.T) {
				e := cmdtest.NewEnv(t)
				if err := os.WriteFile(filepath.Join(e.Home, "env"), []byte(c.env), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("DISCORD_TOKEN", c.token)
				t.Setenv(config.StateDirEnv, "")
				cfg, token, err := prepare(Options{Config: filepath.Join(e.Home, c.config), StateDir: filepath.Join(e.Home, c.state)})
				if cfg != nil || token != "" || err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("cfg=%+v token=%q err=%v", cfg, token, err)
				}
			})
		}
	})

	t.Run("hides the tokens and hands over the state dir", func(t *testing.T) {
		e := cmdtest.NewEnv(t)
		t.Setenv("DISCORD_TOKEN", "dummy")
		t.Setenv(config.WatchClientSecretEnv, "secret")
		t.Setenv(config.StateDirEnv, "")
		cfg, token, err := prepare(Options{Config: e.Config, StateDir: e.State})
		if err != nil || cfg.StateDir != e.State || token != "dummy" {
			t.Errorf("cfg=%+v token=%q err=%v", cfg, token, err)
		}
		if got := os.Getenv("DISCORD_TOKEN") + os.Getenv(config.WatchClientSecretEnv); got != "" {
			t.Errorf("left %q", got)
		}
		if got := os.Getenv(config.StateDirEnv); got != e.State {
			t.Errorf("state dir=%q", got)
		}
	})
}

func Test_serve(t *testing.T) {
	t.Parallel()
	t.Run("unreadable state stops it before it connects", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		e.WriteState(t, "{")
		adapters := Adapters{Connect: func(config.Discord, string, *slog.Logger) (Gateway, error) {
			t.Error("connected")
			return nil, errors.New("connected")
		}}
		if err := serve(t.Context(), &config.Config{Paths: e.Paths()}, "", Options{}, adapters, nil, nil, nil); !errors.Is(err, store.ErrUnreadable) {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("fails when a socket cannot open", func(t *testing.T) {
		t.Parallel()
		for _, name := range []string{"fetch", "query", "permission"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e := cmdtest.NewEnv(t)
				path := socketPaths(e)[name]
				if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o700); err != nil {
					t.Fatal(err)
				}
				bot := cmdtest.NewGateway()
				if err := failToStart(t, e, bot); !strings.Contains(err, name+" socket: ") || !strings.Contains(err, path) {
					t.Errorf("err=%s", err)
				}
				if len(bot.StartCalls()) != 0 {
					t.Error("reached Discord")
				}
			})
		}
	})

	t.Run("fails when Discord is unreachable", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		bot := cmdtest.NewGateway()
		bot.StartFunc = func(context.Context, assistant.Inbox, assistant.OwnerActions) error {
			return errors.New("unreachable")
		}
		if err := failToStart(t, e, bot); !strings.Contains(err, "unreachable") {
			t.Errorf("err=%s", err)
		}
		for name, path := range socketPaths(e) {
			if _, err := os.Stat(path); err == nil {
				t.Errorf("%s socket is left behind", name)
			}
		}
	})

	t.Run("fails when recovery cannot be saved", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		blocker := e.WriteState(t, runningItem) + ".tmp"
		if err := os.Mkdir(blocker, 0o700); err != nil {
			t.Fatal(err)
		}
		bot := cmdtest.NewGateway()
		if err := failToStart(t, e, bot); !strings.Contains(err, "復旧できませんでした") || !strings.Contains(err, blocker) {
			t.Errorf("err=%s", err)
		}
		if len(bot.StartCalls()) != 0 {
			t.Error("reached Discord")
		}
	})

	t.Run("recovers before it reaches Discord", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		path := e.WriteState(t, runningItem)
		var state []byte
		bot := cmdtest.NewGateway()
		bot.StartFunc = func(context.Context, assistant.Inbox, assistant.OwnerActions) error {
			state, _ = os.ReadFile(path)
			return errors.New("unreachable")
		}
		failToStart(t, e, bot)
		if !strings.Contains(string(state), `"status": "failed"`) {
			t.Errorf("state at the start: %s", state)
		}
	})

	t.Run("stops with idle connections", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		w := serveReady(t, e, cmdtest.NewGateway())
		for name, path := range socketPaths(e) {
			conn, err := new(net.Dialer).DialContext(t.Context(), "unix", path)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			defer func() { _ = conn.Close() }()
		}
		w.stop(t)
	})

	t.Run("saves unsaved state before it stops", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		blocker := filepath.Join(e.State, store.FileName+".tmp")
		e.Runner.RunFunc = func(context.Context, ai.Request) (ai.Result, error) {
			return ai.Result{Text: "job done", SessionID: "s1"}, os.Mkdir(blocker, 0o700)
		}
		w := serveReady(t, e, cmdtest.NewGateway())
		w.dm(t, "50", "go")
		cmdtest.WaitFor(t, "the job ends", func() bool { return len(w.bot.SendCalls()) > 0 })
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		w.stop(t)
		if got := e.Saved(t).Sessions[""]; got != "s1" {
			t.Errorf("session=%q", got)
		}
	})

	t.Run("sockets serve the running job until it ends", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		bot := cmdtest.NewGateway()
		bot.CloseFunc = func() error {
			if sent := bot.SendCalls(); len(sent) != 1 || !strings.Contains(sent[0].Text, "job done") {
				t.Errorf("sent before Discord was closed: %+v", sent)
			}
			return nil
		}
		w, _, finish := serveBusy(t, e, bot)
		w.tell(t, "stop")
		<-bot.StartCalls()[0].Ctx.Done()
		time.Sleep(50 * time.Millisecond)

		paths := e.Paths()
		if err := query.Send(t.Context(), paths.QuerySocket(), query.Query{Name: query.Status}, io.Discard); err != nil {
			t.Errorf("query while stopping: %v", err)
		}
		if err := socket.CallText(t.Context(), paths.FetchSocket(), map[string]any{}, io.Discard); err != nil {
			t.Errorf("fetch while stopping: %v", err)
		}
		var allowed strings.Builder
		if err := socket.CallText(t.Context(), paths.PermissionSocket(), approval.Request{ToolName: "Bash", Input: json.RawMessage(`{}`)}, &allowed); err != nil || allowed.String() != "true\n" {
			t.Errorf("permission while stopping: %q err=%v", allowed.String(), err)
		}
		select {
		case err := <-w.done:
			t.Fatalf("stopped before the job ended: %v", err)
		default:
		}
		finish()
		if err := w.ended(t); err != nil {
			t.Error(err)
		}
	})

	t.Run("answers its health", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		e.Runner.RunFunc = func(context.Context, ai.Request) (ai.Result, error) { return ai.Result{}, errors.New("no claude") }
		w := serveReady(t, e, cmdtest.NewGateway())
		h := askHealth(t, e)
		if h.Version == "" || h.SupervisorVersion != "v0" || h.StartedAt.IsZero() {
			t.Errorf("health=%+v", h)
		}
		w.dm(t, "50", "失敗する")
		cmdtest.WaitFor(t, "the failure is shown", func() bool { return len(askHealth(t, e).Errors) > 0 })
		w.stop(t)
	})

	t.Run("new version is not ready when Discord refuses it", func(t *testing.T) {
		t.Parallel()
		bot := cmdtest.NewGateway()
		bot.StandByFunc = func(context.Context) error { return errors.New("open DM: refused") }
		w := launch(t, cmdtest.NewEnv(t), bot, true)
		if err := w.ended(t); err == nil || !strings.Contains(err.Error(), "open DM") {
			t.Errorf("err=%v", err)
		}
		if len(w.said) != 0 {
			t.Errorf("said %s", <-w.said)
		}
	})

	t.Run("waiting version touches nothing and leaves when stopped", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		path := e.WriteState(t, runningItem)
		bot := cmdtest.NewGateway()
		w := launch(t, e, bot, true)
		w.hear(t, "ready")
		if len(bot.StandByCalls()) != 1 {
			t.Error("ready before Discord was checked")
		}
		time.Sleep(100 * time.Millisecond)
		w.stop(t)
		if got, err := os.ReadFile(path); err != nil || string(got) != runningItem {
			t.Errorf("state=%s err=%v", got, err)
		}
		if len(bot.StartCalls()) != 0 {
			t.Error("started without being told")
		}
	})

	t.Run("leaves after the work ends", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		w, _, finish := serveBusy(t, e, cmdtest.NewGateway())
		w.tell(t, "leave")
		time.Sleep(100 * time.Millisecond)
		if len(w.said) != 0 || len(w.bot.CloseCalls()) != 0 {
			t.Error("left while a job is running")
		}
		finish()
		w.hear(t, "leaving")
		if err := w.ended(t); err != nil {
			t.Error(err)
		}
		if got := w.bot.SendCalls(); len(got) != 1 || !strings.Contains(got[0].Text, "job done") {
			t.Errorf("sent=%+v", got)
		}
	})

	t.Run("stays and catches up when the new version dies", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		w, prompts, finish := serveBusy(t, e, cmdtest.NewGateway())
		w.tell(t, "leave")
		time.Sleep(100 * time.Millisecond)
		w.tell(t, "stay")
		cmdtest.WaitFor(t, "it catches up", func() bool { return len(w.bot.CatchUpCalls()) == 1 })
		finish()
		cmdtest.WaitFor(t, "the job ends", func() bool { return len(w.bot.SendCalls()) == 1 })
		w.dm(t, "51", "second")
		cmdtest.WaitFor(t, "the next request runs", func() bool { return len(w.bot.SendCalls()) == 2 })
		if got := prompts(); !strings.Contains(got, "second") {
			t.Errorf("prompts=%q", got)
		}
		w.stop(t)
	})
}
