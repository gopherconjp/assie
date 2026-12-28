package daemon

//go:generate go tool mimic gen -o gateway_mock_test.go -pkg daemon -skip-ensure . Gateway
//go:generate go tool mimic gen -o runner_mock_test.go -pkg daemon github.com/gopherconjp/assie/internal/app/assistant/ai Runner
//go:generate go tool mimic gen -o machine_mock_test.go -pkg daemon github.com/gopherconjp/assie/internal/app/assistant Machine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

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

const firstDM = "first"

type daemonEnv struct {
	home   string
	state  string
	config string
	bin    string
	runner *RunnerMock
}

func newDaemonEnv(t *testing.T) *daemonEnv {
	t.Helper()
	home, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	e := &daemonEnv{home: home, state: filepath.Join(home, "state"), config: filepath.Join(home, "config.yaml"), bin: os.Args[0], runner: newRunner(home)}
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {workdir: '" + home + "'}\nstate_dir: '" + e.state + "'\n"
	if err := os.WriteFile(e.config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *daemonEnv) paths() config.Paths { return config.Paths{StateDir: e.state} }

func (e *daemonEnv) sockets() map[string]string {
	paths := e.paths()
	return map[string]string{"fetch": paths.FetchSocket(), "query": paths.QuerySocket(), "permission": paths.PermissionSocket()}
}

func (e *daemonEnv) writeState(t *testing.T, body string) string {
	t.Helper()
	if err := os.MkdirAll(e.state, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.state, store.FileName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *daemonEnv) blockingRunner(t *testing.T) (prompts func() string, finish func()) {
	t.Helper()
	log := filepath.Join(e.home, promptsFile)
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	finish = func() { _ = os.WriteFile(filepath.Join(e.home, finishFile), nil, 0o600) }
	t.Cleanup(finish)
	return func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}, finish
}

func (e *daemonEnv) saved(t *testing.T) store.State {
	t.Helper()
	st, err := store.Open(e.state)
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

const runningItem = `{"items":[{"id":1,"status":"running","message_id":"100"}]}`

func writeExecutable(t *testing.T, path string, body []byte) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, body, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func waitJob(t *testing.T, prompts func() string) {
	t.Helper()
	eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), firstDM) })
}

const (
	promptsFile = "prompts"
	finishFile  = "finish"
)

