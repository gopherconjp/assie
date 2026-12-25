package daemon_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/daemon"
	"github.com/gopherconjp/assie/internal/discordbot"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

func TestMain(m *testing.M) {
	if url := os.Getenv(fakeDiscordEnv); url != "" {
		runAgainstFakeDiscord(url)
		return
	}
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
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
	writeExecutable(t, e.claude, []byte(script))
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	discord.say("50", "go")
	select {
	case <-discord.posts:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not end")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	d.stop(t, syscall.SIGTERM)
	if got := e.saved(t).Sessions[""]; got != "s1" {
		t.Errorf("session=%q", got)
	}
}

var allowButton = regexp.MustCompile(`"custom_id":"(perm:[^"]*:allow)"`)

func TestSocketsServeTheRunningJobUntilItEnds(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	started, finish := filepath.Join(e.home, "started"), filepath.Join(e.home, "finish")
	script := "#!/bin/sh\n: > '" + started + "'\nwhile [ ! -e '" + finish + "' ]; do sleep 0.05; done\necho '{\"type\":\"result\",\"result\":\"job done\"}'\n"
	writeExecutable(t, e.claude, []byte(script))
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	t.Cleanup(func() { _ = os.WriteFile(finish, nil, 0o600) })
	discord.say("50", "go")
	eventually(t, "the job starts", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})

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
	s := e.saved(t)
	if len(s.Gaps) != 1 || !s.Gaps[0].From.Equal(from) || time.Since(s.Gaps[0].Until) > time.Minute || s.AliveAt.Before(s.Gaps[0].Until) {
		t.Errorf("alive=%v gaps=%+v", s.AliveAt, s.Gaps)
	}
}

func TestGapIsMeasuredFromTheKeptState(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	from := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	path := e.writeState(t, `{"items":"broken","alive_at":"`+time.Now().UTC().Format(time.RFC3339)+`"}`)
	if err := os.WriteFile(path+".previous", []byte(`{"alive_at":"`+from.Format(time.RFC3339)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.startReady(t, newFakeDiscord(t)).stop(t, syscall.SIGTERM)
	if got := e.saved(t).Gaps; len(got) != 1 || !got[0].From.Equal(from) {
		t.Errorf("gaps=%v", got)
	}
}

func TestRunningDaemonAnswersItsHealth(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	h, err := daemon.AskHealth(t.Context(), config.Paths{StateDir: e.state}.QuerySocket())
	if err != nil || h == nil || h.Version == "" || h.SupervisorVersion == "" || h.StartedAt.IsZero() {
		t.Errorf("health=%+v err=%v", h, err)
	}
	discord.say("50", "claude がないので失敗する")
	eventually(t, "the failure is shown", func() bool {
		h, err := daemon.AskHealth(t.Context(), config.Paths{StateDir: e.state}.QuerySocket())
		return err == nil && h != nil && len(h.Errors) > 0
	})
	d.stop(t, syscall.SIGTERM)
}

func TestFirstStartDoesNotRunOldDMs(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	prompts, finish := e.blockingClaude(t, false)
	finish()
	discord := newFakeDiscord(t)
	discord.lastUnknown.Store(true)
	discord.history.Store("[" + dm("50", "old") + "]")
	d := e.startReady(t, discord)
	discord.say("9000000000000000000", "new")
	eventually(t, "the new request runs", func() bool { return strings.Contains(prompts(), "new") })
	if strings.Contains(prompts(), "old") {
		t.Errorf("prompts=%q", prompts())
	}
	d.stop(t, syscall.SIGTERM)
}

func TestDaemonStartsFromTheKeptStateWhenTheLatestIsUnreadable(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	path := e.writeState(t, `{"items":"broken"}`)
	if err := os.WriteFile(path+".previous", []byte(waitingItem()), 0o600); err != nil {
		t.Fatal(err)
	}
	d := e.startReady(t, newFakeDiscord(t))
	if got := e.ask(t, agent.QueryBoard); !strings.Contains(got, `"id": 1`) {
		t.Errorf("board=%s", got)
	}
	if s, ok := e.deployStatus(); !ok || s.State != supervisor.Failed || !strings.Contains(s.Error, "控えに戻しました") {
		t.Errorf("deploy=%+v", s)
	}
	if _, err := os.Stat(path + ".previous"); !os.IsNotExist(err) {
		t.Errorf("the copy is left behind: %v", err)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestDaemonWaitsForReadyBeforeItHandlesMessages(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	e.writeState(t, waitingItem())
	prompts, finish := e.blockingClaude(t, false)
	finish()
	discord := newFakeDiscord(t)
	discord.invalid.Store(dmEvent("50", "early"))
	d := e.startReady(t, discord)
	eventually(t, "the early request runs", func() bool { return strings.Contains(prompts(), "early") })
	d.stop(t, syscall.SIGTERM)
}
