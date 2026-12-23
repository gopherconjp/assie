package discordbot

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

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
	var got []bool
	for _, c := range permissionComponents("k")[0].(discordgo.ActionsRow).Components {
		_, allow, _ := parsePermissionID(c.(discordgo.Button).CustomID)
		got = append(got, allow)
	}
	if !slices.Equal(got, []bool{true, false}) {
		t.Errorf("allow=%v", got)
	}
	for _, bad := range []string{"", "perm:k", "perm:k:maybe", "perm:k:allow:x", "item:k:allow"} {
		if key, allow, ok := parsePermissionID(bad); key != "" || allow || ok {
			t.Errorf("accepted %q", bad)
		}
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