func newRunner(home string) *RunnerMock {
	return &RunnerMock{RunFunc: func(ctx context.Context, req ai.Request) (ai.Result, error) {
		f, err := os.OpenFile(filepath.Join(home, promptsFile), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return ai.Result{}, err
		}
		_, err = fmt.Fprintln(f, req.Prompt)
		if err = errors.Join(err, f.Close()); err != nil {
			return ai.Result{}, err
		}
		for {
			if _, err := os.Stat(filepath.Join(home, finishFile)); err == nil {
				return ai.Result{Text: "job done"}, nil
			}
			select {
			case <-ctx.Done():
				return ai.Result{}, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
	}}
}

func newMachine() *MachineMock {
	return &MachineMock{
		ConfigDirFunc:        func() (string, error) { return "/claude", nil },
		LimitsOnlyFunc:       func(string) (string, error) { return "", nil },
		LimitRulesFunc:       func(string) (ask, deny []string, err error) { return nil, nil, nil },
		WriteHideAccountFunc: func(dir string) (string, error) { return dir, nil },
		AccountEmailFunc:     func() (string, error) { return "", nil },
		KeepCheckoutsFunc:    func(context.Context, string) ([]string, error) { return nil, nil },
	}
}

func newWorkerAdapters(bot Gateway, llm ai.Runner) WorkerAdapters {
	return WorkerAdapters{
		Connect: func(config.Discord, string, *slog.Logger) (Gateway, error) { return bot, nil },
		Runner:  func(string) ai.Runner { return llm },
		Machine: newMachine(),
		ServePermission: func(ctx context.Context, l *socket.Listener, asker approval.Asker, log *slog.Logger) error {
			return socket.ServeText(ctx, l, func(ctx context.Context, req approval.Request) (string, error) {
				d, err := asker.AskPermission(ctx, req)
				return strconv.FormatBool(d.Allow), err
			}, log)
		},
	}
}

func newGatewayMock() *GatewayMock {
	return &GatewayMock{
		StandByFunc:     func(context.Context) error { return nil },
		StartFunc:       func(context.Context, assistant.Inbox, assistant.OwnerActions) error { return nil },
		CatchUpFunc:     func(context.Context) {},
		CloseFunc:       func() error { return nil },
		ChannelNameFunc: func(string) string { return "" },
		ServeFetchFunc: func(ctx context.Context, l *socket.Listener) error {
			return socket.ServeText(ctx, l, func(context.Context, map[string]any) (string, error) { return "", nil }, slog.New(slog.DiscardHandler))
		},
		AskPermissionFunc: func(context.Context, approval.Request) (approval.Decision, error) {
			return approval.Decision{Allow: true}, nil
		},
		UpdateItemFunc: func(context.Context, store.Item) error { return nil },
		SendFunc:       func(context.Context, talk.Place, string, string) error { return nil },
		AckFunc:        func(context.Context, talk.Place, string) error { return nil },
		ShowTypingFunc: func(context.Context, talk.Place) error { return nil },
	}
}

type served struct {
	bot  *GatewayMock
	in   *io.PipeWriter
	said chan string
	done chan error
}

func (e *daemonEnv) serve(t *testing.T, bot *GatewayMock, check bool) *served {
	t.Helper()
	cfg, err := config.Load(e.config)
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
	opts := WorkerOptions{Config: e.config, StateDir: e.state, Self: e.bin, Check: check}
	go func() {
		err := serve(ctx, cfg, "dummy", opts, newWorkerAdapters(bot, e.runner), link, slog.New(failures), failures)
		_ = out.Close()
		w.done <- err
	}()
	t.Cleanup(func() { _ = tell.Close() })
	return w
}

func (e *daemonEnv) serveReady(t *testing.T, bot *GatewayMock) *served {
	t.Helper()
	w := e.serve(t, bot, false)
	w.hear(t, "ready")
	w.tell(t, "start")
	w.hear(t, "serving")
	return w
}

func (e *daemonEnv) serveBusy(t *testing.T, bot *GatewayMock) (w *served, prompts func() string, finish func()) {
	t.Helper()
	prompts, finish = e.blockingRunner(t)
	w = e.serveReady(t, bot)
	w.dm(t, "50", firstDM)
	waitJob(t, prompts)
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

func (e *daemonEnv) failToStart(t *testing.T, bot *GatewayMock) string {
	t.Helper()
	w := e.serve(t, bot, false)
	w.hear(t, "ready")
	w.tell(t, "start")
	err := w.ended(t)
	if err == nil {
		t.Fatal("must fail")
	}
	return err.Error()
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
				e := newDaemonEnv(t)
				if err := os.WriteFile(filepath.Join(e.home, "env"), []byte(c.env), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("DISCORD_TOKEN", c.token)
				t.Setenv(config.StateDirEnv, "")
				cfg, token, err := prepare(WorkerOptions{Config: filepath.Join(e.home, c.config), StateDir: filepath.Join(e.home, c.state)})
				if cfg != nil || token != "" || err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("cfg=%+v token=%q err=%v", cfg, token, err)
				}
			})
		}
	})

	t.Run("hides the tokens and hands over the state dir", func(t *testing.T) {
		e := newDaemonEnv(t)
		t.Setenv("DISCORD_TOKEN", "dummy")
		t.Setenv(config.WatchClientSecretEnv, "secret")
		t.Setenv(config.StateDirEnv, "")
		cfg, token, err := prepare(WorkerOptions{Config: e.config, StateDir: e.state})
		if err != nil || cfg.StateDir != e.state || token != "dummy" {
			t.Errorf("cfg=%+v token=%q err=%v", cfg, token, err)
		}
		if got := os.Getenv("DISCORD_TOKEN") + os.Getenv(config.WatchClientSecretEnv); got != "" {
			t.Errorf("left %q", got)
		}
		if got := os.Getenv(config.StateDirEnv); got != e.state {
			t.Errorf("state dir=%q", got)
		}
	})
}

