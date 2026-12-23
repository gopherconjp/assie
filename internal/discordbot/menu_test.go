package discordbot

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

const (
	postDM   = "POST /channels/dm/messages"
	ackBoard = "PUT /channels/dm/messages/board/reactions/👀/@me"
)

func dmFrom(user, text string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{ID: "1", ChannelID: "dm", Content: text, Author: &discordgo.User{ID: user}}}
}

func selectOn(user, customID, value string) *discordgo.InteractionCreate {
	i := press(user, customID)
	i.Data = discordgo.MessageComponentInteractionData{CustomID: customID, Values: []string{value}}
	return i
}

func modeOf(st *store.Store) string {
	var mode string
	st.View(func(s store.State) { mode = s.PermissionMode })
	return mode
}

var pickerRE = regexp.MustCompile(`"pick:[^"]+"`)

func openModePicker(t *testing.T, b *Bot, api *fakeDiscord) string {
	t.Helper()
	b.onMessage(t.Context(), b.s, dmFrom("owner", "!mode"))
	synctest.Wait()
	call := only(t, api, postDM, `"title":"本体の権限モード"`, `"label":"auto"`, `"label":"設定ファイルの値に戻す"`, `"default":true`)
	if strings.Contains(call.body, "bypassPermissions") {
		t.Errorf("body=%s", call.body)
	}
	return strings.Trim(pickerRE.FindString(call.body), `"`)
}

func TestOnlyOwnersSelectionInDMSwitches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		for _, user := range []string{"bot", "alice"} {
			b.onMessage(t.Context(), b.s, dmFrom(user, "!mode"))
			b.onMessage(t.Context(), b.s, dmFrom(user, "menu"))
		}
		synctest.Wait()
		if calls := api.take(); len(calls) != 0 {
			t.Errorf("calls=%q", calls)
		}
		id := openModePicker(t, b, api)
		interact(t.Context(), b, selectOn("alice", id, "1"))
		only(t, api, respond, `"flags":64`, "オーナーだけ")
		elsewhere := selectOn("owner", id, "1")
		elsewhere.Message.ChannelID = "500"
		interact(t.Context(), b, elsewhere)
		only(t, api, respond, `"type":6`)
		for _, bad := range []string{"x", "9"} {
			interact(t.Context(), b, selectOn("owner", id, bad))
			only(t, api, respond, `"flags":64`)
		}
		if got := modeOf(st); got != "" {
			t.Fatalf("mode=%q", got)
		}
		interact(t.Context(), b, selectOn("owner", id, "1"))
		if calls := api.take(); !called(calls, respond, `"type":6`) || !called(calls, editBoard, "acceptEdits に切り替えました", `"components":[]`) {
			t.Errorf("calls=%q", calls)
		}
		interact(t.Context(), b, selectOn("owner", id, "2"))
		only(t, api, respond, `"flags":64`, "古くなっています")
		if got := modeOf(st); got != "acceptEdits" {
			t.Errorf("mode=%q", got)
		}
	})
}

func TestOldSelectDoesNotSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		old := openModePicker(t, b, api)
		openModePicker(t, b, api)
		interact(t.Context(), b, selectOn("owner", old, "2"))
		only(t, api, respond, `"flags":64`, "古くなっています")
		if got := modeOf(st); got != "" {
			t.Errorf("mode=%q", got)
		}
	})
}

func TestMenuShowsEveryButton(t *testing.T) {
	b, api, _ := newBot(t)
	b.onMessage(t.Context(), b.s, dmFrom("owner", "メニュー"))
	call := only(t, api, postDM, "使えるコマンド")
	var body struct {
		Components []struct {
			Components []struct {
				CustomID string `json:"custom_id"`
			}
		}
	}
	if err := json.Unmarshal([]byte(call.body), &body); err != nil || len(body.Components) != 1 {
		t.Fatalf("body=%s err=%v", call.body, err)
	}
	var ids []string
	for _, c := range body.Components[0].Components {
		ids = append(ids, c.CustomID)
	}
	if want := []string{"menu:!board:press", "menu:!reflect:press", "menu:!reset:press", "menu:!model:press", "menu:!mode:press"}; !slices.Equal(ids, want) {
		t.Errorf("ids=%q", ids)
	}
}

func TestMenuPressRunsTheCommandOnce(t *testing.T) {
	cases := []struct{ command, response, effect, body string }{
		{agent.CommandBoard, `"type":6`, postDM, "開いている項目はありません"},
		{agent.CommandReflect, "消化を始めます", ackBoard, ""},
		{agent.CommandMode, `"type":6`, postDM, "本体の権限モード"},
	}
	for _, c := range cases {
		t.Run(c.command, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, api, _ := newBot(t)
				id := menuID{command: c.command}.String()
				for range 2 {
					interact(t.Context(), b, press("owner", id))
					calls := api.take()
					if len(calls) != 2 || !called(calls, respond, c.response) || !called(calls, c.effect, c.body) {
						t.Errorf("calls=%q", calls)
					}
					interact(t.Context(), b, press("owner", id))
					only(t, api, respond, `"type":6`)
					time.Sleep(pressAgainAfter)
				}
				interact(t.Context(), b, press("alice", id))
				only(t, api, respond, "オーナーだけ")
				elsewhere := press("owner", id)
				elsewhere.Message.ChannelID = "500"
				interact(t.Context(), b, elsewhere)
				only(t, api, respond, `"type":6`)
			})
		})
	}
}

func TestMenuResetAsksFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, api, st := newBot(t)
		if err := st.Update(func(s *store.State) bool { s.Sessions[""] = "s1"; return true }); err != nil {
			t.Fatal(err)
		}
		session := func() string {
			var id string
			st.View(func(s store.State) { id = s.Sessions[""] })
			return id
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer synctest.Wait()
		defer cancel()
		go b.owner.(*agent.Agent).Run(ctx)
		interact(t.Context(), b, press("owner", "menu:!reset:press"))
		only(t, api, respond, `"type":4`, `"custom_id":"menu:!reset:confirm"`, "元には戻せません")
		if session() != "s1" {
			t.Fatal("the first press must only ask")
		}
		stale := snowflakeAt(time.Now().Add(-confirmWithin - time.Second))
		interact(t.Context(), b, pressOn(stale, "owner", "menu:!reset:confirm"))
		only(t, api, respond, `"type":7`, `"components":[]`, "会話はそのまま")
		if session() != "s1" {
			t.Fatal("an old confirmation must not reset")
		}
		fresh := snowflakeAt(time.Now())
		interact(t.Context(), b, pressOn(fresh, "owner", "menu:!reset:confirm"))
		if calls := api.take(); len(calls) != 2 || !called(calls, respond, `"type":7`, `"components":[]`) || !called(calls, postDM, "会話を新しく始めます") {
			t.Errorf("calls=%q", calls)
		}
		if session() != "" {
			t.Error("the conversation must be reset")
		}
		interact(t.Context(), b, pressOn(fresh, "owner", "menu:!reset:confirm"))
		only(t, api, respond, `"type":6`)
	})
}
