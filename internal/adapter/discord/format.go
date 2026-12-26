package discord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/clip"
)

var statusColor = map[store.Status]int{
	store.StatusOpen:     0xF0B232,
	store.StatusRunning:  0x5865F2,
	store.StatusDone:     0x23A55A,
	store.StatusRejected: 0x80848E,
	store.StatusFailed:   0xF23F43,
}

func itemEmbed(it store.Item) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{
		Title:       itemTitle(it),
		Description: clip.Fit(it.Detail, store.MaxDetail),
		Color:       statusColor[it.Status],
		Footer:      &discordgo.MessageEmbedFooter{Text: it.Kind.Label() + " ・ " + it.Status.Label()},
	}
	if strings.TrimSpace(it.Action) != "" {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "承認したら実行すること", Value: clip.Fit(it.Action, store.MaxAction)})
	}
	if len(it.Links) > 0 {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "根拠", Value: clip.Fit(strings.Join(it.Links, "\n"), 1000)})
	}
	if strings.TrimSpace(it.Result) != "" {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "結果", Value: clip.Fit(it.Result, 1000)})
	}
	return e
}

func placeholderEmbed(it store.Item) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       itemTitle(it),
		Description: "出し直しています。このまま変わらなければ、この項目のボタンは別のメッセージにあります。",
		Color:       statusColor[store.StatusRejected],
	}
}

func itemTitle(it store.Item) string {
	return clip.Fit(fmt.Sprintf("#%d %s", it.ID, it.Title), 256)
}

func button(id int, act assistant.Action, label string, style discordgo.ButtonStyle) discordgo.Button {
	return discordgo.Button{CustomID: itemID{id, act}.String(), Label: label, Style: style}
}

func itemComponents(it store.Item) []discordgo.MessageComponent {
	var btns []discordgo.MessageComponent
	switch {
	case it.Status == store.StatusFailed:
		btns = []discordgo.MessageComponent{
			button(it.ID, assistant.ActionApprove, "もう一度", discordgo.PrimaryButton),
			button(it.ID, assistant.ActionReject, "しない", discordgo.SecondaryButton),
		}
	case it.Status != store.StatusOpen:
		return []discordgo.MessageComponent{}
	case it.Kind == store.KindInfo:
		btns = []discordgo.MessageComponent{
			button(it.ID, assistant.ActionAck, "既読", discordgo.PrimaryButton),
			button(it.ID, assistant.ActionDismiss, "不要", discordgo.SecondaryButton),
		}
	default:
		btns = []discordgo.MessageComponent{
			button(it.ID, assistant.ActionApprove, "する", discordgo.SuccessButton),
			button(it.ID, assistant.ActionReject, "しない", discordgo.DangerButton),
		}
	}
	return row(btns...)
}

func row(comps ...discordgo.MessageComponent) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: comps}}
}

func SplitMessage(text string, n int) []string {
	r := []rune(text)
	if len(r) == 0 {
		return nil
	}
	var out []string
	for len(r) > n {
		cut := n
		for i := n; i > n/2; i-- {
			if r[i-1] == '\n' {
				cut = i
				break
			}
		}
		out = append(out, string(r[:cut]))
		r = r[cut:]
	}
	return append(out, string(r))
}

func displayName(m *discordgo.Message) string {
	if m.Member != nil && m.Member.Nick != "" {
		return m.Member.Nick
	}
	return m.Author.DisplayName()
}

func fileNames(m *discordgo.Message) []string {
	var names []string
	for _, at := range m.Attachments {
		names = append(names, at.Filename)
	}
	return names
}

func messageText(m *discordgo.Message) string {
	var b strings.Builder
	b.WriteString(m.Content)
	for _, name := range fileNames(m) {
		fmt.Fprintf(&b, "\n[添付: %s]", name)
	}
	for _, e := range m.Embeds {
		if e.Title != "" || e.Description != "" {
			fmt.Fprintf(&b, "\n[埋め込み: %s %s]", e.Title, clip.Fit(e.Description, 300))
		}
		for _, f := range e.Fields {
			fmt.Fprintf(&b, "\n[%s: %s]", f.Name, clip.Fit(f.Value, 300))
		}
	}
	return b.String()
}

