package daemon_test

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/cli"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/daemon"
	"github.com/gopherconjp/assie/internal/discordbot"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/store"
)

const fakeDiscordEnv = "ASSIE_TEST_DISCORD"

func runAgainstFakeDiscord(url string) {
	discordgo.EndpointAPI = url + "/"
	discordgo.EndpointUsers = url + "/users/"
	discordgo.EndpointGuilds = url + "/guilds/"
	discordgo.EndpointChannels = url + "/channels/"
	discordgo.EndpointGateway = url + "/gateway"
	os.Exit(cli.Run())
}

type fakeDiscord struct {
	url         string
	requests    atomic.Int64
	connections atomic.Int64
	history     atomic.Value
	refuseDM    atomic.Bool
	lastUnknown atomic.Bool
	invalid     atomic.Value
	events      chan string
	posts       chan string
	talk        atomic.Value
	stalled     chan struct{}

	mu        sync.Mutex
	conns     map[int64]*websocket.Conn
	callbacks []string
	onClose   func(n int64)
}

func (f *fakeDiscord) to(n int64, ev string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	conn := f.conns[n]
	return conn != nil && conn.WriteMessage(websocket.TextMessage, []byte(ev)) == nil
}

func (f *fakeDiscord) live() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.conns))
}

func (f *fakeDiscord) broadcast(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case ev := <-f.events:
			for sent := false; !sent; time.Sleep(time.Millisecond) {
				select {
				case <-done:
					return
				default:
				}
				for _, n := range f.live() {
					sent = f.to(n, ev) || sent
				}
			}
		}
	}
}

func (f *fakeDiscord) answered() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.callbacks)
}

func newFakeDiscord(t *testing.T) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{events: make(chan string, 10), posts: make(chan string, 100), conns: map[int64]*websocket.Conn{}}
	f.history.Store(`[]`)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users/@me/channels", func(w http.ResponseWriter, _ *http.Request) {
		if f.refuseDM.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if f.lastUnknown.Load() {
			_, _ = io.WriteString(w, `{"id":"1","last_message_id":null}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"1","last_message_id":"1"}`)
	})
	mux.HandleFunc("GET /channels/9", func(w http.ResponseWriter, _ *http.Request) {
		if f.stalled != nil {
			<-f.stalled
		}
		_, _ = io.WriteString(w, `{"id":"9","guild_id":"3","name":"general"}`)
	})
	mux.HandleFunc("GET /channels/9/messages", func(w http.ResponseWriter, _ *http.Request) {
		var messages []string
		ids, _ := f.talk.Load().([]string)
		for _, id := range ids {
			messages = append(messages, talk(id))
		}
		_, _ = io.WriteString(w, "["+strings.Join(messages, ",")+"]")
	})
	mux.HandleFunc("GET /guilds/3/channels", func(w http.ResponseWriter, _ *http.Request) {
		ids, ok := f.talk.Load().([]string)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `[{"id":"9","guild_id":"3","name":"general","type":0,"last_message_id":"`+ids[0]+`"}]`)
	})
	mux.HandleFunc("GET /channels/1/messages", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, f.history.Load().(string))
	})
	mux.HandleFunc("POST /channels/1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.posts <- string(body)
		_, _ = io.WriteString(w, `{"id":"100","channel_id":"1"}`)
	})
	mux.HandleFunc("GET /gateway", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"url":"ws://`+r.Host+`/ws"}`)
	})
	mux.HandleFunc("GET /ws/", func(w http.ResponseWriter, r *http.Request) {
		var up websocket.Upgrader
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		n := f.connections.Add(1)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		_, _, _ = conn.ReadMessage()
		if ev, ok := f.invalid.Load().(string); ok {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":9,"d":false}`))
			_, _, _ = conn.ReadMessage()
			_ = conn.WriteMessage(websocket.TextMessage, []byte(ev))
			time.Sleep(300 * time.Millisecond)
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"s","user":{"id":"2","username":"bot"}}}`))
		f.mu.Lock()
		f.conns[n] = conn
		f.mu.Unlock()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				break
			}
		}
		f.mu.Lock()
		delete(f.conns, n)
		onClose := f.onClose
		f.mu.Unlock()
		if onClose != nil {
			onClose(n)
		}
	})
	mux.HandleFunc("POST /interactions/{id}/{token}/callback", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		again := slices.Contains(f.callbacks, r.PathValue("id"))
		f.callbacks = append(f.callbacks, r.PathValue("id"))
		if again {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":40060,"message":"Interaction has already been acknowledged."}`)
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	done := make(chan struct{})
	t.Cleanup(func() { close(done); srv.Close() })
	go f.broadcast(done)
	f.url = srv.URL
	return f
}

