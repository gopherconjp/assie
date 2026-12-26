package assistant

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/store"
)

func TestMemberDest(t *testing.T) {
	for _, d := range []Dest{MemberDest("", "21"), MemberDest("c9", "")} {
		if d != (Dest{}) {
			t.Errorf("dest=%+v", d)
		}
	}
	if id, err := MemberDest("c9", "21").ChannelID("dm"); id != "c9" || err != nil {
		t.Errorf("channel=%q err=%v", id, err)
	}
}

func TestDest_stateKey(t *testing.T) {
	t.Run("guest conversation is not the members", func(t *testing.T) {
		llm := replies(claude.Result{Text: "ok", SessionID: "new"}, nil)
		a, st, _ := newAgent(t, llm)
		update(t, st, func(s *store.State) { s.Sessions = map[string]string{"c9": "owner", "c9/99": "listed before"} })
		talk(t, a, fromGuest("m", "調べて"))
		if req := lastReq(llm); req.Resume != "" {
			t.Errorf("resumed %q", req.Resume)
		}
		if id, _ := session(st, "c9/99"); id != "listed before" {
			t.Errorf("session=%q", id)
		}
	})

	t.Run("member conversations are separate", func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			return claude.Result{Text: "ok", SessionID: req.Resume + "+"}, nil
		}}
		a, st, chat := newAgent(t, llm)
		update(t, st, func(s *store.State) {
			s.Sessions = map[string]string{"": "dm", "c9": "owner", "c9/21": "alice"}
			s.Handoffs[""] = "DM の引き継ぎ"
		})
		other := Msg{Dest: MemberDest("c9", "22"), ID: "4", From: "bob", Text: "B"}
		for _, m := range []Msg{fromMember("1", "A"), {Dest: ChannelDest("c9"), ID: "2", Text: "O"}, fromMember("3", "A2"), other} {
			if err := a.Converse(t.Context(), m); err != nil {
				t.Fatal(err)
			}
		}
		runJobs(a)
		if got := pluck(reqs(llm), func(r claude.Request) string { return r.Resume }); !slices.Equal(got, []string{"alice", "owner", ""}) {
			t.Errorf("resumed=%q", got)
		}
		if got := sentTo(chat); !slices.Equal(got, []string{"c9/3", "c9/2", "c9/4"}) {
			t.Errorf("sentTo=%q", got)
		}
		want := map[string]string{"": "dm", "c9": "owner+", "c9/21": "alice+", "c9/22": "+"}
		st.View(func(s store.State) {
			if !maps.Equal(s.Sessions, want) {
				t.Errorf("sessions=%q", s.Sessions)
			}
		})
		for _, p := range prompts(llm) {
			if strings.Contains(p, "DM の引き継ぎ") {
				t.Errorf("a channel saw the DM handoff: %s", p)
			}
		}
	})
}
