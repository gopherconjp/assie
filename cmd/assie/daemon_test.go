package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/config"
)

const fakeDiscordEnv = "ASSIE_TEST_DISCORD"

func runAgainstFakeDiscord(url string) {
	discordgo.EndpointUsers = url + "/users/"
	discordgo.EndpointGuilds = url + "/guilds/"
	discordgo.EndpointChannels = url + "/channels/"
	discordgo.EndpointGateway = url + "/gateway"
	main()
}

type fakeDiscord struct {
	url      string
	requests atomic.Int64
}

func newFakeDiscord(t *testing.T) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users/@me/channels", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id":"1"}`)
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
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		_, _, _ = conn.ReadMessage()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"s","user":{"id":"2","username":"bot"}}}`))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

type daemonEnv struct {
	home   string
	state  string
	config string
}

func newDaemonEnv(t *testing.T) *daemonEnv {
	t.Helper()
	home, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	e := &daemonEnv{home: home, state: filepath.Join(home, "state"), config: filepath.Join(home, "config.yaml")}
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {bin: 'false', workdir: '" + home + "'}\nstate_dir: '" + e.state + "'\n"
	if err := os.WriteFile(e.config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

type daemon struct {
	cmd    *exec.Cmd
	stderr bytes.Buffer
	done   chan error
}

func (e *daemonEnv) launch(t *testing.T, discord *fakeDiscord) *daemon {
	t.Helper()
	d := &daemon{cmd: exec.CommandContext(t.Context(), os.Args[0], "daemon", "--config", e.config), done: make(chan error, 1)}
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

func (e *daemonEnv) startReady(t *testing.T) *daemon {
	t.Helper()
	d := e.launch(t, newFakeDiscord(t))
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

func (d *daemon) stop(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := d.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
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
	first := e.startReady(t)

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
				e.startReady(t).stop(t, sig)
			}
		})
	}
}
