package discord

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

type menuButton struct {
	command, label string
	style          discordgo.ButtonStyle
}

var menuButtons = []menuButton{
	{assistant.CommandBoard, "ボードを出し直す", discordgo.PrimaryButton},
	{menuReflect, "今すぐ消化", discordgo.SecondaryButton},
	{assistant.CommandModel, "モデル", discordgo.SecondaryButton},
	{assistant.CommandMode, "権限モード", discordgo.SecondaryButton},
}

func (b *Bot) PostMenu(ctx context.Context, text string) error {
	btns := make([]discordgo.MessageComponent, len(menuButtons))
	for n, m := range menuButtons {
		btns[n] = discordgo.Button{Label: m.label, Style: m.style, CustomID: menuID{command: m.command}.String()}
	}
	embed := &discordgo.MessageEmbed{Title: "メニュー", Description: text, Color: statusColor[store.StatusRunning]}
	if _, err := b.postCard(ctx, embed, row(btns...)); err != nil {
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

func (b *Bot) pressMenu(ctx context.Context, i *discordgo.InteractionCreate, c menuID) {
	if i.Message.ChannelID != b.dm.id || b.presses.repeated(c) {
		b.deferUpdate(i)
		return
	}
	if c.command == menuReflect {
		b.owner.RequestReflect()
		b.respondEphemeral(i, "未処理の通知の消化を始めます。")
		return
	}
	b.deferUpdate(i)
	b.converse(ctx, assistant.Msg{Place: talk.OwnerDM, ID: i.Message.ID, Text: c.command})
}

const maxSelectText = 100

func pickerEmbed(p setting.Picker) *discordgo.MessageEmbed {
	if p.Result != "" {
		return &discordgo.MessageEmbed{Title: p.Title, Description: p.Result, Color: statusColor[store.StatusDone]}
	}
	return &discordgo.MessageEmbed{Title: p.Title, Description: p.Text, Color: statusColor[store.StatusOpen]}
}

func (b *Bot) PostPicker(ctx context.Context, p setting.Picker) error {
	options := make([]discordgo.SelectMenuOption, len(p.Choices))
	for n, c := range p.Choices {
		options[n] = discordgo.SelectMenuOption{Label: chars.Fit(c.Label, maxSelectText), Value: strconv.Itoa(n), Description: chars.Fit(c.Description, maxSelectText), Default: c.Current}
	}
	menu := discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: pickerID{p.Key}.String(), Options: options}
	if _, err := b.postCard(ctx, pickerEmbed(p), row(menu)); err != nil {
		return fmt.Errorf("post picker: %w", err)
	}
	return nil
}

func (b *Bot) UpdatePicker(ctx context.Context, messageID string, p setting.Picker) error {
	if err := b.editCard(ctx, talk.OwnerDM, messageID, pickerEmbed(p), []discordgo.MessageComponent{}); err != nil {
		return fmt.Errorf("edit picker: %w", err)
	}
	return nil
}

func (b *Bot) pick(ctx context.Context, i *discordgo.InteractionCreate, key string) {
	values := i.MessageComponentData().Values
	if i.Message.ChannelID != b.dm.id || len(values) != 1 {
		b.deferUpdate(i)
		return
	}
	n, err := strconv.Atoi(values[0])
	if err == nil {
		err = b.owner.Pick(ctx, i.Message.ID, key, n)
	}
	if err != nil {
		b.respondEphemeral(i, err.Error())
		return
	}
	b.deferUpdate(i)
}
