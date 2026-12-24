package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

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

func newInstalledEnv(t *testing.T) *daemonEnv {
	t.Helper()
	e := newDaemonEnv(t)
	body, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e.bin = filepath.Join(e.home, "assie")
	writeExecutable(t, e.bin, body)
	return e
}

func (e *daemonEnv) ask(t *testing.T, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := agent.Ask(t.Context(), config.Paths{StateDir: e.state}.QuerySocket(), agent.Query{Name: name}, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out.String()
}

func (e *daemonEnv) deployStatus() (supervisor.Deploy, bool) {
	var out bytes.Buffer
	if err := agent.Ask(context.Background(), config.Paths{StateDir: e.state}.QuerySocket(), agent.Query{Name: agent.QueryStatus}, &out); err != nil {
		return supervisor.Deploy{}, false
	}
	var s struct {
		Deploy supervisor.Deploy `json:"deploy"`
	}
	return s.Deploy, json.Unmarshal(out.Bytes(), &s) == nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func dm(id, text string) string {
	return `{"id":"` + id + `","channel_id":"1","content":"` + text + `","author":{"id":"4"}}`
}

func (f *fakeDiscord) say(id, text string) {
	f.events <- dmEvent(id, text)
}

func dmEvent(id, text string) string {
	return `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":` + dm(id, text) + `}`
}

func (e *daemonEnv) startBusy(t *testing.T, discord *fakeDiscord, prompts func() string) *daemon {
	t.Helper()
	d := e.startReady(t, discord)
	discord.say("50", "first")
	eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), "first") })
	return d
}

func (e *daemonEnv) blockingClaude(t *testing.T, takes bool) (prompts func() string, finish func()) {
	t.Helper()
	log, done := filepath.Join(e.home, "prompts"), filepath.Join(e.home, "finish")
	take, rest := "", ""
	if takes {
		take = "exec 3<&0\nwhile read -r line <&3; do printf '%s\\n' \"$line\" >> '" + log + "'; printf '{\"isReplay\":true,%s\\n' \"${line#?}\"; done &\n"
		rest = "wait\n"
	}
	writeExecutable(t, e.claude, []byte("#!/bin/sh\nread -r line\nprintf '%s\\n' \"$line\" >> '"+log+"'\ncase \"$line\" in '{'*) ;; *) cat >> '"+log+"' ;; esac\n"+take+
		"while [ ! -e '"+done+"' ]; do sleep 0.05; done\necho '{\"type\":\"result\",\"result\":\"job done\"}'\n"+rest))
	finish = func() { _ = os.WriteFile(done, nil, 0o600) }
	t.Cleanup(finish)
	return func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}, finish
}

func TestDeployWaitsForTheWorkAndPicksUpWhatArrivedInBetween(t *testing.T) {
	t.Parallel()
	for name, takes := range map[string]bool{"handed over": true, "queued again": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInstalledEnv(t)
			prompts, finish := e.blockingClaude(t, takes)
			discord := newFakeDiscord(t)
			d := e.startBusy(t, discord, prompts)

			e.waitForDeploy(t, discord)
			discord.say("51", "second")
			if takes {
				eventually(t, "the running job takes the DM", func() bool { return strings.Contains(prompts(), "second") })
			}
			time.Sleep(300 * time.Millisecond)
			if got := discord.live(); !slices.Equal(got, []int64{1, 2}) {
				t.Fatalf("the old version must stay connected while a job is running: %v", got)
			}

			discord.history.Store("[" + dm("60", "third") + "," + dm("51", "second") + "," + dm("50", "first") + "]")
			finish()
			eventually(t, "every request runs", func() bool { return strings.Contains(prompts(), "third") })
			if got := regexp.MustCompile("first|second|third").FindAllString(prompts(), -1); strings.Join(got, " ") != "first second third" {
				t.Errorf("prompts=%q", got)
			}
			if got := discord.connections.Load(); got != 2 {
				t.Errorf("connections=%d", got)
			}
			eventually(t, "the deploy is over", func() bool {
				s, ok := e.deployStatus()
				return ok && s == supervisor.Deploy{}
			})
			if got, want := e.ask(t, agent.QueryStatus), `"supervisor_version": "`+agent.Version()+`"`; !strings.Contains(got, want) {
				t.Errorf("no %s in %s", want, got)
			}
			d.stop(t, syscall.SIGTERM)
		})
	}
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

