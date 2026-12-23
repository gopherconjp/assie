package discordbot

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/store"
)

var noMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}

func (b *Bot) postCard(ctx context.Context, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) (string, error) {
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      comps,
		AllowedMentions: noMentions,
	}, discordgo.WithContext(ctx))
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

func (b *Bot) editCard(ctx context.Context, messageID string, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) error {
	embeds := []*discordgo.MessageEmbed{embed}
	_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: messageID, Channel: b.dm, Embeds: &embeds, Components: &comps}, discordgo.WithContext(ctx))
	return err
}

func (b *Bot) PostItem(ctx context.Context, it store.Item) (string, error) {
	id, err := b.postCard(ctx, itemEmbed(it), itemComponents(it))
	if err != nil {
		return "", fmt.Errorf("post item: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateItem(ctx context.Context, it store.Item) error {
	if err := b.editCard(ctx, it.MessageID, itemEmbed(it), itemComponents(it)); err != nil {
		return fmt.Errorf("edit item: %w", err)
	}
	return nil
}

func (b *Bot) PostPlaceholder(ctx context.Context, it store.Item) (string, error) {
	id, err := b.postCard(ctx, placeholderEmbed(it), nil)
	if err != nil {
		return "", fmt.Errorf("post placeholder: %w", err)
	}
	return id, nil
}

func (b *Bot) DeleteMessage(ctx context.Context, messageID string) error {
	err := b.s.ChannelMessageDelete(b.dm, messageID, discordgo.WithContext(ctx))
	if rest, ok := errors.AsType[*discordgo.RESTError](err); ok && rest.Message != nil && rest.Message.Code == discordgo.ErrCodeUnknownMessage {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

func (b *Bot) PostQuestion(ctx context.Context, q store.Question) (string, error) {
	id, err := b.postCard(ctx, questionEmbed(q), questionComponents(q))
	if err != nil {
		return "", fmt.Errorf("post question: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateQuestion(ctx context.Context, q store.Question) error {
	if err := b.editCard(ctx, q.MessageID, questionEmbed(q), questionComponents(q)); err != nil {
		return fmt.Errorf("edit question: %w", err)
	}
	return nil
}

func (b *Bot) Send(ctx context.Context, to agent.Dest, replyTo, text string) error {
	channelID, err := to.ChannelID(b.dm)
	if err != nil {
		return err
	}
	var errs []error
	for n, chunk := range SplitMessage(text, 1900) {
		send := &discordgo.MessageSend{Content: chunk, AllowedMentions: noMentions}
		if n == 0 && replyTo != "" {
			send.Reference = &discordgo.MessageReference{MessageID: replyTo, ChannelID: channelID, FailIfNotExists: new(false)}
		}
		if _, err := b.s.ChannelMessageSendComplex(channelID, send, discordgo.WithContext(ctx)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (b *Bot) Ack(ctx context.Context, to agent.Dest, messageID string) error {
	channelID, err := to.ChannelID(b.dm)
	if err != nil {
		return err
	}
	return b.s.MessageReactionAdd(channelID, messageID, "👀", discordgo.WithContext(ctx))
}

func (b *Bot) Typing(ctx context.Context, to agent.Dest) error {
	channelID, err := to.ChannelID(b.dm)
	if err != nil {
		return err
	}
	return b.s.ChannelTyping(channelID, discordgo.WithContext(ctx))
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
