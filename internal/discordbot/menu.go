package discordbot

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/clip"
	"github.com/gopherconjp/assie/internal/store"
)

type menuButton struct {
	command, label string
	style          discordgo.ButtonStyle
}

var menuButtons = []menuButton{
	{agent.CommandBoard, "ボードを出し直す", discordgo.PrimaryButton},
	{agent.CommandReflect, "今すぐ消化", discordgo.SecondaryButton},
	{agent.CommandReset, "会話をやり直す", discordgo.DangerButton},
	{agent.CommandModel, "モデル", discordgo.SecondaryButton},
	{agent.CommandMode, "権限モード", discordgo.SecondaryButton},
}

func row(comps ...discordgo.MessageComponent) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: comps}}
}

func (b *Bot) PostMenu(_ context.Context, text string) error {
	btns := make([]discordgo.MessageComponent, len(menuButtons))
	for n, m := range menuButtons {
		btns[n] = discordgo.Button{Label: m.label, Style: m.style, CustomID: menuID{command: m.command}.String()}
	}
	embed := &discordgo.MessageEmbed{Title: "メニュー", Description: text, Color: statusColor[store.StatusRunning]}
	if _, err := b.postCard(embed, row(btns...)); err != nil {
		return fmt.Errorf("post menu: %w", err)
	}
	return nil
}

const pressAgainAfter = 5 * time.Second

type presses struct {
	mu   sync.Mutex
	last map[menuID]time.Time
}

func (p *presses) repeated(c menuID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if last, ok := p.last[c]; ok && now.Sub(last) < pressAgainAfter {
		return true
	}
	if p.last == nil {
		p.last = map[menuID]time.Time{}
	}
	p.last[c] = now
	return false
}

const confirmWithin = 10 * time.Minute

func recent(messageID string) bool {
	at, err := discordgo.SnowflakeTimestamp(messageID)
	return err == nil && time.Since(at) < confirmWithin
}

func (b *Bot) closeConfirm(i *discordgo.InteractionCreate, text string) {
	b.respond(i, discordgo.InteractionResponseUpdateMessage, &discordgo.InteractionResponseData{Content: text, Components: []discordgo.MessageComponent{}})
}

func (b *Bot) pressMenu(i *discordgo.InteractionCreate, c menuID) {
	if i.Message.ChannelID != b.dm || b.presses.repeated(c) {
		b.deferUpdate(i)
		return
	}
	switch {
	case c.confirmed && !recent(i.Message.ID):
		b.closeConfirm(i, "時間がたったので、会話はそのままにしました。やり直すなら、メニューから押し直してください。")
		return
	case c.confirmed:
		b.closeConfirm(i, "会話をやり直します。")
	case c.command == agent.CommandReset:
		b.respond(i, discordgo.InteractionResponseChannelMessageWithSource, &discordgo.InteractionResponseData{
			Content:    "DM の会話を消して、新しく始めます。元には戻せません。やめるなら、何も押さなくてかまいません（ボタンは 10 分で効かなくなります）。",
			Components: row(discordgo.Button{Label: "会話を消してやり直す", Style: discordgo.DangerButton, CustomID: menuID{c.command, true}.String()}),
		})
		return
	case c.command == agent.CommandReflect:
		b.respondEphemeral(i, "未処理の通知の消化を始めます。")
	default:
		b.deferUpdate(i)
	}
	b.converse(agent.Msg{ID: i.Message.ID, Text: c.command})
}

const maxSelectText = 100

func pickerEmbed(p agent.Picker) *discordgo.MessageEmbed {
	if p.Result != "" {
		return &discordgo.MessageEmbed{Title: p.Title, Description: p.Result, Color: statusColor[store.StatusDone]}
	}
	return &discordgo.MessageEmbed{Title: p.Title, Description: p.Text, Color: statusColor[store.StatusOpen]}
}

func (b *Bot) PostPicker(_ context.Context, p agent.Picker) error {
	options := make([]discordgo.SelectMenuOption, len(p.Choices))
	for n, c := range p.Choices {
		options[n] = discordgo.SelectMenuOption{Label: clip.Fit(c.Label, maxSelectText), Value: strconv.Itoa(n), Description: clip.Fit(c.Description, maxSelectText), Default: c.Current}
	}
	menu := discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: pickerID{p.Key}.String(), Options: options}
	if _, err := b.postCard(pickerEmbed(p), row(menu)); err != nil {
		return fmt.Errorf("post picker: %w", err)
	}
	return nil
}

func (b *Bot) UpdatePicker(_ context.Context, messageID string, p agent.Picker) error {
	if err := b.editCard(messageID, pickerEmbed(p), []discordgo.MessageComponent{}); err != nil {
		return fmt.Errorf("edit picker: %w", err)
	}
	return nil
}

func (b *Bot) pick(i *discordgo.InteractionCreate, key string) {
	values := i.MessageComponentData().Values
	if i.Message.ChannelID != b.dm || len(values) != 1 {
		b.deferUpdate(i)
		return
	}
	n, err := strconv.Atoi(values[0])
	if err == nil {
		err = b.owner.Pick(b.ctx, i.Message.ID, key, n)
	}
	if err != nil {
		b.respondEphemeral(i, err.Error())
		return
	}
	b.deferUpdate(i)
}