func TestDeployKeepsTheOldVersionWhenTheNewOneCannotPrepare(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	if err := os.WriteFile(e.config, []byte("discord: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "guild_id")
	})
	if got := discord.connections.Load(); got != 1 {
		t.Errorf("connections=%d", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestWorkerRefusesAChangedStateDir(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	cmd := exec.CommandContext(t.Context(), e.bin, workerCommandName, "--config", e.config, "--state-dir", e.state+"-old", "--self", e.bin, "--check")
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

func TestDeployRestartsTheOldVersionWhenTheNewOneFailsAtStart(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	writeExecutable(t, e.bin, []byte("#!/bin/sh\necho '{\"type\":\"ready\"}'\nread line\necho '{\"type\":\"failed\",\"error\":\"broken\"}'\nexit 1\n"))
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the old version is back", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "broken")
	})
	if got := discord.connections.Load(); got != 2 {
		t.Errorf("connections=%d", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestDeployKeepsTheOldVersionWhenDiscordRefusesTheNewSettings(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	discord.refuseDM.Store(true)
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "open DM")
	})
	if got := discord.connections.Load(); got != 1 {
		t.Errorf("connections=%d", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestOldVersionStaysWhenTheWaitingOneDies(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	prompts, finish := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startBusy(t, discord, prompts)
	body, err := os.ReadFile(e.bin)
	if err != nil {
		t.Fatal(err)
	}
	die := filepath.Join(e.home, "die")
	writeExecutable(t, e.bin, []byte("#!/bin/sh\necho '{\"type\":\"ready\"}'\nwhile [ ! -e '"+die+"' ]; do sleep 0.05; done\necho '{\"type\":\"failed\",\"error\":\"broken\"}'\nexit 1\n"))
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the new version waits", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Waiting
	})
	discord.history.Store("[" + dm("51", "missed") + "," + dm("50", "first") + "]")
	if err := os.WriteFile(die, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "broken")
	})
	eventually(t, "the old version takes what only the new one received", func() bool { return strings.Contains(prompts(), "missed") })
	finish()
	time.Sleep(time.Second)
	discord.say("52", "second")
	eventually(t, "the old version takes another request", func() bool { return strings.Contains(prompts(), "second") })
	if got := discord.connections.Load(); got != 1 {
		t.Errorf("the old version restarted: connections=%d", got)
	}
	writeExecutable(t, e.bin, body)
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the swap is over", func() bool {
		s, ok := e.deployStatus()
		return ok && s == supervisor.Deploy{} && slices.Equal(discord.live(), []int64{2})
	})
	d.stop(t, syscall.SIGTERM)
}

func TestWorkerDoesNotOutliveItsParent(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	prompts, _ := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startBusy(t, discord, prompts)
	d.stop(t, syscall.SIGKILL)
	eventually(t, "the worker stops", func() bool {
		_, serving := e.deployStatus()
		return !serving
	})
}

func waitingItem() string {
	now := time.Now().Format(time.RFC3339)
	return `{"dm_channel":"1","dm_cursor":"1","items":[{"id":1,"kind":"task","title":"t","action":"itemwork","status":"open","message_id":"100","created_at":"` + now + `","updated_at":"` + now + `"}],"next_item_id":1}`
}

func pressEvent(id, customID string) string {
	return `{"op":0,"s":3,"t":"INTERACTION_CREATE","d":{"id":"` + id + `","token":"t","type":3,"user":{"id":"4"},"message":{"id":"100","channel_id":"1"},"data":{"custom_id":"` + customID + `","component_type":2}}}`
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

func (e *daemonEnv) waitForDeploy(t *testing.T, discord *fakeDiscord) {
	t.Helper()
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the new version waits", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Waiting && len(discord.live()) == 2
	})
}

func TestPressWhileWaitingIsHandledByTheOldVersion(t *testing.T) {
	t.Parallel()
	for name, to := range map[string][]int64{"both": {1, 2}, "only the old one": {1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInstalledEnv(t)
			e.writeState(t, waitingItem())
			prompts, finish := e.blockingClaude(t, true)
			discord := newFakeDiscord(t)
			d := e.startBusy(t, discord, prompts)
			e.waitForDeploy(t, discord)

			for _, n := range to {
				discord.to(n, dmEvent("51", "second"))
				discord.to(n, pressEvent("60", "item:1:approve"))
			}
			eventually(t, "the old version answers", func() bool { return len(discord.answered()) > 0 && strings.Contains(prompts(), "second") })
			if got := discord.live(); !slices.Equal(got, []int64{1, 2}) {
				t.Fatalf("answered after the swap: %v", got)
			}
			discord.history.Store("[" + dm("51", "second") + "," + dm("50", "first") + "]")
			finish()
			eventually(t, "the swap is over", func() bool {
				s, ok := e.deployStatus()
				return ok && s == supervisor.Deploy{} && slices.Equal(discord.live(), []int64{2})
			})
			time.Sleep(300 * time.Millisecond)
			if got := regexp.MustCompile("first|second|itemwork").FindAllString(prompts(), -1); strings.Join(got, " ") != "first second itemwork" {
				t.Errorf("prompts=%q", got)
			}
			if got := discord.answered(); !slices.Equal(got, []string{"60"}) {
				t.Errorf("callbacks=%q", got)
			}
			d.stop(t, syscall.SIGTERM)
		})
	}
}

