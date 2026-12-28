package discord

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
	"github.com/gopherconjp/assie/internal/app/store"
)

const postDM = "POST /channels/dm/messages"

func dmFrom(user, text string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{ID: "1", ChannelID: "dm", Content: text, Author: &discordgo.User{ID: user}}}
}

func selectOn(user, customID string, values ...string) *discordgo.InteractionCreate {
	i := press(user, customID)
	i.Data = discordgo.MessageComponentInteractionData{CustomID: customID, Values: values}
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
	m := dmFrom("owner", "!mode")
	m.ID = strconv.FormatInt(time.Now().Unix(), 10)
	time.Sleep(time.Second)
	b.onMessage(t.Context(), b.s, m)
	synctest.Wait()
	call := only(t, api, postDM, `"title":"本体の権限モード"`, `"label":"auto"`, `"label":"設定ファイルの値に戻す"`, `"default":true`)
	if strings.Contains(call.body, "bypassPermissions") {
		t.Errorf("body=%s", call.body)
	}
	return strings.Trim(pickerRE.FindString(call.body), `"`)
}

func TestBot_pick(t *testing.T) {
	t.Parallel()
	t.Run("only owners selection in DM switches", func(t *testing.T) {
		t.Parallel()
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
			interact(b, selectOn("alice", id, "1"))
			only(t, api, respond, `"flags":64`, "オーナーだけ")
			for _, channelID := range []string{"500", "zz"} {
				elsewhere := selectOn("owner", id, "1")
				elsewhere.Message.ChannelID = channelID
				interact(b, elsewhere)
				only(t, api, respond, `"type":6`)
			}
			for _, values := range [][]string{nil, {"1", "2"}} {
				interact(b, selectOn("owner", id, values...))
				only(t, api, respond, `"type":6`)
			}
			for _, bad := range []string{"x", "9"} {
				interact(b, selectOn("owner", id, bad))
				only(t, api, respond, `"flags":64`)
			}
			if got := modeOf(st); got != "" {
				t.Fatalf("mode=%q", got)
			}
			interact(b, selectOn("owner", id, "1"))
			if calls := api.take(); !called(calls, respond, `"type":6`) || !called(calls, editBoard, "acceptEdits に切り替えました", `"components":[]`) {
				t.Errorf("calls=%q", calls)
			}
			interact(b, selectOn("owner", id, "2"))
			only(t, api, respond, `"flags":64`, "古くなっています")
			if got := modeOf(st); got != "acceptEdits" {
				t.Errorf("mode=%q", got)
			}
		})
	})

	t.Run("old select does not switch", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			old := openModePicker(t, b, api)
			openModePicker(t, b, api)
			interact(b, selectOn("owner", old, "2"))
			only(t, api, respond, `"flags":64`, "古くなっています")
			if got := modeOf(st); got != "" {
				t.Errorf("mode=%q", got)
			}
		})
	})

	t.Run("pick is applied while stopping", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, st := newBot(t)
			id := openModePicker(t, b, api)
			ctx, stop := context.WithCancel(t.Context())
			stop()
			b.onInteraction(ctx, nil, selectOn("owner", id, "0"))
			synctest.Wait()
			calls := api.take()
			if len(calls) != 2 || !called(calls, respond, `"type":6`) || !called(calls, editBoard, "切り替えました") {
				t.Errorf("calls=%q", calls)
			}
			if modeOf(st) == "" {
				t.Error("the mode must be saved")
			}
		})
	})
}

func TestBot_PostMenu(t *testing.T) {
	t.Parallel()
	t.Run("menu shows every button", func(t *testing.T) {
		t.Parallel()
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
		if want := []string{"menu:!board:press", "menu:reflect:press", "menu:!model:press", "menu:!mode:press"}; !slices.Equal(ids, want) {
			t.Errorf("ids=%q", ids)
		}
	})

	t.Run("gives up at the deadline", func(t *testing.T) {
		t.Parallel()
		givesUpAtDeadline(t, postDM, func(ctx context.Context, c assistant.Chat) error { return c.PostMenu(ctx, "") })
	})
}

func TestBot_pressMenu(t *testing.T) {
	t.Parallel()
	t.Run("menu press runs the command once", func(t *testing.T) {
		t.Parallel()
		cases := []struct{ command, body string }{
			{assistant.CommandBoard, "開いている項目はありません"},
			{assistant.CommandMode, "本体の権限モード"},
		}
		for _, c := range cases {
			t.Run(c.command, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b, api, _ := newBot(t)
					id := menuID{command: c.command}.String()
					for range 2 {
						interact(b, press("owner", id))
						calls := api.take()
						if len(calls) != 2 || !called(calls, respond, `"type":6`) || !called(calls, postDM, c.body) {
							t.Errorf("calls=%q", calls)
						}
						interact(b, press("owner", id))
						only(t, api, respond, `"type":6`)
						time.Sleep(pressAgainAfter)
					}
					interact(b, press("alice", id))
					only(t, api, respond, "オーナーだけ")
					for _, channelID := range []string{"500", "zz"} {
						elsewhere := press("owner", id)
						elsewhere.Message.ChannelID = channelID
						interact(b, elsewhere)
						only(t, api, respond, `"type":6`)
						time.Sleep(pressAgainAfter)
					}
				})
			})
		}
	})

	t.Run("reflect button starts reflecting once", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			b, api, _ := newBot(t)
			owner := &reflectCounter{OwnerActions: b.owner}
			b.owner = owner
			interact(b, press("alice", "menu:reflect:press"))
			only(t, api, respond, "オーナーだけ")
			interact(b, press("owner", "menu:reflect:press"))
			only(t, api, respond, `"flags":64`, "消化を始めます")
			interact(b, press("owner", "menu:reflect:press"))
			only(t, api, respond, `"type":6`)
			if owner.requests != 1 {
				t.Errorf("requests=%d", owner.requests)
			}
		})
	})
}

type reflectCounter struct {
	OwnerActions

	requests int
}

func (c *reflectCounter) RequestReflect() { c.requests++ }

func TestBot_PostPicker(t *testing.T) {
	t.Parallel()
	givesUpAtDeadline(t, postDM, func(ctx context.Context, c assistant.Chat) error { return c.PostPicker(ctx, setting.Picker{}) })
}

func TestBot_UpdatePicker(t *testing.T) {
	t.Parallel()
	givesUpAtDeadline(t, "PATCH "+boardCard, func(ctx context.Context, c assistant.Chat) error {
		return c.UpdatePicker(ctx, "card", setting.Picker{})
	})
}