const maxPermissionInput = 3800

func permissionMessage(req permission.Request) (*discordgo.MessageEmbed, []*discordgo.File) {
	input := string(req.Input)
	var pretty bytes.Buffer
	if json.Indent(&pretty, req.Input, "", "  ") == nil {
		input = strings.TrimSpace(pretty.String())
	}
	input = revealHidden(input)
	escaped := strings.ReplaceAll(input, "```", `\u0060\u0060\u0060`)
	shown := clip.Fit(escaped, maxPermissionInput)
	embed := &discordgo.MessageEmbed{
		Title:       clip.Fit("道具を使う許可: "+revealHidden(req.ToolName), 256),
		Description: "```json\n" + shown + "\n```",
		Color:       statusColor[store.StatusRunning],
	}
	if req.From != "" {
		embed.Fields = []*discordgo.MessageEmbedField{{Name: "どの作業から", Value: clip.Fit(revealHidden(req.From), 1024)}}
	}
	if shown != escaped {
		embed.Description += "\n全文は添付の input.json"
		return embed, []*discordgo.File{{Name: "input.json", ContentType: "application/json", Reader: strings.NewReader(input)}}
	}
	return embed, nil
}

func revealHidden(s string) string {
	var b strings.Builder
	for i := strings.IndexFunc(s, question.Hidden); i >= 0; i = strings.IndexFunc(s, question.Hidden) {
		r, size := utf8.DecodeRuneInString(s[i:])
		b.WriteString(s[:i])
		for _, unit := range utf16.AppendRune(nil, r) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
		s = s[i+size:]
	}
	return b.String() + s
}

func permissionComponents(key string) []discordgo.MessageComponent {
	return row(
		discordgo.Button{Label: "許可", Style: discordgo.SuccessButton, CustomID: permissionID{key, true}.String()},
		discordgo.Button{Label: "断る", Style: discordgo.DangerButton, CustomID: permissionID{key, false}.String()},
	)
}

func permissionResult(d permission.Decision, timedOut bool) string {
	switch {
	case d.Allow:
		return "許可しました"
	case timedOut:
		return "時間切れ（断りました）"
	}
	return "断りました"
}

func optionLabel(q store.Question, n int) string {
	if n == 0 && q.Recommended {
		return q.Options[n].Label + "（推奨）"
	}
	return q.Options[n].Label
}

func questionEmbed(q store.Question) *discordgo.MessageEmbed {
	title, color, footer := "質問", statusColor[store.StatusOpen], "ボタンで選ぶか、DM に書いて答えてください"
	if q.Routine != "" {
		title, footer = "ルーティン「"+q.Routine+"」からの質問", "ボタンで選ぶか、このメッセージに返信して答えてください"
	}
	switch {
	case q.Member != "":
		footer = "答えられるのは、頼んだ人とオーナーだけです。頼んだ人は、このメッセージにメンション付きで返信して答えてもかまいません"
	case q.ChannelID != "":
		footer = "答えられるのは、オーナーだけです。ボタンで選ぶか、このメッセージにメンション付きで返信して答えてください"
	}
	if q.Answered() {
		color, footer = statusColor[store.StatusDone], "答えました"
	}
	e := &discordgo.MessageEmbed{Title: title, Description: q.Text, Color: color, Footer: &discordgo.MessageEmbedFooter{Text: footer}}
	for n, o := range q.Options {
		name := optionLabel(q, n)
		if q.Chosen != nil && *q.Chosen == n {
			name = "✅ " + name
		}
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: name, Value: o.Description})
	}
	if q.Then != "" {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "答えのあとにすること", Value: "```\n" + q.Then + "\n```"})
	}
	return e
}

func questionComponents(q store.Question) []discordgo.MessageComponent {
	if q.Closed() {
		return []discordgo.MessageComponent{}
	}
	btns := make([]discordgo.MessageComponent, len(q.Options))
	for n := range q.Options {
		style := discordgo.SecondaryButton
		if n == 0 && q.Recommended {
			style = discordgo.PrimaryButton
		}
		btns[n] = discordgo.Button{Label: optionLabel(q, n), Style: style, CustomID: questionID{q.ID, n}.String()}
	}
	return row(btns...)
}