func TestWaitingVersionKeepsTheDMButLosesThePressOnlyItReceived(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	e.writeState(t, waitingItem())
	prompts, finish := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startBusy(t, discord, prompts)
	e.waitForDeploy(t, discord)
	discord.to(2, dmEvent("51", "second"))
	discord.to(2, pressEvent("60", "item:1:approve"))
	time.Sleep(3500 * time.Millisecond)
	if strings.Contains(prompts(), "second") {
		t.Error("the DM reached the old version")
	}
	finish()
	eventually(t, "the new version runs the DM", func() bool { return strings.Contains(prompts(), "second") })
	time.Sleep(300 * time.Millisecond)
	if got := regexp.MustCompile("first|second|itemwork").FindAllString(prompts(), -1); strings.Join(got, " ") != "first second" {
		t.Errorf("prompts=%q", got)
	}
	if got := discord.answered(); len(got) != 0 {
		t.Errorf("callbacks=%q", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func talk(id string) string {
	return `{"id":"` + id + `","channel_id":"9","guild_id":"3","content":"talk","author":{"id":"30"}}`
}

func talkEvent(id string) string {
	return `{"op":0,"s":5,"t":"MESSAGE_CREATE","d":` + talk(id) + `}`
}

func TestArrivalsAfterTheOldVersionClosedRunOnceInTheNewOne(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		to       []int64
		prompts  string
		answered []string
	}{
		"both":             {[]int64{1, 2}, "first second itemwork", []string{"60"}},
		"only the old one": {[]int64{1}, "first second", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInstalledEnv(t)
			e.writeState(t, waitingItem())
			prompts, finish := e.blockingClaude(t, true)
			discord := newFakeDiscord(t)
			discord.stalled = make(chan struct{})
			release := sync.OnceFunc(func() { close(discord.stalled) })
			t.Cleanup(release)
			d := e.startBusy(t, discord, prompts)
			e.waitForDeploy(t, discord)

			for _, n := range []int64{1, 2} {
				discord.to(n, talkEvent("70"))
			}
			time.Sleep(300 * time.Millisecond)
			finish()
			eventually(t, "the old version closes", func() bool {
				_, serving := e.deployStatus()
				return !serving
			})
			discord.talk.Store(talk("71") + "," + talk("70"))
			discord.history.Store("[" + dm("51", "second") + "," + dm("50", "first") + "]")
			for _, n := range c.to {
				for _, ev := range []string{dmEvent("51", "second"), talkEvent("71"), pressEvent("60", "item:1:approve")} {
					if !discord.to(n, ev) {
						t.Fatalf("connection %d is gone", n)
					}
				}
			}
			time.Sleep(100 * time.Millisecond)
			if got := e.saved(t); got.DMCursor != "50" || len(got.Taken) != 0 || len(discord.answered()) != 0 {
				t.Errorf("the closed version took something: cursor=%s taken=%q", got.DMCursor, got.Taken)
			}
			release()

			inbox := func() string {
				var ids []string
				for _, ev := range e.saved(t).Inbox {
					ids = append(ids, ev.ID)
				}
				return strings.Join(ids, " ")
			}
			last := c.prompts[strings.LastIndex(c.prompts, " ")+1:]
			eventually(t, "the new version takes them", func() bool { return strings.Contains(prompts(), last) && strings.Contains(inbox(), "71") })
			time.Sleep(500 * time.Millisecond)
			if got := regexp.MustCompile("first|second|itemwork").FindAllString(prompts(), -1); strings.Join(got, " ") != c.prompts {
				t.Errorf("prompts=%q", got)
			}
			if got := discord.answered(); !slices.Equal(got, c.answered) {
				t.Errorf("callbacks=%q", got)
			}
			if got := inbox(); got != "70 71" {
				t.Errorf("inbox=%s", got)
			}
			d.stop(t, syscall.SIGTERM)
		})
	}
}

func TestPressDuringTheSwitchRunsOnce(t *testing.T) {
	t.Parallel()
	for name, reconnects := range map[string]bool{"connected": false, "connected again": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInstalledEnv(t)
			e.writeState(t, waitingItem())
			prompts, finish := e.blockingClaude(t, true)
			discord := newFakeDiscord(t)
			d := e.startBusy(t, discord, prompts)
			e.waitForDeploy(t, discord)
			next := int64(2)
			if reconnects {
				next = 3
				discord.mu.Lock()
				_ = discord.conns[2].Close()
				discord.mu.Unlock()
				eventually(t, "the new version connects again", func() bool { return slices.Equal(discord.live(), []int64{1, 3}) })
			}
			discord.history.Store("[" + dm("51", "second") + "," + dm("50", "first") + "]")
			discord.mu.Lock()
			discord.onClose = func(n int64) {
				if n == 1 {
					discord.to(next, dmEvent("51", "second"))
					discord.to(next, pressEvent("60", "item:1:approve"))
				}
			}
			discord.mu.Unlock()
			finish()
			eventually(t, "the new version runs both", func() bool {
				return strings.Contains(prompts(), "second") && strings.Contains(prompts(), "itemwork")
			})
			time.Sleep(300 * time.Millisecond)
			if got := regexp.MustCompile("first|second|itemwork").FindAllString(prompts(), -1); strings.Join(got, " ") != "first second itemwork" {
				t.Errorf("prompts=%q", got)
			}
			if got := discord.answered(); !slices.Equal(got, []string{"60"}) {
				t.Errorf("callbacks=%q", got)
			}
			d.stop(t, syscall.SIGTERM)
		})
	}
}

