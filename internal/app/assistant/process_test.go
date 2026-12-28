package assistant

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
)

func Test_process_requestDeploy(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, replies(claude.Result{}, nil))
	if said, err := a.process.requestDeploy(); said != "" || err == nil || !strings.Contains(err.Error(), "launchd") {
		t.Errorf("without a supervisor the request must fail and tell what to do: said=%q err=%v", said, err)
	}
	gone, broken := io.Pipe()
	_ = gone.Close()
	lost, _ := handover.Connect(t.Context(), strings.NewReader(""), broken)
	a.RunUnder(lost, "")
	if said, err := a.process.requestDeploy(); said != "" || !errors.Is(err, io.ErrClosedPipe) || !strings.HasPrefix(err.Error(), "入れ替えを受け付けられません") {
		t.Errorf("a lost supervisor must fail the request: said=%q err=%v", said, err)
	}
	in, parent := io.Pipe()
	var out bytes.Buffer
	link, _ := handover.Connect(t.Context(), in, &out)
	a.RunUnder(link, "/copy/assie")
	if got := ask(t, a, query.Query{Name: query.Deploy}); got != deployAccepted || out.String() != "{\"type\":\"deploy\"}\n" {
		t.Errorf("answered %q, said %q", got, out.String())
	}
	if got := ask(t, a, query.Query{Name: query.Status}); strings.Contains(got, `"deploy"`) {
		t.Errorf("status=%s", got)
	}
	if _, err := io.WriteString(parent, `{"type":"deploy","deploy":{"state":"waiting","version":"v2","at":"2026-12-23T00:00:00.5Z"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); link.Deploy() == nil && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	var status struct{ Deploy handover.Status }
	if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Status})), &status); err != nil {
		t.Fatal(err)
	}
	if d := status.Deploy; d.State != handover.Waiting || d.Version != "v2" || d.At.Nanosecond() != 0 {
		t.Errorf("deploy=%+v", d)
	}
	_ = parent.Close()
	runTurn(t, a, "p", "")
	req := reqs(a.agent.llm.(*RunnerMock))[0]
	if !strings.Contains(req.MCPConfig, "/copy/assie") || strings.Contains(req.AppendSystem, "/copy/assie") {
		t.Errorf("the permission prompt runs from the copy, and the commands do not: %s", req.MCPConfig)
	}
}

func Test_process_supervisorVersion(t *testing.T) {
	t.Parallel()
	if v := new(process).supervisorVersion(); v != "" {
		t.Errorf("version=%q without a supervisor", v)
	}
}

func Test_process_deployFor(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	in, parent := io.Pipe()
	defer func() { _ = parent.Close() }()
	var out bytes.Buffer
	link, _ := handover.Connect(t.Context(), in, &out)
	a.RunUnder(link, "")
	member := a.talks.turns.talk(talk.Member("c9", "21"))
	if got, err := a.answer(t.Context(), query.Query{Name: query.Deploy, Turn: member.key}); got != "" || err == nil || !strings.Contains(err.Error(), "オーナーではない人") || out.Len() != 0 {
		t.Errorf("a member's request must not replace the daemon: answered %q err=%v said=%q", got, err, out.String())
	}
	owner := a.talks.turns.talk(talk.OwnerDM)
	for _, turn := range []string{"", owner.key} {
		out.Reset()
		if got := ask(t, a, query.Query{Name: query.Deploy, Turn: turn}); !strings.HasPrefix(got, "入れ替えを受け付けました") || out.Len() == 0 {
			t.Errorf("turn %q: answered %q, said %q", turn, got, out.String())
		}
	}
}

func Test_process_accountHider(t *testing.T) {
	t.Parallel()
	const reply = "連絡先は Owner@Example.com です"
	for _, c := range []struct {
		m      Msg
		hidden bool
	}{
		{fromGuest("m", "だれ？"), true},
		{fromMember("m", "だれ？"), true},
		{Msg{Place: talk.Channel("c9"), ID: "m", Text: "だれ？"}, true},
		{Msg{Place: talk.OwnerDM, ID: "m", Text: "だれ？"}, false},
	} {
		a, _, chat := newAgent(t, replies(claude.Result{Text: reply}, nil))
		a.process.accountEmail = func() (string, error) { return "owner@example.com", nil }
		log := logOf(a)
		converse(t, a, c.m)
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		if got := sent(chat); len(got) != 1 || strings.Contains(got[0], "Example.com") == c.hidden {
			t.Errorf("%+v: sent=%q", c.m.Place, got)
		}
	}
	known, _, _ := newAgent(t, &RunnerMock{})
	known.process.accountEmail = func() (string, error) { return "owner@example.com", nil }
	const other = "窓口は info@example.org です"
	if got := known.process.accountHider(talk.Channel("c9"))(other); got != other {
		t.Errorf("only the account's address is hidden: %q", got)
	}
	unknown, _, chat := newAgent(t, replies(claude.Result{Text: reply}, nil))
	unknown.process.accountEmail = func() (string, error) { return "", errors.New("moved") }
	log := logOf(unknown)
	converse(t, unknown, fromGuest("m", "だれ？"))
	hasLog(t, log, `level=WARN msg="the account's email address is unknown, so every address in replies is hidden" err=moved`)
	if got := sent(chat); len(got) != 1 || strings.Contains(got[0], "Example.com") {
		t.Errorf("an unknown address must not be let through: %q", got)
	}
	llm := replies(claude.Result{Text: "ok"}, nil)
	a, _, chat := newAgent(t, llm)
	a.process.accountEmail = func() (string, error) { return "owner@example.com", nil }
	asking(t, a, llm, fromGuest("m", "だれ？"), queryOf(query.Ask, query.AskArgs{Text: reply, Options: []store.Option{{Label: reply, Description: reply}, {Label: "b", Description: "b"}}}))
	q := postedQuestions(chat)[0]
	if s := q.Text + q.Options[0].Label + q.Options[0].Description; strings.Contains(s, "Example.com") || strings.Count(s, hiddenEmail) != 3 {
		t.Errorf("question=%+v", q)
	}
}
