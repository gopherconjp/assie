package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	writeState = "echo $name >> state"
	readState  = `if grep -q broken state; then echo '{"type":"failed","error":"parse state","state_unreadable":true}'; exit 1; fi
` + ready
	keptState  = "state" + previousSuffix
	deployOnce = serving + "\nif [ -e next ]; then " + deploy + "; fi"
)

func (f *fakeWorkers) put(file, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, file), []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeWorkers) waitMissing(file string) {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Lstat(filepath.Join(f.dir, file)); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("%s is still there\nlog:\n%s", file, f.read("log"))
		}
	}
}

func TestStateIsKeptUntilTheNewWorkerSettles(t *testing.T) {
	t.Parallel()
	first := script{start: asksDeploy.start, leave: writeState + "; chmod 640 state; exit 0"}
	f := supervise(t, Limits{Settle: time.Second}, first, script{start: "cat " + keptState + " > seen; " + writeState + "; " + serving})
	f.wait("state", "v1\nv2\n")
	if got := f.read("seen"); got != "v1\n" {
		t.Errorf("the copy at the start of the new worker: %q", got)
	}
	info, err := os.Stat(filepath.Join(f.dir, keptState))
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("info=%v err=%v", info, err)
	}
	f.waitMissing(keptState)
	if got := f.read("state"); got != "v1\nv2\n" {
		t.Errorf("state=%q", got)
	}
}

func TestGoesBackWithTheLatestState(t *testing.T) {
	t.Parallel()
	first := script{begin: readState, start: deployOnce, leave: writeState + "; exit 0"}
	f := supervise(t, Limits{}, first, script{start: writeState + "; exit 1"})
	f.wait("log", "v2 start\nv1 begin\nv1 start")
	f.waitMissing(keptState)
	if got := f.read("state"); got != "v1\nv2\n" {
		t.Errorf("state=%q", got)
	}
	if got := f.read("status"); strings.Contains(got, restoredState) {
		t.Errorf("status=%s", got)
	}
}

func TestGoesBackWithTheKeptStateOnlyWhenTheLatestIsUnreadable(t *testing.T) {
	t.Parallel()
	first := script{begin: readState, start: deployOnce, leave: writeState + "; exit 0"}
	f := supervise(t, Limits{}, first, script{start: "echo broken >> state; echo '{\"type\":\"failed\",\"error\":\"crashed\",\"state_unreadable\":true}'; exit 1"})
	f.wait("log", "v2 start\nv1 begin\nv1 begin\nv1 start")
	f.wait("status", restoredState)
	if got := f.read("state"); got != "v1\n" {
		t.Errorf("state=%q", got)
	}
	lines := strings.Split(strings.TrimSpace(f.read("status")), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, failedStatus) || !strings.Contains(last, "crashed") {
		t.Errorf("status=%s", last)
	}
	f.waitMissing(keptState)
}

func TestKeepsTheOldWorkerWhenTheStateCannotBeKept(t *testing.T) {
	t.Parallel()
	first := script{start: deployOnce, leave: "mkdir " + keptState + ".tmp; " + writeState + "; exit 0"}
	f := supervise(t, Limits{}, first, script{})
	f.wait("log", "v1 begin\nv1 start\nv2 begin\nv1 leave")
	f.wait("status", `v1 {"type":"deploy","deploy":{"state":"failed","version":"v2"`)
	f.wait("status", "控えを作れない")
	if got := f.read("log"); strings.Contains(got, "v2 start") {
		t.Errorf("log=%s", got)
	}
	if got := f.read("state"); got != "v1\n" {
		t.Errorf("state=%q", got)
	}
}

func TestStartWithAStateLeftFromAnInterruptedSwap(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		state, want string
		restored    bool
	}{
		"readable":   {"latest\n", "latest\n", false},
		"unreadable": {"broken\n", "kept\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fakeWorkers{t: t, dir: t.TempDir(), result: make(chan error, 1)}
			f.write("source", "v1", script{begin: readState})
			f.put("state", c.state)
			f.put(keptState, "kept\n")
			f.put(keptState+".tmp", "half")
			f.run(DefaultLimits)
			f.wait("log", "v1 start")
			f.waitMissing(keptState)
			f.waitMissing(keptState + ".tmp")
			if got := f.read("state"); got != c.want {
				t.Errorf("state=%q", got)
			}
			if got := strings.Contains(f.read("status"), restoredState); got != c.restored {
				t.Errorf("status=%s", f.read("status"))
			}
		})
	}
}

func TestEndsWhenTheStateIsUnreadableAndNothingIsKept(t *testing.T) {
	t.Parallel()
	f := &fakeWorkers{t: t, dir: t.TempDir(), result: make(chan error, 1)}
	f.write("source", "v1", script{begin: readState})
	f.put("state", "broken\n")
	f.run(DefaultLimits)
	if err := f.ended(); err == nil {
		t.Error("the failure must be reported")
	}
	if got := f.read("state"); got != "broken\n" {
		t.Errorf("state=%q", got)
	}
}

func TestEventsArePassedToTheOtherWorker(t *testing.T) {
	t.Parallel()
	say := func(from string) string { return `echo '{"type":"event","event":{"from":"` + from + `"}}'` }
	first := script{start: asksDeploy.start, leave: say("v1") + "; while [ ! -e go ]; do sleep 0.02; done; read -r line; echo \"$name $line\" >> status; exit 0"}
	f := supervise(t, Limits{}, first, script{begin: ready + "\nwhile ! grep -q 'v1 leave' log; do sleep 0.02; done\n" + say("v2"), start: say("alone") + "\n" + serving})
	f.wait("status", `v2 {"type":"event","event":{"from":"v1"}}`)
	f.put("go", "")
	f.wait("log", "v2 start")
	f.wait("status", `v1 {"type":"event","event":{"from":"v2"}}`)
	f.wait("status", `v2 {"type":"deploy"}`)
	if got := f.read("status"); strings.Contains(got, "alone") {
		t.Errorf("status=%s", got)
	}
}

func TestWaitingWorkerStartsEvenIfTheOldOneCannotReadTheState(t *testing.T) {
	t.Parallel()
	first := script{
		begin: "if [ -e back ]; then while ! grep -q leave back; do read -r line; echo \"$line\" >> back; done; fi\n" + readState,
		start: deployOnce, leave: writeState + "; : > back; exit 0",
	}
	second := script{start: serving + "\necho broken >> state; mv later source; echo '{\"type\":\"deploy\"}'; while ! grep -q 'v3 begin' log; do sleep 0.02; done; exit 1"}
	f := supervise(t, Limits{}, first, second, script{begin: "sleep 0.5; " + ready})
	f.wait("log", "v3 start")
}
