package cmdtest

//go:generate go tool mimic gen -o gateway_mock.go -pkg cmdtest -skip-ensure github.com/gopherconjp/assie/cmd/worker Gateway
//go:generate go tool mimic gen -o runner_mock.go -pkg cmdtest github.com/gopherconjp/assie/internal/app/assistant/ai Runner
//go:generate go tool mimic gen -o machine_mock.go -pkg cmdtest github.com/gopherconjp/assie/internal/app/assistant Machine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/approval"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

const FirstDM = "first"

type Env struct {
	Home   string
	State  string
	Config string
	Bin    string
	Runner *RunnerMock
}

func NewEnv(t *testing.T) *Env {
	t.Helper()
	home, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	e := &Env{Home: home, State: filepath.Join(home, "state"), Config: filepath.Join(home, "config.yaml"), Bin: os.Args[0], Runner: NewRunner(home)}
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {workdir: '" + home + "'}\nstate_dir: '" + e.State + "'\n"
	if err := os.WriteFile(e.Config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *Env) Paths() config.Paths { return config.Paths{StateDir: e.State} }

func (e *Env) WriteState(t *testing.T, body string) string {
	t.Helper()
	if err := os.MkdirAll(e.State, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.State, store.FileName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *Env) BlockingRunner(t *testing.T) (prompts func() string, finish func()) {
	t.Helper()
	log := filepath.Join(e.Home, promptsFile)
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	finish = func() { _ = os.WriteFile(filepath.Join(e.Home, finishFile), nil, 0o600) }
	t.Cleanup(finish)
	return func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}, finish
}

func (e *Env) Saved(t *testing.T) store.State {
	t.Helper()
	st, err := store.Open(e.State)
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

func WaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func WaitJob(t *testing.T, prompts func() string) {
	t.Helper()
	WaitFor(t, "the job starts", func() bool { return strings.Contains(prompts(), FirstDM) })
}

const (
	promptsFile = "prompts"
	finishFile  = "finish"
)

func NewRunner(home string) *RunnerMock {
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

func NewMachine() *MachineMock {
	return &MachineMock{
		ConfigDirFunc:        func() (string, error) { return "/claude", nil },
		LimitsOnlyFunc:       func(string) (string, error) { return "", nil },
		LimitRulesFunc:       func(string) (ask, deny []string, err error) { return nil, nil, nil },
		WriteHideAccountFunc: func(dir string) (string, error) { return dir, nil },
		AccountEmailFunc:     func() (string, error) { return "", nil },
		KeepCheckoutsFunc:    func(context.Context, string) ([]string, error) { return nil, nil },
	}
}

func ServePermission(ctx context.Context, l *socket.Listener, asker approval.Asker, log *slog.Logger) error {
	return socket.ServeText(ctx, l, func(ctx context.Context, req approval.Request) (string, error) {
		d, err := asker.AskPermission(ctx, req)
		return strconv.FormatBool(d.Allow), err
	}, log)
}

func NewGateway() *GatewayMock {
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

func Isolate(m *testing.M) int {
	home, err := os.MkdirTemp("", "assie-home")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), config.StateDirEnv: filepath.Join(home, "state")} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}
