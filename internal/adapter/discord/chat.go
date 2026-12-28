package discord

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

var noMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}

func (b *Bot) postCard(ctx context.Context, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) (string, error) {
	return b.replyCard(ctx, talk.OwnerDM, "", embed, comps)
}

func (b *Bot) replyCard(ctx context.Context, to talk.Place, replyTo string, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) (string, error) {
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return "", err
	}
	msg, err := b.s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      comps,
		AllowedMentions: noMentions,
		Reference:       reference(channelID, replyTo),
	}, discordgo.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("channel %s: %w", channelID, err)
	}
	return msg.ID, nil
}

func reference(channelID, messageID string) *discordgo.MessageReference {
	if messageID == "" {
		return nil
	}
	return &discordgo.MessageReference{MessageID: messageID, ChannelID: channelID, FailIfNotExists: new(false)}
}

func (b *Bot) editCard(ctx context.Context, to talk.Place, messageID string, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) error {
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return err
	}
	embeds := []*discordgo.MessageEmbed{embed}
	if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: messageID, Channel: channelID, Embeds: &embeds, Components: &comps}, discordgo.WithContext(ctx)); err != nil {
		return fmt.Errorf("channel %s: %w", channelID, err)
	}
	return nil
}

func (b *Bot) PostItem(ctx context.Context, it store.Item) (string, error) {
	id, err := b.postCard(ctx, itemEmbed(it), itemComponents(it))
	if err != nil {
		return "", fmt.Errorf("post item: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateItem(ctx context.Context, it store.Item) error {
	if err := b.editCard(ctx, talk.OwnerDM, it.MessageID, itemEmbed(it), itemComponents(it)); err != nil {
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

var outOfReach = []int{discordgo.ErrCodeUnknownMessage, discordgo.ErrCodeUnknownChannel, discordgo.ErrCodeMissingAccess, discordgo.ErrCodePerformedOperationOnArchivedThread}

func hasCode(err error, codes ...int) bool {
	rest, ok := errors.AsType[*discordgo.RESTError](err)
	return ok && rest.Message != nil && slices.Contains(codes, rest.Message.Code)
}

func (b *Bot) DeleteMessage(ctx context.Context, to talk.Place, messageID string) error {
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return err
	}
	err = b.s.ChannelMessageDelete(channelID, messageID, discordgo.WithContext(ctx))
	if hasCode(err, outOfReach...) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

func (b *Bot) PostQuestion(ctx context.Context, q store.Question) (string, error) {
	id, err := b.replyCard(ctx, question.PlaceOf(q), q.RequestID, questionEmbed(q), questionComponents(q))
	if err != nil {
		return "", fmt.Errorf("post question: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateQuestion(ctx context.Context, q store.Question) error {
	if err := b.editCard(ctx, question.PlaceOf(q), q.MessageID, questionEmbed(q), questionComponents(q)); err != nil {
		return fmt.Errorf("edit question: %w", err)
	}
	return nil
}

func (b *Bot) Send(ctx context.Context, to talk.Place, replyTo, text string) error {
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return err
	}
	var errs []error
	chunks := SplitMessage(text, 1900)
	if len(chunks) > 1 {
		defer b.conn.sending.lock(channelID)()
	}
	for n, chunk := range chunks {
		send := &discordgo.MessageSend{Content: chunk, AllowedMentions: noMentions}
		if n == 0 {
			send.Reference = reference(channelID, replyTo)
		}
		if _, err := b.s.ChannelMessageSendComplex(channelID, send, discordgo.WithContext(ctx)); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 && len(errs) < len(chunks) {
		return fmt.Errorf("%w: %w", assistant.ErrPartlySent, errors.Join(errs...))
	}
	return errors.Join(errs...)
}

func (b *Bot) Ack(ctx context.Context, to talk.Place, messageID string) error {
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return err
	}
	if err := b.s.MessageReactionAdd(channelID, messageID, "👀", discordgo.WithContext(ctx)); err != nil {
		return fmt.Errorf("add reaction: %w", err)
	}
	return nil
}

func (b *Bot) ShowTyping(ctx context.Context, to talk.Place) error {
	channelID, err := to.ChannelID(b.dm.id)
	if err != nil {
		return err
	}
	if err := b.s.ChannelTyping(channelID, discordgo.WithContext(ctx)); err != nil {
		return fmt.Errorf("show typing: %w", err)
	}
	return nil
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
