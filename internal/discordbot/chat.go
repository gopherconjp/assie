package discordbot

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/store"
)

var noMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}

func (b *Bot) postCard(embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) (string, error) {
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      comps,
		AllowedMentions: noMentions,
	})
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

func (b *Bot) editCard(messageID string, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) error {
	embeds := []*discordgo.MessageEmbed{embed}
	_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: messageID, Channel: b.dm, Embeds: &embeds, Components: &comps})
	return err
}

func (b *Bot) PostItem(_ context.Context, it store.Item) (string, error) {
	id, err := b.postCard(itemEmbed(it), itemComponents(it))
	if err != nil {
		return "", fmt.Errorf("post item: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateItem(_ context.Context, it store.Item) error {
	if err := b.editCard(it.MessageID, itemEmbed(it), itemComponents(it)); err != nil {
		return fmt.Errorf("edit item: %w", err)
	}
	return nil
}

func (b *Bot) PostPlaceholder(_ context.Context, it store.Item) (string, error) {
	id, err := b.postCard(placeholderEmbed(it), nil)
	if err != nil {
		return "", fmt.Errorf("post placeholder: %w", err)
	}
	return id, nil
}

func (b *Bot) DeleteMessage(_ context.Context, messageID string) error {
	err := b.s.ChannelMessageDelete(b.dm, messageID)
	if rest, ok := errors.AsType[*discordgo.RESTError](err); ok && rest.Message != nil && rest.Message.Code == discordgo.ErrCodeUnknownMessage {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

func (b *Bot) PostQuestion(_ context.Context, q store.Question) (string, error) {
	id, err := b.postCard(questionEmbed(q), questionComponents(q))
	if err != nil {
		return "", fmt.Errorf("post question: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateQuestion(_ context.Context, q store.Question) error {
	if err := b.editCard(q.MessageID, questionEmbed(q), questionComponents(q)); err != nil {
		return fmt.Errorf("edit question: %w", err)
	}
	return nil
}

func (b *Bot) Send(_ context.Context, channelID, replyTo, text string) error {
	to := b.to(channelID)
	var errs []error
	for n, chunk := range SplitMessage(text, 1900) {
		send := &discordgo.MessageSend{Content: chunk, AllowedMentions: noMentions}
		if n == 0 && replyTo != "" {
			send.Reference = &discordgo.MessageReference{MessageID: replyTo, ChannelID: to, FailIfNotExists: new(false)}
		}
		if _, err := b.s.ChannelMessageSendComplex(to, send); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (b *Bot) Ack(_ context.Context, channelID, messageID string) error {
	return b.s.MessageReactionAdd(b.to(channelID), messageID, "👀")
}

func (b *Bot) Typing(ctx context.Context, channelID string) error {
	return b.s.ChannelTyping(b.to(channelID), discordgo.WithContext(ctx))
}

func (b *Bot) Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error) {
	ch, err := b.channel(channelID)
	if err != nil {
		return nil, err
	}
	evs, err := b.messages(ctx, ch, min(limit*beforeOverfetch, 100), messageID, "")
	if err != nil {
		return nil, err
	}
	return b.lastRead(evs, limit), nil
}

const beforeOverfetch = 4

func (b *Bot) lastRead(evs []store.Event, limit int) []store.Event {
	evs = slices.DeleteFunc(evs, func(ev store.Event) bool { return b.ignored(ev.AuthorID) })
	return evs[max(len(evs)-limit, 0):]
}

func (b *Bot) messages(ctx context.Context, ch *discordgo.Channel, limit int, before, around string) ([]store.Event, error) {
	msgs, err := b.s.ChannelMessages(ch.ID, limit, before, "", around, discordgo.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("messages in %s: %w", ch.ID, err)
	}
	return b.events(msgs, ch), nil
}

func (b *Bot) to(channelID string) string {
	if channelID == "" {
		return b.dm
	}
	return channelID
}
