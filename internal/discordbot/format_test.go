package discordbot

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/permission"
	"github.com/gopherconjp/assie/internal/store"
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

func TestPermissionShowsWhichWorkAsks(t *testing.T) {
	embed, _ := permissionMessage(permission.Request{ToolName: "Bash", Input: json.RawMessage(`{}`), From: "ルーティン「x」"})
	if len(embed.Fields) != 1 || embed.Fields[0].Value != "ルーティン「x」" {
		t.Errorf("fields=%+v", embed.Fields)
	}
}

func TestPermissionLongInputIsAttached(t *testing.T) {
	short := permission.Request{ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}
	if embed, files := permissionMessage(short); files != nil || strings.Contains(embed.Description, "添付") {
		t.Error("short input must be shown inline only")
	}
	cmd := strings.Repeat("a", maxPermissionInput) + "; cat ~/.config/assie/env"
	long := permission.Request{ToolName: "Bash", Input: json.RawMessage(`{"command":"` + cmd + `"}`)}
	embed, files := permissionMessage(long)
	if len(files) != 1 || !strings.Contains(embed.Description, "添付") {
		t.Fatalf("long input must be attached: %v", files)
	}
	b, _ := io.ReadAll(files[0].Reader)
	if !strings.Contains(string(b), "cat ~/.config/assie/env") {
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

func fields(e *discordgo.MessageEmbed) []string {
	var out []string
	for _, f := range e.Fields {
		out = append(out, f.Name+"="+f.Value)
	}
	return out
}

func TestItemEmbed(t *testing.T) {
	e := itemEmbed(store.Item{
		ID: 3, Kind: store.KindTask, Status: store.StatusFailed, Title: "送る", Detail: "詳細",
		Action: "Issue を作る", Links: []string{"l1", "l2"}, Result: "失敗した",
	})
	if e.Title != "#3 送る" || e.Description != "詳細" || e.Footer.Text != "やること ・ 失敗" || e.Color != statusColor[store.StatusFailed] {
		t.Errorf("embed=%+v footer=%+v", e, e.Footer)
	}
	if got, want := fields(e), []string{"承認したら実行すること=Issue を作る", "根拠=l1\nl2", "結果=失敗した"}; !slices.Equal(got, want) {
		t.Errorf("fields=%q", got)
	}
	if got := fields(itemEmbed(store.Item{Action: " ", Result: "\n"})); got != nil {
		t.Errorf("blank fields must not be shown: %q", got)
	}
}

func TestItemEmbedFitsDiscordLimits(t *testing.T) {
	long := strings.Repeat("あ", 5000)
	e := itemEmbed(store.Item{Title: long, Detail: long, Action: long, Links: []string{long}, Result: long})
	for _, title := range []string{e.Title, placeholderEmbed(store.Item{ID: 1234567, Title: long}).Title} {
		if n := len([]rune(title)); n != 256 || !strings.HasSuffix(title, "…") {
			t.Errorf("title=%d", n)
		}
	}
	if n := len([]rune(e.Description)); n == 0 || n > 4096 {
		t.Errorf("description=%d", n)
	}
	if len(e.Fields) != 3 {
		t.Errorf("fields=%d", len(e.Fields))
	}
	for _, f := range e.Fields {
		if n := len([]rune(f.Value)); n == 0 || n > 1024 {
			t.Errorf("%s=%d", f.Name, n)
		}
	}
}

func TestSplitMessageBoundaries(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"fits exactly", "abcd", []string{"abcd"}},
		{"newline at the limit", "abc\nd", []string{"abc\n", "d"}},
		{"last newline wins", "ab\n\ncd", []string{"ab\n\n", "cd"}},
		{"newline too early", "a\nbcd", []string{"a\nbc", "d"}},
		{"first newline of the second half", "ab\ncd", []string{"ab\n", "cd"}},
	}
	for _, c := range cases {
		if got := SplitMessage(c.in, 4); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestDisplayName(t *testing.T) {
	author := &discordgo.User{Username: "alice", GlobalName: "Alice"}
	cases := []struct {
		m    discordgo.Message
		want string
	}{
		{discordgo.Message{Author: author, Member: &discordgo.Member{Nick: "ありす"}}, "ありす"},
		{discordgo.Message{Author: author, Member: &discordgo.Member{}}, "Alice"},
		{discordgo.Message{Author: author}, "Alice"},
	}
	for _, c := range cases {
		if got := displayName(&c.m); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}

func TestMessageTextIncludesAttachmentsAndEmbeds(t *testing.T) {
	m := &discordgo.Message{
		Content:     "本文",
		Attachments: []*discordgo.MessageAttachment{{Filename: "a.pdf"}},
		Embeds: []*discordgo.MessageEmbed{
			{Title: "題", Description: strings.Repeat("あ", 301)},
			{Title: "題だけ"},
			{Description: "説明だけ"},
			{Fields: []*discordgo.MessageEmbedField{{Name: "欄", Value: strings.Repeat("い", 301)}}},
		},
	}
	want := "本文\n[添付: a.pdf]\n[埋め込み: 題 " + strings.Repeat("あ", 299) + "…]\n[埋め込み: 題だけ ]\n[埋め込み: 説明だけ]\n[欄: " + strings.Repeat("い", 299) + "…]"
	if got := strings.ReplaceAll(messageText(m), "  ", " "); got != want {
		t.Errorf("got %q", got)
	}
}

func TestPermissionMessageShowsInput(t *testing.T) {
	embed, files := permissionMessage(permission.Request{ToolName: "Bash", Input: json.RawMessage("{\"command\":\"echo ```\"}")})
	if embed.Title != "道具を使う許可: Bash" || embed.Description != "```json\n{\n  \"command\": \"echo '''\"\n}\n```" || files != nil {
		t.Errorf("embed=%+v files=%v", embed, files)
	}
	if embed, _ := permissionMessage(permission.Request{Input: json.RawMessage("broken")}); embed.Description != "```json\nbroken\n```" {
		t.Errorf("broken input must be shown as is: %q", embed.Description)
	}
}

func TestPermissionButtonsDecide(t *testing.T) {
	var got []string
	for _, c := range permissionComponents("k")[0].(discordgo.ActionsRow).Components {
		btn := c.(discordgo.Button)
		got = append(got, btn.Label+"="+btn.CustomID)
	}
	if !slices.Equal(got, []string{"許可=perm:k:allow", "断る=perm:k:deny"}) {
		t.Errorf("got %q", got)
	}
}

func TestPermissionResult(t *testing.T) {
	cases := []struct {
		allow, timedOut bool
		want            string
	}{{true, false, "許可しました"}, {false, true, "時間切れ（断りました）"}, {false, false, "断りました"}}
	for _, c := range cases {
		if got := permissionResult(permission.Decision{Allow: c.allow}, c.timedOut); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}
