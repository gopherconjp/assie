package discord

//go:generate go tool mimic gen -o inbox_mock_test.go -pkg discord -skip-ensure . Inbox

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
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
			{"deny", "deny", "断りました", permission.Decision{}},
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

func Test_permissionAsker_answer(t *testing.T) {
	t.Parallel()
	b, _, _ := newBot(t)
	b.permissions.waiting["k"] = make(chan permission.Decision, 1)
	if !b.permissions.answer("k", true) || !b.permissions.answer("k", false) {
		t.Error("the question is still open")
	}
	if d := <-b.permissions.waiting["k"]; !d.Allow {
		t.Error("the first answer must win")
	}
}
