package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/member"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func memberQuery(name, userID string) query.Query {
	return queryOf(name, query.MemberArgs{UserID: userID})
}

func proposed(t *testing.T, a *Assistant, chat *ChatMock, name, userID string) member.Proposal {
	t.Helper()
	talking := a.talks.turns.begin(inDM, "")
	defer a.talks.turns.end(talking)
	if out := ask(t, a, in(talking, memberQuery(name, userID))); !strings.Contains(out, "まだ変わっていません") {
		t.Errorf("out=%q", out)
	}
	calls := chat.PostProposalCalls()
	return calls[len(calls)-1].P
}

func Test_settings_proposeMember(t *testing.T) {
	t.Parallel()
	a, _, chat := newAgent(t, &RunnerMock{})
	ended := a.talks.turns.begin(inDM, "")
	a.talks.turns.end(ended)
	for name, turn := range map[string]*turn{
		"approved item": a.talks.turns.begin(notTalking, ""),
		"channel":       a.talks.turns.hear(Msg{Place: talk.Channel("c9"), ID: "m"}),
		"member":        a.talks.turns.hear(fromMember("m", "足して")),
		"guest":         a.talks.turns.hear(Msg{Place: talk.Guest("c9", "99"), ID: "m"}),
		"routine":       a.talks.turns.begin(notTalking, "朝"),
		"ended":         ended,
		"terminal":      {},
	} {
		for _, q := range []query.Query{memberQuery(query.AddMember, "30"), memberQuery(query.RemoveMember, "21")} {
			if out, err := a.answer(t.Context(), in(turn, q)); out != "" || err == nil || !strings.Contains(err.Error(), "DM の会話中だけ") {
				t.Errorf("%s %s: out=%q err=%v", name, q.Name, out, err)
			}
		}
	}
	if len(chat.PostProposalCalls()) != 0 || len(chat.LookUpPersonCalls()) != 0 {
		t.Error("nothing must be posted")
	}
}

func TestAssistant_DecideMember(t *testing.T) {
	t.Parallel()
	t.Run("a button changes who is a member", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, &RunnerMock{})
			add, remove := proposed(t, a, chat, query.AddMember, "30"), proposed(t, a, chat, query.RemoveMember, "21")
			if add.Remove || !remove.Remove || a.IsMember("30") || !a.IsMember("21") {
				t.Errorf("a proposal must not change members: add=%+v remove=%+v", add, remove)
			}
			for _, p := range []member.Proposal{add, remove} {
				if err := a.DecideMember(t.Context(), "card", p.Key, true); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Wait()
			if !a.IsMember("30") || a.IsMember("21") {
				t.Error("members did not change")
			}
			cards := pluck(chat.UpdateProposalCalls(), func(c ChatMockUpdateProposalCall) string { return c.MessageID })
			if got := sent(chat); !slices.Equal(cards, []string{"card", "card"}) || len(got) != 0 {
				t.Errorf("the card tells the result: updated=%q sent=%q", cards, got)
			}
		})
	})

	t.Run("the result reaches the owner when the card cannot change", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, &RunnerMock{})
			p := proposed(t, a, chat, query.AddMember, "30")
			chat.UpdateProposalFunc = func(context.Context, string, member.Proposal) error { return errors.New("gone") }
			if err := a.DecideMember(t.Context(), "card", p.Key, false); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := chat.SendCalls(); len(got) != 1 || got[0].To != talk.OwnerDM || got[0].ReplyTo != "" || !strings.Contains(got[0].Text, "<@30>") {
				t.Errorf("sent=%+v", got)
			}
		})
	})

	t.Run("questions and replies do not change members", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "ok"}, nil)
		a, st, chat := newAgent(t, llm)
		p := proposed(t, a, chat, query.AddMember, "30")
		askInDM(t, a)
		if err := a.Answer(t.Context(), "owner", questions(st)[0].ID, "question", 0); err != nil {
			t.Fatal(err)
		}
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "足す", ReplyTo: &store.Event{ID: "card"}})
		if a.IsMember(p.Person.ID) {
			t.Error("only the proposal's button adds")
		}
	})
}

func Test_settings_listMembers(t *testing.T) {
	t.Parallel()
	a, _, chat := newAgent(t, &RunnerMock{})
	chat.FindPeopleFunc = func(_ context.Context, name string) ([]member.Person, error) {
		return []member.Person{{ID: "21", Name: name}}, nil
	}
	for _, q := range []query.Query{{Name: query.Members}, queryOf(query.FindPeople, query.FindArgs{Name: "alice"})} {
		if out := ask(t, a, q); !strings.Contains(out, `"user_id": "21"`) {
			t.Errorf("%s: out=%q", q.Name, out)
		}
		ended := a.talks.turns.hear(fromMember("m", "だれ"))
		a.talks.turns.end(ended)
		running := a.talks.turns.hear(fromMember("m", "だれ"))
		for _, from := range []*turn{running, ended} {
			if out, err := a.answer(t.Context(), in(from, q)); out != "" || err == nil || !strings.Contains(err.Error(), "チャンネル") {
				t.Errorf("%s: out=%q err=%v", q.Name, out, err)
			}
			a.talks.turns.end(running)
		}
	}
}