func TestStopDisconnectsTheWaitingVersion(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	prompts, finish := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startBusy(t, discord, prompts)
	e.waitForDeploy(t, discord)
	d.signal(t, syscall.SIGTERM)
	eventually(t, "the new version leaves Discord", func() bool { return slices.Equal(discord.live(), []int64{1}) })
	finish()
	d.waitStopped(t, syscall.SIGTERM)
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

func TestWaitingVersionDoesNotRecordThatItIsAlive(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	prompts, finish := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startBusy(t, discord, prompts)
	before := e.saved(t).AliveAt
	e.waitForDeploy(t, discord)
	time.Sleep(300 * time.Millisecond)
	if got := e.saved(t).AliveAt; before.IsZero() || !got.Equal(before) {
		t.Errorf("alive_at moved from %v to %v while the new version waits", before, got)
	}
	finish()
	eventually(t, "the swap is over", func() bool { return slices.Equal(discord.live(), []int64{2}) && e.saved(t).AliveAt.After(before) })
	if got := e.saved(t).Gaps; len(got) != 0 {
		t.Errorf("the swap was recorded as a gap: %v", got)
	}
	d.stop(t, syscall.SIGTERM)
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

func TestSwapThatFailsIsShorterThanTheShortestGap(t *testing.T) {
	t.Parallel()
	const shortest = 5 * time.Minute
	l := supervisor.DefaultLimits
	if down := l.Leave + l.Start + l.Settle; down >= shortest {
		t.Errorf("a failed swap may take %s and run after_gap routines", down)
	}
}

const memberMention = `{"op":0,"s":4,"t":"MESSAGE_CREATE","d":{"id":"70","channel_id":"9","guild_id":"3","content":"<@2> research","author":{"id":"21"},"mentions":[{"id":"2"}]}}`

func TestMemberIsAnsweredOnceAroundADeploy(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		to       []int64
		switched bool
	}{
		"both while waiting":             {[]int64{1, 2}, false},
		"only the old one while waiting": {[]int64{1}, false},
		"only the new one while waiting": {[]int64{2}, false},
		"during the switch":              {[]int64{2}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInstalledEnv(t)
			body, err := os.ReadFile(e.config)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(e.config, bytes.Replace(body, []byte("owner_id: '4'"), []byte("owner_id: '4', member_ids: ['21']"), 1), 0o600); err != nil {
				t.Fatal(err)
			}
			prompts, finish := e.blockingClaude(t, true)
			discord := newFakeDiscord(t)
			d := e.startBusy(t, discord, prompts)
			e.waitForDeploy(t, discord)
			deliver := func() {
				for _, n := range c.to {
					discord.to(n, memberMention)
				}
			}
			if c.switched {
				discord.mu.Lock()
				discord.onClose = func(n int64) {
					if n == 1 {
						deliver()
					}
				}
				discord.mu.Unlock()
			} else {
				deliver()
			}
			if !c.switched && slices.Contains(c.to, 1) {
				eventually(t, "the old version takes the request", func() bool { return slices.Contains(e.saved(t).Taken, "70") })
				if got := discord.live(); !slices.Equal(got, []int64{1, 2}) {
					t.Fatalf("taken after the swap: %v", got)
				}
			}
			finish()
			requests := func() int { return strings.Count(prompts(), "運営メンバーからの依頼（") }
			eventually(t, "the swap is over and the member is answered", func() bool {
				s, ok := e.deployStatus()
				return ok && s == supervisor.Deploy{} && slices.Equal(discord.live(), []int64{2}) && requests() > 0
			})
			time.Sleep(300 * time.Millisecond)
			if got := requests(); got != 1 {
				t.Errorf("the request ran %d times: %s", got, prompts())
			}
			d.stop(t, syscall.SIGTERM)
		})
	}
}
