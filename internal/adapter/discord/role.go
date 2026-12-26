package discord

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/bwmarrin/discordgo"
)

func (b *Bot) ownRoles(self string) ([]string, error) {
	m, err := b.s.GuildMember(b.cfg.GuildID, self)
	if err != nil {
		return nil, fmt.Errorf("get own member: %w", err)
	}
	raw, err := b.s.Request(http.MethodGet, discordgo.EndpointGuildRoles(b.cfg.GuildID), nil)
	if err != nil {
		return nil, fmt.Errorf("get guild roles: %w", err)
	}
	var roles []struct {
		ID   string `json:"id"`
		Tags struct {
			BotID string `json:"bot_id"`
		} `json:"tags"`
	}
	if err := json.Unmarshal(raw, &roles); err != nil {
		return nil, fmt.Errorf("decode guild roles: %w", err)
	}
	var own []string
	for _, role := range roles {
		if role.Tags.BotID != "" && slices.Contains(m.Roles, role.ID) {
			own = append(own, role.ID)
		}
	}
	return own, nil
}
