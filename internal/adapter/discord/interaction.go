package discord

import (
	"context"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant/board"
)

func (b *Bot) onInteraction(ctx context.Context, _ *discordgo.Session, i *discordgo.InteractionCreate) {
	user := i.User
	if i.Member != nil {
		user = i.Member.User
	}
	if q, ok := pressedAs[questionID](i); ok && user != nil {
		b.answerQuestion(ctx, i, user.ID, q)
		return
	}
	if c, ok := pressedAs[permissionID](i); ok && user != nil {
		b.answerPermission(i, user.ID, c)
		return
	}
	if user == nil || user.ID != b.cfg.OwnerID {
		b.respondEphemeral(i, onlyOwner)
		return
	}
	switch i.Type {
	case discordgo.InteractionMessageComponent:
		switch c := parseCustomID(i.MessageComponentData().CustomID).(type) {
		case pickerID:
			b.pick(ctx, i, c.key)
		case proposalID:
			b.decideMember(ctx, i, c)
		case menuID:
			b.pressMenu(ctx, i, c)
		case itemID:
			if b.owner.Superseded(c.id, i.Message.ID) {
				b.respondEphemeral(i, "この項目は出し直しました。下にある新しいメッセージのボタンを押してください。")
				return
			}
			if c.act == board.Reject {
				b.askReason(i, c.id)
				return
			}
			b.deferUpdate(i)
			b.owner.Go(func() { b.decide(ctx, c.id, c.act, "") })
		}
	case discordgo.InteractionModalSubmit:
		data := i.ModalSubmitData()
		c, ok := parseCustomID(data.CustomID).(itemID)
		if !ok {
			return
		}
		b.deferUpdate(i)
		b.owner.Go(func() { b.decide(ctx, c.id, c.act, modalValue(data)) })
	case discordgo.InteractionPing, discordgo.InteractionApplicationCommand, discordgo.InteractionApplicationCommandAutocomplete:
	}
}

const onlyOwner = "この操作はオーナーだけができます。"

func (b *Bot) answerPermission(i *discordgo.InteractionCreate, userID string, c permissionID) {
	pending, ok := b.permissions.find(c.key)
	if !ok {
		b.respondEphemeral(i, "この確認はもう終わっています。")
		return
	}
	if !b.mayAnswer(userID, pending) {
		refusal := onlyOwner
		if pending.member != "" {
			refusal = "この許可に答えられるのは、運営メンバーのうち頼んだ本人と、オーナーだけです。"
		}
		b.respondEphemeral(i, refusal)
		return
	}
	pending.settle(c.allow)
	b.deferUpdate(i)
}

func (b *Bot) decide(ctx context.Context, id int, act board.Action, reason string) {
	if err := b.owner.Decide(ctx, id, act, reason); err != nil {
		b.log.Warn("decide", "id", id, "action", act, "err", err)
	}
}

func (b *Bot) deferUpdate(i *discordgo.InteractionCreate) {
	b.respond(i, discordgo.InteractionResponseDeferredMessageUpdate, nil)
}

func (b *Bot) respondEphemeral(i *discordgo.InteractionCreate, text string) {
	b.respond(i, discordgo.InteractionResponseChannelMessageWithSource, &discordgo.InteractionResponseData{Content: text, Flags: discordgo.MessageFlagsEphemeral})
}

func (b *Bot) respond(i *discordgo.InteractionCreate, kind discordgo.InteractionResponseType, data *discordgo.InteractionResponseData) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: kind, Data: data}); err != nil {
		b.log.Warn("interaction respond", "err", err)
	}
}

func (b *Bot) askReason(i *discordgo.InteractionCreate, id int) {
	b.respond(i, discordgo.InteractionResponseModal, &discordgo.InteractionResponseData{
		CustomID: itemID{id, board.Reject}.String(),
		Title:    "しない理由（任意）",
		Components: row(discordgo.TextInput{
			CustomID:    "reason",
			Label:       "理由（次から判断の材料になります）",
			Style:       discordgo.TextInputParagraph,
			Required:    false,
			MaxLength:   500,
			Placeholder: "例: 個人の設定だけで済む話は上げなくていい",
		}),
	})
}

func modalValue(data discordgo.ModalSubmitInteractionData) string {
	for _, c := range data.Components {
		row, ok := c.(*discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, cc := range row.Components {
			if ti, ok := cc.(*discordgo.TextInput); ok && ti.CustomID == "reason" {
				return strings.TrimSpace(ti.Value)
			}
		}
	}
	return ""
}

func pressedAs[ID any](i *discordgo.InteractionCreate) (id ID, ok bool) {
	if i.Type != discordgo.InteractionMessageComponent {
		return id, false
	}
	id, ok = parseCustomID(i.MessageComponentData().CustomID).(ID)
	return id, ok
}

func (b *Bot) answerQuestion(ctx context.Context, i *discordgo.InteractionCreate, userID string, q questionID) {
	if err := b.owner.Answer(ctx, userID, q.id, i.Message.ID, q.choice); err != nil {
		b.respondEphemeral(i, err.Error())
		return
	}
	b.deferUpdate(i)
	b.owner.Go(func() { b.owner.SyncQuestions(ctx) })
}