type daemonEnv struct {
	home   string
	state  string
	config string
	claude string
	bin    string
}

func newDaemonEnv(t *testing.T) *daemonEnv {
	t.Helper()
	home, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	e := &daemonEnv{home: home, state: filepath.Join(home, "state"), config: filepath.Join(home, "config.yaml"), claude: filepath.Join(home, "claude"), bin: os.Args[0]}
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {bin: '" + e.claude + "', workdir: '" + home + "'}\nstate_dir: '" + e.state + "'\n"
	if err := os.WriteFile(e.config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

type process struct {
	cmd    *exec.Cmd
	stderr bytes.Buffer
	done   chan error
}

func (e *daemonEnv) launch(t *testing.T, discord *fakeDiscord) *process {
	t.Helper()
	d := &process{cmd: exec.CommandContext(t.Context(), e.bin, "daemon", "--config", e.config), done: make(chan error, 1)}
	d.cmd.Env = append(os.Environ(),
		"HOME="+e.home, "XDG_CONFIG_HOME="+e.home, config.StateDirEnv+"="+e.state,
		"DISCORD_TOKEN=dummy", fakeDiscordEnv+"="+discord.url)
	d.cmd.Stderr = &d.stderr
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { d.done <- d.cmd.Wait() }()
	return d
}

func (e *daemonEnv) startReady(t *testing.T, discord *fakeDiscord) *process {
	t.Helper()
	d := e.launch(t, discord)
	deadline := time.After(30 * time.Second)
	for {
		select {
		case err := <-d.done:
			t.Fatalf("daemon exited before serving: %v\n%s", err, d.stderr.String())
		case <-deadline:
			t.Fatal("daemon did not start serving")
		case <-time.After(50 * time.Millisecond):
		}
		if e.serving(t) {
			return d
		}
	}
}

func (e *daemonEnv) serving(t *testing.T) bool {
	t.Helper()
	paths := config.Paths{StateDir: e.state}
	for _, path := range []string{paths.FetchSocket(), paths.PermissionSocket()} {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	return agent.Ask(t.Context(), paths.QuerySocket(), agent.Query{Name: agent.QueryStatus}, io.Discard) == nil
}

func (d *process) signal(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := d.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

func (d *process) stop(t *testing.T, sig os.Signal) {
	t.Helper()
	d.signal(t, sig)
	d.waitStopped(t, sig)
}

func (d *process) waitStopped(t *testing.T, sig os.Signal) {
	t.Helper()
	select {
	case err := <-d.done:
		if sig == syscall.SIGTERM && err != nil {
			t.Errorf("daemon stopped with %v\n%s", err, d.stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("daemon did not stop on %v", sig)
	}
}

func TestSecondDaemonLeavesTheFirstAlone(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	first := e.startReady(t, newFakeDiscord(t))

	discord := newFakeDiscord(t)
	second := e.launch(t, discord)
	select {
	case err := <-second.done:
		if err == nil {
			t.Error("second daemon exited without an error")
		}
		if out := second.stderr.String(); !strings.Contains(out, "すでに動いています") || !strings.Contains(out, e.state) {
			t.Errorf("second daemon said %q", out)
		}
	case <-time.After(3 * time.Second):
		t.Error("second daemon kept running")
		second.stop(t, syscall.SIGTERM)
	}

	if got := discord.requests.Load(); got != 0 {
		t.Errorf("second daemon sent %d requests to Discord", got)
	}
	if !e.serving(t) {
		t.Error("first daemon is unreachable after the second one")
	}
	first.stop(t, syscall.SIGTERM)
}

func TestDaemonRestarts(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			for range 3 {
				e.startReady(t, newFakeDiscord(t)).stop(t, sig)
			}
		})
	}
}

func (d *process) waitFailed(t *testing.T) {
	t.Helper()
	select {
	case err := <-d.done:
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
			t.Errorf("daemon exited with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon kept running")
	}
}

func (e *daemonEnv) sockets() map[string]string {
	paths := config.Paths{StateDir: e.state}
	return map[string]string{"fetch": paths.FetchSocket(), "query": paths.QuerySocket(), "permission": paths.PermissionSocket()}
}

func TestDaemonFailsWhenASocketCannotOpen(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"fetch", "query", "permission"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			path := e.sockets()[name]
			if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o700); err != nil {
				t.Fatal(err)
			}
			discord := newFakeDiscord(t)
			d := e.launch(t, discord)
			d.waitFailed(t)
			if out := d.stderr.String(); !strings.Contains(out, name+" socket: ") || !strings.Contains(out, path) {
				t.Errorf("daemon said %q", out)
			}
			if got := discord.requests.Load(); got != 0 {
				t.Errorf("daemon sent %d requests to Discord", got)
			}
		})
	}
}

