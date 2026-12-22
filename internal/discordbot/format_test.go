package discordbot

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

func TestSplitMessage(t *testing.T) {
	if got := SplitMessage("", 10); got != nil {
		t.Errorf("empty: %v", got)
	}
	text := strings.Repeat("あ", 8) + "\n" + strings.Repeat("い", 8)
	got := SplitMessage(text, 10)
	if len(got) != 2 || got[0] != strings.Repeat("あ", 8)+"\n" || got[1] != strings.Repeat("い", 8) {
		t.Errorf("split at newline: %q", got)
	}
	got = SplitMessage(strings.Repeat("x", 25), 10)
	if len(got) != 3 || strings.Join(got, "") != strings.Repeat("x", 25) {
		t.Errorf("hard split: %q", got)
	}
}

func TestCustomIDRoundTrip(t *testing.T) {
	for _, act := range []agent.Action{agent.ActionApprove, agent.ActionReject, agent.ActionAck, agent.ActionDismiss} {
		id, got, ok := parseCustomID(customID(42, act))
		if !ok || id != 42 || got != act {
			t.Errorf("%s: id=%d act=%s ok=%v", act, id, got, ok)
		}
	}
	for _, bad := range []string{"", "item:x:approve", "item:1:delete", "other:1:approve"} {
		if _, _, ok := parseCustomID(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func labels(comps []discordgo.MessageComponent) []string {
	var out []string
	for _, c := range comps {
		row, ok := c.(discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, b := range row.Components {
			if btn, ok := b.(discordgo.Button); ok {
				out = append(out, btn.Label)
			}
		}
	}
	return out
}

func TestItemComponents(t *testing.T) {
	cases := []struct {
		it   store.Item
		want string
	}{
		{store.Item{Kind: store.KindTask, Status: store.StatusOpen}, "する,しない"},
		{store.Item{Kind: store.KindInfo, Status: store.StatusOpen}, "既読,不要"},
		{store.Item{Kind: store.KindTask, Status: store.StatusFailed}, "もう一度,しない"},
		{store.Item{Kind: store.KindTask, Status: store.StatusDone}, ""},
		{store.Item{Kind: store.KindTask, Status: store.StatusRunning}, ""},
	}
	for _, c := range cases {
		if got := strings.Join(labels(itemComponents(c.it)), ","); got != c.want {
			t.Errorf("%s/%s: got %q want %q", c.it.Kind, c.it.Status, got, c.want)
		}
	}
}

func TestWatched(t *testing.T) {
	b := &Bot{cfg: config.Discord{Channels: []string{"core"}, IgnoreChannels: []string{"noisy"}}}
	thread := &discordgo.Channel{ID: "t1", ParentID: "core", Type: discordgo.ChannelTypeGuildPublicThread}
	if !b.watched(thread) {
		t.Error("thread of watched channel must be watched")
	}
	if b.watched(&discordgo.Channel{ID: "other", Type: discordgo.ChannelTypeGuildText}) {
		t.Error("unlisted channel watched")
	}
	b.cfg.Channels = nil
	if b.watched(&discordgo.Channel{ID: "t2", ParentID: "noisy", Type: discordgo.ChannelTypeGuildPublicThread}) {
		t.Error("thread of ignored channel watched")
	}
}

func TestParseTarget(t *testing.T) {
	cases := []struct{ in, ch, msg string }{
		{"https://discord.com/channels/1/22/333", "22", "333"},
		{"https://ptb.discord.com/channels/1/22", "22", ""},
		{"22", "22", ""},
	}
	for _, c := range cases {
		ch, msg, err := parseTarget(c.in)
		if err != nil || ch != c.ch || msg != c.msg {
			t.Errorf("parseTarget(%q)=%q,%q,%v", c.in, ch, msg, err)
		}
	}
	if _, _, err := parseTarget("general; rm -rf"); err == nil {
		t.Error("want error")
	}
}

func TestPermissionID(t *testing.T) {
	comps := permissionComponents("k1")
	row := comps[0].(discordgo.ActionsRow)
	for _, c := range row.Components {
		id := c.(discordgo.Button).CustomID
		key, _, ok := parsePermissionID(id)
		if !ok || key != "k1" {
			t.Errorf("parsePermissionID(%q)=%q,%v", id, key, ok)
		}
		if _, _, ok := parseCustomID(id); ok {
			t.Errorf("%q must not parse as an item button", id)
		}
	}
	if _, _, ok := parsePermissionID("item:1:approve"); ok {
		t.Error("item button parsed as permission")
	}
}

func TestPermissionLongInputIsAttached(t *testing.T) {
	short := permission.Request{ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}
	if embed, files := permissionMessage(short); files != nil || strings.Contains(embed.Description, "添付") {
		t.Error("short input must be shown inline only")
	}
	cmd := strings.Repeat("a", maxPermissionInput) + "; cat ~/.config/discord-agent/env"
	long := permission.Request{ToolName: "Bash", Input: json.RawMessage(`{"command":"` + cmd + `"}`)}
	embed, files := permissionMessage(long)
	if len(files) != 1 || !strings.Contains(embed.Description, "添付") {
		t.Fatalf("long input must be attached: %v", files)
	}
	b, _ := io.ReadAll(files[0].Reader)
	if !strings.Contains(string(b), "cat ~/.config/discord-agent/env") {
		t.Error("attachment must hold the whole input")
	}
}

func TestLastReadSkipsBotAndIgnoredAuthors(t *testing.T) {
	st := discordgo.NewState()
	st.User = &discordgo.User{ID: "bot"}
	b := &Bot{cfg: config.Discord{IgnoreAuthors: []string{"notifier"}}, s: &discordgo.Session{State: st}}
	var evs []store.Event
	for _, author := range []string{"alice", "bob", "notifier", "bot", "carol", "notifier"} {
		evs = append(evs, store.Event{AuthorID: author})
	}
	var got []string
	for _, ev := range b.lastRead(evs, 2) {
		got = append(got, ev.AuthorID)
	}
	if !slices.Equal(got, []string{"bob", "carol"}) {
		t.Errorf("got %v", got)
	}
}

func TestEventsUseThreadStarterBody(t *testing.T) {
	st := discordgo.NewState()
	st.User = &discordgo.User{ID: "bot"}
	b := &Bot{s: &discordgo.Session{State: st}}
	alice := &discordgo.User{ID: "alice", Username: "alice"}
	msgs := []*discordgo.Message{
		{ID: "2", ChannelID: "th", Author: alice, Content: "送信済み！"},
		{
			ID: "1", ChannelID: "th", Author: alice, Type: discordgo.MessageTypeThreadStarterMessage,
			ReferencedMessage: &discordgo.Message{ID: "0", ChannelID: "general", Author: alice, Content: "招待状 PDF を送って欲しい"},
		},
	}
	var got []string
	for _, ev := range b.events(msgs, &discordgo.Channel{ID: "th", Name: "visa関連", Type: discordgo.ChannelTypeGuildText}) {
		got = append(got, ev.Content)
	}
	if !slices.Equal(got, []string{"招待状 PDF を送って欲しい", "送信済み！"}) {
		t.Errorf("got %q", got)
	}
}
