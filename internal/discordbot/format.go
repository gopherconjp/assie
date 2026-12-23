package discordbot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/clip"
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

var kindLabel = map[store.Kind]string{
	store.KindTask:   "やること",
	store.KindDecide: "決めること",
	store.KindInfo:   "お知らせ",
}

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
		Footer:      &discordgo.MessageEmbedFooter{Text: kindLabel[it.Kind] + " ・ " + agent.StatusLabel(it.Status)},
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

func button(id int, act agent.Action, label string, style discordgo.ButtonStyle) discordgo.Button {
	return discordgo.Button{CustomID: customID(id, act), Label: label, Style: style}
}

func itemComponents(it store.Item) []discordgo.MessageComponent {
	var btns []discordgo.MessageComponent
	switch {
	case it.Status == store.StatusFailed:
		btns = []discordgo.MessageComponent{
			button(it.ID, agent.ActionApprove, "もう一度", discordgo.PrimaryButton),
			button(it.ID, agent.ActionReject, "しない", discordgo.SecondaryButton),
		}
	case it.Status != store.StatusOpen:
		return []discordgo.MessageComponent{}
	case it.Kind == store.KindInfo:
		btns = []discordgo.MessageComponent{
			button(it.ID, agent.ActionAck, "既読", discordgo.PrimaryButton),
			button(it.ID, agent.ActionDismiss, "不要", discordgo.SecondaryButton),
		}
	default:
		btns = []discordgo.MessageComponent{
			button(it.ID, agent.ActionApprove, "する", discordgo.SuccessButton),
			button(it.ID, agent.ActionReject, "しない", discordgo.DangerButton),
		}
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: btns}}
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
		input = pretty.String()
	}
	escaped := strings.ReplaceAll(input, "```", "'''")
	shown := clip.Fit(escaped, maxPermissionInput)
	embed := &discordgo.MessageEmbed{
		Title:       clip.Fit("道具を使う許可: "+req.ToolName, 256),
		Description: "```json\n" + shown + "\n```",
		Color:       statusColor[store.StatusRunning],
	}
	if shown != escaped {
		embed.Description += "\n全文は添付の input.json"
		return embed, []*discordgo.File{{Name: "input.json", ContentType: "application/json", Reader: strings.NewReader(input)}}
	}
	return embed, nil
}

func permissionComponents(key string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "許可", Style: discordgo.SuccessButton, CustomID: "perm:" + key + ":allow"},
		discordgo.Button{Label: "断る", Style: discordgo.DangerButton, CustomID: "perm:" + key + ":deny"},
	}}}
}

func parsePermissionID(s string) (key string, allow, ok bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || parts[0] != "perm" || (parts[2] != "allow" && parts[2] != "deny") {
		return "", false, false
	}
	return parts[1], parts[2] == "allow", true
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
	case q.Answered():
		color, footer = statusColor[store.StatusDone], "答えました"
	case q.Expired && q.Routine != "":
		color, footer = statusColor[store.StatusRejected], "時間切れ（まだ要るなら、ルーティンがもう一度尋ねます）"
	case q.Expired:
		color, footer = statusColor[store.StatusRejected], "時間切れ（答えは DM に書いてください）"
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
		btns[n] = discordgo.Button{Label: optionLabel(q, n), Style: style, CustomID: fmt.Sprintf("ask:%d:%d", q.ID, n)}
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: btns}}
}

func parseQuestionID(s string) (id, choice int, ok bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || parts[0] != "ask" {
		return 0, 0, false
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	choice, err = strconv.Atoi(parts[2])
	return id, choice, err == nil
}
