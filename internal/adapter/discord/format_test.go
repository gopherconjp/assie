package discord

import (
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

func TestSplitMessage(t *testing.T) {
	t.Parallel()
	t.Run("lines", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("boundaries", func(t *testing.T) {
		t.Parallel()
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
	})
}

func FuzzSplitMessage(f *testing.F) {
	for _, text := range []string{"", "abcd", "ab\n\ncd", "あいう\nえお"} {
		f.Add(text, uint16(4))
	}
	f.Fuzz(func(t *testing.T, text string, limit uint16) {
		if limit == 0 || !utf8.ValidString(text) {
			return
		}
		got := SplitMessage(text, int(limit))
		if strings.Join(got, "") != text {
			t.Errorf("SplitMessage(%q, %d)=%q", text, limit, got)
		}
		for _, part := range got {
			if n := utf8.RuneCountInString(part); n == 0 || n > int(limit) {
				t.Errorf("%d characters for limit %d: %q", n, limit, part)
			}
		}
	})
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

func Test_itemComponents(t *testing.T) {
	t.Parallel()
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

func fields(e *discordgo.MessageEmbed) []string {
	var out []string
	for _, f := range e.Fields {
		out = append(out, f.Name+"="+f.Value)
	}
	return out
}

func Test_itemEmbed(t *testing.T) {
	t.Parallel()
	t.Run("fields", func(t *testing.T) {
		t.Parallel()
		e := itemEmbed(store.Item{ID: 3, Kind: store.KindTask, Status: store.StatusFailed, Title: "送る", Detail: "詳細", Action: "Issue を作る", Links: []string{"l1", "l2"}, Result: "失敗した"})
		if e.Title != "#3 送る" || e.Description != "詳細" || e.Footer.Text != "やること ・ 失敗" || e.Color != statusColor[store.StatusFailed] {
			t.Errorf("embed=%+v footer=%+v", e, e.Footer)
		}
		if got, want := fields(e), []string{"承認したら実行すること=Issue を作る", "根拠=l1\nl2", "結果=失敗した"}; !slices.Equal(got, want) {
			t.Errorf("fields=%q", got)
		}
		if got := fields(itemEmbed(store.Item{Action: " ", Result: "\n"})); got != nil {
			t.Errorf("blank fields must not be shown: %q", got)
		}
	})

	t.Run("fits Discord limits", func(t *testing.T) {
		t.Parallel()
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
	})
}

func Test_displayName(t *testing.T) {
	t.Parallel()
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

func Test_messageText(t *testing.T) {
	t.Parallel()
	m := &discordgo.Message{Content: "本文", Attachments: []*discordgo.MessageAttachment{{Filename: "a.pdf"}}, Embeds: []*discordgo.MessageEmbed{{Title: "題", Description: strings.Repeat("あ", 301)}, {Title: "題だけ"}, {Description: "説明だけ"}, {Fields: []*discordgo.MessageEmbedField{{Name: "欄", Value: strings.Repeat("い", 301)}}}}}
	want := "本文\n[添付: a.pdf]\n[埋め込み: 題 " + strings.Repeat("あ", 299) + "…]\n[埋め込み: 題だけ ]\n[埋め込み: 説明だけ]\n[欄: " + strings.Repeat("い", 299) + "…]"
	if got := strings.ReplaceAll(messageText(m), "  ", " "); got != want {
		t.Errorf("got %q", got)
	}
}

func Test_permissionMessage(t *testing.T) {
	t.Parallel()
	t.Run("shows input", func(t *testing.T) {
		t.Parallel()
		embed, files := permissionMessage(permission.Request{ToolName: "Bash", Input: json.RawMessage("{\"command\":\"echo ```\"}")})
		if embed.Title != "道具を使う許可: Bash" || embed.Description != "```json\n{\n  \"command\": \"echo \\u0060\\u0060\\u0060\"\n}\n```" || files != nil {
			t.Errorf("embed=%+v files=%v", embed, files)
		}
		if embed, _ := permissionMessage(permission.Request{Input: json.RawMessage("broken")}); embed.Description != "```json\nbroken\n```" {
			t.Errorf("broken input must be shown as is: %q", embed.Description)
		}
	})

	t.Run("shows hidden characters", func(t *testing.T) {
		t.Parallel()
		embed, _ := permissionMessage(permission.Request{ToolName: "Ba\u200bsh", Input: json.RawMessage("{\"command\":\"ls \u202e\u2028\u3164\ufe0f\U000e0041\"}"), From: "x\u2066"})
		if embed.Title != `道具を使う許可: Ba\u200bsh` || !strings.Contains(embed.Description, `"ls \u202e\u2028\u3164\ufe0f\udb40\udc41"`) || embed.Fields[0].Value != `x\u2066` {
			t.Errorf("embed=%+v", embed)
		}
	})

	t.Run("fits Discord limits", func(t *testing.T) {
		t.Parallel()
		long := strings.Repeat("a", 2000)
		embed, _ := permissionMessage(permission.Request{ToolName: long, Input: json.RawMessage(`{}`), From: long})
		if title, from := utf8.RuneCountInString(embed.Title), utf8.RuneCountInString(embed.Fields[0].Value); title != 256 || from != 1024 {
			t.Errorf("title=%d from=%d", title, from)
		}
	})

	t.Run("shows which work asks", func(t *testing.T) {
		t.Parallel()
		embed, _ := permissionMessage(permission.Request{ToolName: "Bash", Input: json.RawMessage(`{}`), From: "ルーティン「x」"})
		if len(embed.Fields) != 1 || embed.Fields[0].Name != "どの作業から" || embed.Fields[0].Value != "ルーティン「x」" {
			t.Errorf("fields=%+v", embed.Fields)
		}
	})

	t.Run("long input is attached", func(t *testing.T) {
		t.Parallel()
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
	})
}

func FuzzPermissionMessage(f *testing.F) {
	for _, input := range []string{`{"command":"ls"}`, "{\"command\":\"echo ```\"}", "broken ````", `{"command":"` + strings.Repeat("a", maxPermissionInput) + `"}`, "{\"command\":\"ls \u202e\U000e0041\"}", "broken \u200b", "{\"command\":\"ls \u3164\U000e0100\"}"} {
		f.Add("Bash", []byte(input))
	}
	f.Fuzz(func(t *testing.T, tool string, input []byte) {
		embed, files := permissionMessage(permission.Request{ToolName: tool, Input: input})
		if utf8.RuneCountInString(embed.Title) > 256 || utf8.RuneCountInString(embed.Description) > 4096 {
			t.Errorf("too long for Discord: %+v", embed)
		}
		shown, opened := strings.CutPrefix(embed.Description, "```json\n")
		shown, note, closed := strings.Cut(shown, "\n```")
		if !opened || !closed || strings.Contains(shown, "```") || strings.Contains(note, "添付") != (len(files) == 1) {
			t.Fatalf("description=%q files=%v", embed.Description, files)
		}
		whole, want := shown, strings.ReplaceAll(chars.Reveal(string(input), chars.Hidden), "```", `\u0060\u0060\u0060`)
		if len(files) > 0 {
			b, _ := io.ReadAll(files[0].Reader)
			whole, want = string(b), chars.Reveal(string(input), chars.Hidden)
		}
		if strings.ContainsFunc(strings.Join([]string{embed.Title, shown, whole}, "\n"), chars.Hidden) {
			t.Errorf("hidden characters: %q %q %q", embed.Title, shown, whole)
		}
		if json.Valid(input) {
			if diff := cmp.Diff(jsonTokens(t, string(input)), jsonTokens(t, whole)); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		} else if whole != want {
			t.Errorf("shown %q for %q", whole, want)
		}
	})
}

func jsonTokens(t *testing.T, s string) []json.Token {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var out []json.Token
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%v: %q", err, s)
		}
		out = append(out, token)
	}
}

func Test_permissionComponents(t *testing.T) {
	t.Parallel()
	var got []string
	for _, c := range permissionComponents("k")[0].(discordgo.ActionsRow).Components {
		btn := c.(discordgo.Button)
		got = append(got, btn.Label+"="+btn.CustomID)
	}
	if !slices.Equal(got, []string{"許可=perm:k:allow", "断る=perm:k:deny"}) {
		t.Errorf("got %q", got)
	}
}

func Test_permissionResult(t *testing.T) {
	t.Parallel()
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