func Test_serve(t *testing.T) {
	t.Parallel()
	t.Run("unreadable state stops it before it connects", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		e.writeState(t, "{")
		adapters := WorkerAdapters{Connect: func(config.Discord, string, *slog.Logger) (Gateway, error) {
			t.Error("connected")
			return nil, errors.New("connected")
		}}
		if err := serve(t.Context(), &config.Config{Paths: e.paths()}, "", WorkerOptions{}, adapters, nil, nil, nil); !errors.Is(err, store.ErrUnreadable) {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("fails when a socket cannot open", func(t *testing.T) {
		t.Parallel()
		for _, name := range []string{"fetch", "query", "permission"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e := newDaemonEnv(t)
				path := e.sockets()[name]
				if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o700); err != nil {
					t.Fatal(err)
				}
				bot := newGatewayMock()
				if err := e.failToStart(t, bot); !strings.Contains(err, name+" socket: ") || !strings.Contains(err, path) {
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
		e := newDaemonEnv(t)
		bot := newGatewayMock()
		bot.StartFunc = func(context.Context, assistant.Inbox, assistant.OwnerActions) error {
			return errors.New("unreachable")
		}
		if err := e.failToStart(t, bot); !strings.Contains(err, "unreachable") {
			t.Errorf("err=%s", err)
		}
		for name, path := range e.sockets() {
			if _, err := os.Stat(path); err == nil {
				t.Errorf("%s socket is left behind", name)
			}
		}
	})

	t.Run("fails when recovery cannot be saved", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		blocker := e.writeState(t, runningItem) + ".tmp"
		if err := os.Mkdir(blocker, 0o700); err != nil {
			t.Fatal(err)
		}
		bot := newGatewayMock()
		if err := e.failToStart(t, bot); !strings.Contains(err, "復旧できませんでした") || !strings.Contains(err, blocker) {
			t.Errorf("err=%s", err)
		}
		if len(bot.StartCalls()) != 0 {
			t.Error("reached Discord")
		}
	})

	t.Run("recovers before it reaches Discord", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		path := e.writeState(t, runningItem)
		var state []byte
		bot := newGatewayMock()
		bot.StartFunc = func(context.Context, assistant.Inbox, assistant.OwnerActions) error {
			state, _ = os.ReadFile(path)
			return errors.New("unreachable")
		}
		e.failToStart(t, bot)
		if !strings.Contains(string(state), `"status": "failed"`) {
			t.Errorf("state at the start: %s", state)
		}
	})

	t.Run("stops with idle connections", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		w := e.serveReady(t, newGatewayMock())
		for name, path := range e.sockets() {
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
		e := newDaemonEnv(t)
		blocker := filepath.Join(e.state, store.FileName+".tmp")
		e.runner.RunFunc = func(context.Context, ai.Request) (ai.Result, error) {
			return ai.Result{Text: "job done", SessionID: "s1"}, os.Mkdir(blocker, 0o700)
		}
		w := e.serveReady(t, newGatewayMock())
		w.dm(t, "50", "go")
		eventually(t, "the job ends", func() bool { return len(w.bot.SendCalls()) > 0 })
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		w.stop(t)
		if got := e.saved(t).Sessions[""]; got != "s1" {
			t.Errorf("session=%q", got)
		}
	})

	t.Run("sockets serve the running job until it ends", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		bot := newGatewayMock()
		bot.CloseFunc = func() error {
			if sent := bot.SendCalls(); len(sent) != 1 || !strings.Contains(sent[0].Text, "job done") {
				t.Errorf("sent before Discord was closed: %+v", sent)
			}
			return nil
		}
		w, _, finish := e.serveBusy(t, bot)
		w.tell(t, "stop")
		<-bot.StartCalls()[0].Ctx.Done()
		time.Sleep(50 * time.Millisecond)

		paths := e.paths()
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
		e := newDaemonEnv(t)
		e.runner.RunFunc = func(context.Context, ai.Request) (ai.Result, error) { return ai.Result{}, errors.New("no claude") }
		w := e.serveReady(t, newGatewayMock())
		path := e.paths().QuerySocket()
		h, err := askHealth(t.Context(), path)
		if err != nil || h == nil || h.Version == "" || h.SupervisorVersion != "v0" || h.StartedAt.IsZero() {
			t.Errorf("health=%+v err=%v", h, err)
		}
		w.dm(t, "50", "失敗する")
		eventually(t, "the failure is shown", func() bool {
			h, err := askHealth(t.Context(), path)
			return err == nil && h != nil && len(h.Errors) > 0
		})
		w.stop(t)
	})

	t.Run("new version is not ready when Discord refuses it", func(t *testing.T) {
		t.Parallel()
		bot := newGatewayMock()
		bot.StandByFunc = func(context.Context) error { return errors.New("open DM: refused") }
		w := newDaemonEnv(t).serve(t, bot, true)
		if err := w.ended(t); err == nil || !strings.Contains(err.Error(), "open DM") {
			t.Errorf("err=%v", err)
		}
		if len(w.said) != 0 {
			t.Errorf("said %s", <-w.said)
		}
	})

	t.Run("waiting version touches nothing and leaves when stopped", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		path := e.writeState(t, runningItem)
		bot := newGatewayMock()
		w := e.serve(t, bot, true)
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
		e := newDaemonEnv(t)
		w, _, finish := e.serveBusy(t, newGatewayMock())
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
		e := newDaemonEnv(t)
		w, prompts, finish := e.serveBusy(t, newGatewayMock())
		w.tell(t, "leave")
		time.Sleep(100 * time.Millisecond)
		w.tell(t, "stay")
		eventually(t, "it catches up", func() bool { return len(w.bot.CatchUpCalls()) == 1 })
		finish()
		eventually(t, "the job ends", func() bool { return len(w.bot.SendCalls()) == 1 })
		w.dm(t, "51", "second")
		eventually(t, "the next request runs", func() bool { return len(w.bot.SendCalls()) == 2 })
		if got := prompts(); !strings.Contains(got, "second") {
			t.Errorf("prompts=%q", got)
		}
		w.stop(t)
	})
}
