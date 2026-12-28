package discord

//go:generate go tool mimic gen -o inbox_mock_test.go -pkg discord -skip-ensure . Inbox

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func waitingPermissions(b *Bot) int {
	b.permissions.mu.Lock()
	defer b.permissions.mu.Unlock()
	return len(b.permissions.waiting)
}

func TestBot_AskPermission(t *testing.T) {
	t.Parallel()
	t.Run("waits for the owner", func(t *testing.T) {
		t.Parallel()
		const post, edit = "POST /channels/dm/messages", "PATCH /channels/dm/messages/sent"
		timedOut := permission.Decision{Message: "時間内にオーナーの答えがありませんでした"}
		cases := []struct {
			name, press, footer string
			want                permission.Decision
		}{
			{"allow", "allow", "許可しました", permission.Decision{Allow: true}},
			{"deny", "deny", "断りました", permission.Decision{Message: "オーナーが許可しませんでした"}},
			{"no answer", "", "時間切れ（断りました）", timedOut},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b, api, _ := newBot(t)
					api.refused[edit] = true
					ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
					defer cancel()
					got := make(chan permission.Decision, 1)
					go func() {
						d, err := b.AskPermission(ctx, permission.Request{ToolName: "Bash", Input: []byte(`{"command":"ls"}`)})
						if err != nil {
							t.Error(err)
						}
						got <- d
					}()
					synctest.Wait()
					if n := waitingPermissions(b); n != 1 {
						t.Errorf("waiting=%d", n)
					}
					asked := only(t, api, post, "道具を使う許可: Bash", `"allowed_mentions":{"parse":[]`)
					_, rest, _ := strings.Cut(asked.body, `"custom_id":"`)
					id, _, _ := strings.Cut(rest, `"`)
					perm, ok := parseCustomID(id).(permissionID)
					if !ok {
						t.Fatalf("no permission button: %s", asked.body)
					}
					if c.press != "" {
						b.onInteraction(t.Context(), nil, press("owner", "perm:"+perm.key+":"+c.press))
					}
					if d := <-got; d != c.want {
						t.Errorf("decision=%+v", d)
					}
					if n := waitingPermissions(b); n != 0 {
						t.Errorf("waiting=%d after the answer", n)
					}
					calls := api.take()
					if !called(calls, edit, `"text":"`+c.footer+`"`, `"components":[]`) {
						t.Errorf("the question must be closed: %q", calls)
					}
					if c.press != "" && !called(calls, respond, `"type":6`) {
						t.Errorf("the press must be answered: %q", calls)
					}
					b.onInteraction(t.Context(), nil, press("owner", "perm:"+perm.key+":allow"))
					only(t, api, respond, `"type":4`, "もう終わっています")
				})
			})
		}
	})

	t.Run("asks the member where they called", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			user, press string
			want        permission.Decision
		}{
			{"21", "allow", permission.Decision{Allow: true}},
			{"owner", "deny", permission.Decision{Message: "依頼した人かオーナーが許可しませんでした"}},
		} {
			synctest.Test(t, func(t *testing.T) {
				b, api, _ := newBot(t)
				b.owner = memberAsks{b.owner}
				got := make(chan permission.Decision, 1)
				go func() {
					d, err := b.AskPermission(t.Context(), permission.Request{ToolName: "Bash", Input: []byte(`{"command":"ls"}`)})
					if err != nil {
						t.Error(err)
					}
					got <- d
				}()
				synctest.Wait()
				asked := only(t, api, "POST /channels/c9/messages", `"message_id":"m1"`, `"replied_user":true`)
				_, rest, _ := strings.Cut(asked.body, `"custom_id":"perm:`)
				key, _, _ := strings.Cut(rest, ":")
				api.take()
				b.onInteraction(t.Context(), nil, press("22", "perm:"+key+":allow"))
				only(t, api, respond, `"type":4`, "頼んだ本人と、オーナーだけ")
				if len(b.permissions.waiting) != 1 {
					t.Error("someone else must not answer")
				}
				b.onInteraction(t.Context(), nil, press(c.user, "perm:"+key+":"+c.press))
				if d := <-got; d != c.want {
					t.Errorf("decision=%+v", d)
				}
			})
		}
	})

	t.Run("a removed member no longer answers", func(t *testing.T) {
		t.Parallel()
		b, api, st := newBot(t)
		pending := pendingPermission{answer: make(chan permission.Decision, 1), member: "21"}
		b.permissions.waiting["k"] = pending
		if err := st.Update(func(s *store.State) bool {
			s.MemberChanges = map[string]bool{"21": false}
			return true
		}); err != nil {
			t.Fatal(err)
		}
		b.onInteraction(t.Context(), nil, press("21", "perm:k:allow"))
		only(t, api, respond, `"type":4`, "運営メンバーのうち")
		if len(pending.answer) != 0 {
			t.Error("a removed member must not answer")
		}
		b.onInteraction(t.Context(), nil, press("owner", "perm:k:allow"))
		if len(pending.answer) != 1 {
			t.Error("the owner must still answer")
		}
	})

	t.Run("nobody but the owner answers in the DM", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		b.permissions.waiting["k"] = pendingPermission{answer: make(chan permission.Decision, 1)}
		b.onInteraction(t.Context(), nil, press("21", "perm:k:allow"))
		only(t, api, respond, `"type":4`, "オーナーだけができます")
	})

	t.Run("tells apart questions asked at the same time", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, _, _ := newBot(t)
			ctx, cancel := context.WithCancel(t.Context())
			for range 2 {
				go func() { _, _ = b.AskPermission(ctx, permission.Request{ToolName: "Bash"}) }()
			}
			synctest.Wait()
			if n := waitingPermissions(b); n != 2 {
				t.Errorf("waiting=%d", n)
			}
			cancel()
			synctest.Wait()
		})
	})

	t.Run("reports post failure", func(t *testing.T) {
		t.Parallel()
		b, api, _ := newBot(t)
		api.refused["POST /channels/dm/messages"] = true
		if _, err := b.AskPermission(t.Context(), permission.Request{}); err == nil || !strings.Contains(err.Error(), "post permission request") {
			t.Errorf("err=%v", err)
		}
		if len(b.permissions.waiting) != 0 {
			t.Errorf("waiting=%v", b.permissions.waiting)
		}
	})
}

type memberAsks struct{ OwnerActions }

func (memberAsks) PermissionPlace(string, string, []byte) (to talk.Place, requestID string) {
	return talk.Member("c9", "21"), "m1"
}

func Test_pendingPermission_settle(t *testing.T) {
	t.Parallel()
	pending := pendingPermission{answer: make(chan permission.Decision, 1)}
	pending.settle(true)
	pending.settle(false)
	if d := <-pending.answer; !d.Allow {
		t.Error("the first answer must win")
	}
}
