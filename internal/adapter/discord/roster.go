package discord

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

const maxFound = 10

func personOf(m *discordgo.Member) assistant.Person {
	return assistant.Person{ID: m.User.ID, Name: m.DisplayName(), Username: m.User.Username, Bot: m.User.Bot}
}

func (b *Bot) LookUpPerson(ctx context.Context, userID string) (assistant.Person, error) {
	m, err := b.s.GuildMember(b.cfg.GuildID, userID, discordgo.WithContext(ctx))
	if rest, ok := errors.AsType[*discordgo.RESTError](err); ok && rest.Message != nil && slices.Contains([]int{discordgo.ErrCodeUnknownMember, discordgo.ErrCodeUnknownUser}, rest.Message.Code) {
		return assistant.Person{}, assistant.ErrNotInServer
	}
	if err != nil {
		return assistant.Person{}, fmt.Errorf("サーバーにいるかを Discord に確かめられませんでした: %w", err)
	}
	if m.User == nil || m.User.ID != userID {
		return assistant.Person{}, errors.New("確かめた人の user ID が合いません")
	}
	return personOf(m), nil
}

func (b *Bot) FindPeople(ctx context.Context, name string) ([]assistant.Person, error) {
	found, err := b.s.GuildMembersSearch(b.cfg.GuildID, name, maxFound, discordgo.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("サーバーの人を探せませんでした: %w", err)
	}
	var people []assistant.Person
	for _, m := range found {
		if m.User != nil {
			people = append(people, personOf(m))
		}
	}
	return people, nil
}

var plainMarkdown = strings.NewReplacer(
	`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, "[", `\[`, "]", `\]`,
	"(", `\(`, ")", `\)`, "<", `\<`, ">", `\>`, "#", `\#`, "@", `\@`, ":", `\:`,
)

func plainName(name string) string {
	return plainMarkdown.Replace(chars.Reveal(chars.OneLine(name), chars.Hidden))
}

func proposalEmbed(p assistant.Proposal) *discordgo.MessageEmbed {
	title, ask := "運営メンバーに足す提案", "運営メンバーに足しますか"
	if p.Remove {
		title, ask = "運営メンバーから外す提案", "運営メンバーから外しますか"
	}
	e := &discordgo.MessageEmbed{
		Title:       title,
		Description: fmt.Sprintf("%s（%s）を%s\n%s", plainName(p.Person.Name), p.Person.ID, ask, p.Effect),
		Color:       statusColor[store.StatusOpen],
		Fields: []*discordgo.MessageEmbedField{
			{Name: "user ID", Value: p.Person.ID, Inline: true},
			{Name: "ユーザー名", Value: plainName(p.Person.Username), Inline: true},
		},
	}
	if p.Result != "" {
		e.Color = statusColor[store.StatusDone]
		e.Fields = append(e.Fields, &discordgo.MessageEmbedField{Name: "結果", Value: chars.Fit(p.Result, 1000)})
	}
	return e
}

func proposalComponents(p assistant.Proposal) []discordgo.MessageComponent {
	yes, no, style := "足す", "足さない", discordgo.SuccessButton
	if p.Remove {
		yes, no, style = "外す", "外さない", discordgo.DangerButton
	}
	return row(
		discordgo.Button{Label: yes, Style: style, CustomID: proposalID{p.Key, true}.String()},
		discordgo.Button{Label: no, Style: discordgo.SecondaryButton, CustomID: proposalID{p.Key, false}.String()},
	)
}

func (b *Bot) PostProposal(ctx context.Context, p assistant.Proposal) error {
	if _, err := b.postCard(ctx, proposalEmbed(p), proposalComponents(p)); err != nil {
		return fmt.Errorf("post proposal: %w", err)
	}
	return nil
}

func (b *Bot) UpdateProposal(ctx context.Context, messageID string, p assistant.Proposal) error {
	if err := b.editCard(ctx, talk.OwnerDM, messageID, proposalEmbed(p), []discordgo.MessageComponent{}); err != nil {
		return fmt.Errorf("edit proposal: %w", err)
	}
	return nil
}

func (b *Bot) decideMember(ctx context.Context, i *discordgo.InteractionCreate, c proposalID) {
	if i.Message.ChannelID != b.dm.id {
		b.deferUpdate(i)
		return
	}
	if err := b.owner.DecideMember(ctx, i.Message.ID, c.key, c.accept); err != nil {
		b.respondEphemeral(i, err.Error())
		return
	}
	b.deferUpdate(i)
}