func TestDaemonFailsWhenDiscordIsUnreachable(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	d := e.launch(t, &fakeDiscord{url: "http://127.0.0.1:1"})
	d.waitFailed(t)
	for name, path := range e.sockets() {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s socket is left behind", name)
		}
	}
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

const runningItem = `{"items":[{"id":1,"status":"running","message_id":"100"}]}`

func TestDaemonFailsWhenRecoveryCannotBeSaved(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	blocker := e.writeState(t, runningItem) + ".tmp"
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	discord := newFakeDiscord(t)
	d := e.launch(t, discord)
	d.waitFailed(t)
	if out := d.stderr.String(); !strings.Contains(out, "復旧できませんでした") || !strings.Contains(out, blocker) {
		t.Errorf("daemon said %q", out)
	}
	if got := discord.requests.Load(); got != 0 {
		t.Errorf("daemon sent %d requests to Discord", got)
	}
}

func TestDaemonRecoversBeforeItReachesDiscord(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	path := e.writeState(t, runningItem)
	seen := make(chan string, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		b, _ := os.ReadFile(path)
		seen <- string(b)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	e.launch(t, &fakeDiscord{url: srv.URL}).waitFailed(t)
	select {
	case state := <-seen:
		if !strings.Contains(state, `"status": "failed"`) {
			t.Errorf("state at the first request: %s", state)
		}
	default:
		t.Error("daemon did not reach Discord")
	}
}

func TestDaemonStopsWithIdleConnections(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	d := e.startReady(t, newFakeDiscord(t))
	for name, path := range e.sockets() {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer func() { _ = conn.Close() }()
	}
	d.stop(t, syscall.SIGTERM)
}

func TestDaemonSavesUnsavedStateBeforeItStops(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	blocker := filepath.Join(e.state, store.FileName+".tmp")
	script := "#!/bin/sh\nmkdir '" + blocker + "'\necho '{\"type\":\"result\",\"result\":\"job done\",\"session_id\":\"s1\"}'\n"
	if err := os.WriteFile(e.claude, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	discord.events <- `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"50","channel_id":"1","content":"go","author":{"id":"4"}}}`
	select {
	case <-discord.posts:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not end")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	d.stop(t, syscall.SIGTERM)
	st, err := store.Open(e.state)
	if err != nil {
		t.Fatal(err)
	}
	st.View(func(s store.State) {
		if got := s.Sessions[""]; got != "s1" {
			t.Errorf("session=%q", got)
		}
	})
}

var allowButton = regexp.MustCompile(`"custom_id":"(perm:[^"]*:allow)"`)

func TestSocketsServeTheRunningJobUntilItEnds(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	started, finish := filepath.Join(e.home, "started"), filepath.Join(e.home, "finish")
	script := "#!/bin/sh\n: > '" + started + "'\nwhile [ ! -e '" + finish + "' ]; do sleep 0.05; done\necho '{\"type\":\"result\",\"result\":\"job done\"}'\n"
	if err := os.WriteFile(e.claude, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	t.Cleanup(func() { _ = os.WriteFile(finish, nil, 0o600) })
	discord.events <- `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"50","channel_id":"1","content":"go","author":{"id":"4"}}}`
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the job did not start")
		}
	}

	d.signal(t, syscall.SIGTERM)
	time.Sleep(300 * time.Millisecond)

	paths := config.Paths{StateDir: e.state}
	if err := agent.Ask(t.Context(), paths.QuerySocket(), agent.Query{Name: agent.QueryStatus}, io.Discard); err != nil {
		t.Errorf("query while stopping: %v", err)
	}
	if err := discordbot.Fetch(t.Context(), paths.FetchSocket(), "9", 1, io.Discard); err != nil {
		t.Errorf("fetch while stopping: %v", err)
	}
	if got := askPermission(t, paths.PermissionSocket(), discord); !strings.Contains(got, `\"behavior\":\"allow\"`) {
		t.Errorf("permission while stopping: %s", got)
	}
	select {
	case err := <-d.done:
		t.Fatalf("daemon stopped before the job ended: %v", err)
	default:
	}

	if err := os.WriteFile(finish, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.waitStopped(t, syscall.SIGTERM)
	select {
	case post := <-discord.posts:
		if !strings.Contains(post, "job done") {
			t.Errorf("posted %s", post)
		}
	default:
		t.Error("the result was not sent before Discord was closed")
	}
}

func askPermission(t *testing.T, path string, discord *fakeDiscord) string {
	t.Helper()
	replied := make(chan string, 1)
	go func() {
		var out bytes.Buffer
		in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"approve","arguments":{"tool_name":"Bash","input":{"command":"true"}}}}`)
		_ = permission.ServeMCP(t.Context(), in, &out, path, "DM の会話")
		replied <- out.String()
	}()
	select {
	case post := <-discord.posts:
		button := allowButton.FindStringSubmatch(post)
		if button == nil {
			t.Fatalf("no allow button in %s", post)
		}
		discord.events <- pressEvent("60", button[1])
		return <-replied
	case got := <-replied:
		return got
	}
}

func TestDaemonRecordsHowLongItWasStopped(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	from := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	e.writeState(t, `{"alive_at":"`+from.Format(time.RFC3339)+`"}`)
	for range 2 {
		e.startReady(t, newFakeDiscord(t)).stop(t, syscall.SIGTERM)
	}
	st, err := store.Open(e.state)
	if err != nil {
		t.Fatal(err)
	}
	st.View(func(s store.State) {
		if len(s.Gaps) != 1 || !s.Gaps[0].From.Equal(from) || time.Since(s.Gaps[0].Until) > time.Minute || s.AliveAt.Before(s.Gaps[0].Until) {
			t.Errorf("alive=%v gaps=%+v", s.AliveAt, s.Gaps)
		}
	})
}

func TestWorkerRefusesAChangedStateDir(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	cmd := exec.CommandContext(t.Context(), e.bin, daemon.WorkerCommand, "--config", e.config, "--state-dir", e.state+"-old", "--self", e.bin, "--check")
	cmd.Env = append(os.Environ(), "HOME="+e.home, "XDG_CONFIG_HOME="+e.home, config.StateDirEnv+"="+e.state,
		"DISCORD_TOKEN=dummy", fakeDiscordEnv+"="+newFakeDiscord(t).url)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	timer := time.AfterFunc(10*time.Second, func() { _ = stdin.Close() })
	defer timer.Stop()
	out, err := cmd.Output()
	if err == nil || !strings.Contains(string(out), `"type":"failed"`) || !strings.Contains(string(out), "state_dir") {
		t.Errorf("err=%v out=%s", err, out)
	}
}

func TestRunningDaemonAnswersItsHealth(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	h, err := daemon.AskHealth(t.Context(), filepath.Join(e.state, "query.sock"))
	if err != nil || h == nil || h.Version == "" || h.SupervisorVersion == "" || h.StartedAt.IsZero() {
		t.Errorf("health=%+v err=%v", h, err)
	}
	discord.say("50", "claude がないので失敗する")
	eventually(t, "the failure is shown", func() bool {
		h, err := daemon.AskHealth(t.Context(), filepath.Join(e.state, "query.sock"))
		return err == nil && h != nil && len(h.Errors) > 0
	})
	d.stop(t, syscall.SIGTERM)
}
