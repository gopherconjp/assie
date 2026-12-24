package discordbot

import (
	"context"
	"fmt"

	"github.com/bwmarrin/discordgo"
)

type Messenger struct {
	s       *discordgo.Session
	ownerID string
}

func NewMessenger(ownerID, token string) (*Messenger, error) {
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("discord session: %w", err)
	}
	return &Messenger{s: s, ownerID: ownerID}, nil
}

func (m *Messenger) Send(ctx context.Context, text string) error {
	dm, err := m.s.UserChannelCreate(m.ownerID, discordgo.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("open DM with owner: %w", err)
	}
	if _, err := m.s.ChannelMessageSendComplex(dm.ID, &discordgo.MessageSend{Content: text, AllowedMentions: noMentions}, discordgo.WithContext(ctx)); err != nil {
		return fmt.Errorf("send DM to owner: %w", err)
	}
	return nil
}
