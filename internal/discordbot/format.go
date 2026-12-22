package discordbot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/agent"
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
		Title:       truncate(fmt.Sprintf("#%d %s", it.ID, it.Title), 256),
		Description: truncate(it.Detail, agent.MaxDetail),
		Color:       statusColor[it.Status],
		Footer:      &discordgo.MessageEmbedFooter{Text: kindLabel[it.Kind] + " ・ " + agent.StatusLabel(it.Status)},
	}
	if strings.TrimSpace(it.Action) != "" {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "承認したら実行すること", Value: truncate(it.Action, agent.MaxAction)})
	}
	if len(it.Links) > 0 {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "根拠", Value: truncate(strings.Join(it.Links, "\n"), 1000)})
	}
	if strings.TrimSpace(it.Result) != "" {
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "結果", Value: truncate(it.Result, 1000)})
	}
	return e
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

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func displayName(m *discordgo.Message) string {
	if m.Member != nil && m.Member.Nick != "" {
		return m.Member.Nick
	}
	return m.Author.DisplayName()
}

func messageText(m *discordgo.Message) string {
	var b strings.Builder
	b.WriteString(m.Content)
	for _, at := range m.Attachments {
		fmt.Fprintf(&b, "\n[添付: %s]", at.Filename)
	}
	for _, e := range m.Embeds {
		if e.Title != "" || e.Description != "" {
			fmt.Fprintf(&b, "\n[埋め込み: %s %s]", e.Title, truncate(e.Description, 300))
		}
		for _, f := range e.Fields {
			fmt.Fprintf(&b, "\n[%s: %s]", f.Name, truncate(f.Value, 300))
		}
	}
	return b.String()
}

const maxPermissionInput = 3800

func permissionInput(req permission.Request) string {
	var pretty bytes.Buffer
	if json.Indent(&pretty, req.Input, "", "  ") == nil {
		return pretty.String()
	}
	return string(req.Input)
}

func permissionShown(req permission.Request) (shown string, whole bool) {
	input := strings.ReplaceAll(permissionInput(req), "```", "'''")
	if len([]rune(input)) <= maxPermissionInput {
		return input, true
	}
	return truncate(input, maxPermissionInput), false
}

func permissionEmbed(req permission.Request) *discordgo.MessageEmbed {
	shown, whole := permissionShown(req)
	desc := "```json\n" + shown + "\n```"
	if !whole {
		desc += "\n全文は添付の input.json"
	}
	return &discordgo.MessageEmbed{
		Title:       truncate("道具を使う許可: "+req.ToolName, 256),
		Description: desc,
		Color:       statusColor[store.StatusRunning],
	}
}

func permissionFiles(req permission.Request) []*discordgo.File {
	if _, whole := permissionShown(req); whole {
		return nil
	}
	return []*discordgo.File{{Name: "input.json", ContentType: "application/json", Reader: strings.NewReader(permissionInput(req))}}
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
