package discordbot

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
)

func (b *Bot) onInteraction(_ *discordgo.Session, i *discordgo.InteractionCreate) {
	user := i.User
	if i.Member != nil {
		user = i.Member.User
	}
	if user == nil || user.ID != b.cfg.OwnerID {
		b.respondEphemeral(i, "この操作はオーナーだけができます。")
		return
	}
	switch i.Type {
	case discordgo.InteractionMessageComponent:
		if key, allow, ok := parsePermissionID(i.MessageComponentData().CustomID); ok {
			if !b.permissions.answer(key, allow) {
				b.respondEphemeral(i, "この確認はもう終わっています。")
				return
			}
			b.deferUpdate(i)
			return
		}
		if id, choice, ok := parseQuestionID(i.MessageComponentData().CustomID); ok {
			b.answerQuestion(i, id, choice)
			return
		}
		id, act, ok := parseCustomID(i.MessageComponentData().CustomID)
		if !ok {
			return
		}
		if b.agent.Superseded(id, i.Message.ID) {
			b.respondEphemeral(i, "この項目は出し直しました。下にある新しいメッセージのボタンを押してください。")
			return
		}
		if act == agent.ActionReject {
			b.askReason(i, id)
			return
		}
		b.deferUpdate(i)
		go b.decide(id, act, "")
	case discordgo.InteractionModalSubmit:
		data := i.ModalSubmitData()
		id, act, ok := parseCustomID(data.CustomID)
		if !ok {
			return
		}
		b.deferUpdate(i)
		go b.decide(id, act, modalValue(data))
	default:
	}
}

func (b *Bot) decide(id int, act agent.Action, reason string) {
	if err := b.agent.Decide(b.ctx, id, act, reason); err != nil {
		b.log.Warn("decide", "id", id, "action", act, "err", err)
	}
}

func (b *Bot) deferUpdate(i *discordgo.InteractionCreate) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		b.log.Warn("interaction respond", "err", err)
	}
}

func (b *Bot) respondEphemeral(i *discordgo.InteractionCreate, text string) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, Flags: discordgo.MessageFlagsEphemeral},
	}); err != nil {
		b.log.Warn("interaction respond", "err", err)
	}
}

func (b *Bot) askReason(i *discordgo.InteractionCreate, id int) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID: customID(id, agent.ActionReject),
			Title:    "しない理由（任意）",
			Components: []discordgo.MessageComponent{
				discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.TextInput{
						CustomID:    "reason",
						Label:       "理由（次から判断の材料になります）",
						Style:       discordgo.TextInputParagraph,
						Required:    false,
						MaxLength:   500,
						Placeholder: "例: 個人の設定だけで済む話は上げなくていい",
					},
				}},
			},
		},
	})
	if err != nil {
		b.log.Warn("open modal", "err", err)
	}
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

func (b *Bot) answerQuestion(i *discordgo.InteractionCreate, id, choice int) {
	if err := b.agent.Answer(b.ctx, id, i.Message.ID, choice); err != nil {
		b.respondEphemeral(i, err.Error())
		return
	}
	b.deferUpdate(i)
	go b.agent.SyncQuestions(b.ctx)
}

func customID(id int, act agent.Action) string {
	return fmt.Sprintf("item:%d:%s", id, act)
}

func parseCustomID(s string) (int, agent.Action, bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || parts[0] != "item" {
		return 0, "", false
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, "", false
	}
	act := agent.Action(parts[2])
	switch act {
	case agent.ActionApprove, agent.ActionReject, agent.ActionAck, agent.ActionDismiss:
		return id, act, true
	}
	return 0, "", false
}
