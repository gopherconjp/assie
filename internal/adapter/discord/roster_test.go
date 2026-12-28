package discord

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gopherconjp/assie/internal/app/assistant/member"
)

const getPerson = "GET /guilds/g/members/30"

type proposalCatcher struct {
	OwnerActions
	keys []string
}

func (c *proposalCatcher) DecideMember(_ context.Context, messageID, key string, accept bool) error {
	c.keys = append(c.keys, messageID+"/"+proposalID{key, accept}.String())
	if key == "old" {
		return member.ErrProposalClosed
	}
	return nil
}

func TestBot_decideMember(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		c := &proposalCatcher{OwnerActions: b.owner}
		b.owner = c
		addQuestion(t, st)
		interact(b, press("alice", "member:k:accept"))
		only(t, api, respond, `"flags":64`, "オーナーだけ")
		elsewhere := press("owner", "member:k:accept")
		elsewhere.Message.ChannelID = "500"
		interact(b, elsewhere)
		only(t, api, respond, `"type":6`)
		interact(b, press("owner", "ask:1:0"))
		api.take()
		if len(c.keys) != 0 {
			t.Fatalf("only the owner decides, with the button in the DM: %q", c.keys)
		}
		interact(b, press("owner", "member:k:accept"))
		only(t, api, respond, `"type":6`)
		interact(b, press("owner", "member:old:decline"))
		only(t, api, respond, `"flags":64`, "古くなっています")
		if got := strings.Join(c.keys, ","); got != "board/member:k:accept,board/member:old:decline" {
			t.Errorf("keys=%q", got)
		}
	})
}

func TestBot_PostProposal(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	p := member.Proposal{Key: "k", Person: member.Person{ID: "30", Name: "[a](x)\u202e@b", Username: "a_b"}, Effect: "効果"}
	if err := b.PostProposal(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	only(t, api, postDM, `\\[a\\]\\(x\\)\\\\u202e\\@b（30）を運営メンバーに足しますか`, "効果", `a\\_b`, `"custom_id":"member:k:accept"`, `"custom_id":"member:k:decline"`, `"label":"足す"`)
	p.Remove = true
	if err := b.PostProposal(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if call := only(t, api, postDM, "運営メンバーから外しますか", `"label":"外す"`, `"label":"外さない"`, `"name":"user ID"`); strings.Contains(call.body, "結果") {
		t.Errorf("nothing is decided yet: %s", call.body)
	}
	api.refused[postDM] = true
	if err := b.PostProposal(t.Context(), p); err == nil {
		t.Error("want an error")
	}
}

func Test_plainName(t *testing.T) {
	t.Parallel()
	if got := plainName("a\n*_~`|[]()<>#@:\\\u200b"); got != "a \\*\\_\\~\\`\\|\\[\\]\\(\\)\\<\\>\\#\\@\\:\\\\\\\\u200b" {
		t.Errorf("got %q", got)
	}
}

func TestBot_UpdateProposal(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	p := member.Proposal{Person: member.Person{ID: "30", Name: "bob"}, Result: "足しました"}
	if err := b.UpdateProposal(t.Context(), "board", p); err != nil {
		t.Fatal(err)
	}
	only(t, api, editBoard, "bob（30）", "足しました", `"components":[]`)
	api.refused[editBoard] = true
	if err := b.UpdateProposal(t.Context(), "board", p); err == nil {
		t.Error("want an error")
	}
}

func TestBot_LookUpPerson(t *testing.T) {
	t.Parallel()
	b, api, _ := newBot(t)
	for reply, want := range map[string]member.Person{
		`{"nick":"ボブ","user":{"id":"30","username":"bob","global_name":"Bob"}}`: {ID: "30", Name: "ボブ", Username: "bob"},
		`{"user":{"id":"30","username":"bob","global_name":"Bob","bot":true}}`:  {ID: "30", Name: "Bob", Username: "bob", Bot: true},
	} {
		api.replies[getPerson] = reply
		if got, err := b.LookUpPerson(t.Context(), "30"); err != nil || got != want {
			t.Errorf("got=%+v err=%v", got, err)
		}
	}
	for _, reply := range []string{`{}`, `{"user":{"id":"29"}}`, `{"user":{"id":"31"}}`} {
		api.replies[getPerson] = reply
		if got, err := b.LookUpPerson(t.Context(), "30"); err == nil || err.Error() != "確かめた人の user ID が合いません" || got != (member.Person{}) {
			t.Errorf("%s: got=%+v err=%v", reply, got, err)
		}
	}
	for reply, gone := range map[string]bool{`{"code":10007}`: true, `{"code":10013}`: true, `{"code":0}`: false} {
		api.failed = map[string]string{getPerson: reply}
		if _, err := b.LookUpPerson(t.Context(), "30"); err == nil || errors.Is(err, member.ErrNotInServer) != gone || strings.HasPrefix(err.Error(), "サーバーにいるかを Discord に確かめられませんでした: ") == gone {
			t.Errorf("%s: err=%v", reply, err)
		}
	}
}

func TestBot_FindPeople(t *testing.T) {
	t.Parallel()
	const search = "GET /guilds/g/members/search"
	b, api, _ := newBot(t)
	api.replies[search] = `[{"user":{"id":"30","username":"bob"}},{}]`
	got, err := b.FindPeople(t.Context(), "b&b")
	if err != nil || len(got) != 1 || got[0].ID != "30" {
		t.Errorf("got=%+v err=%v", got, err)
	}
	if call := only(t, api, search); call.query != "limit=10&query=b%26b" {
		t.Errorf("query=%q", call.query)
	}
	api.refused[search] = true
	if _, err := b.FindPeople(t.Context(), "b"); err == nil {
		t.Error("want an error")
	}
}
