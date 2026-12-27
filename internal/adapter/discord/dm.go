package discord

import (
	"fmt"
	"sync"

	"github.com/bwmarrin/discordgo"
)

type ownerDM struct {
	id      string
	opened  *discordgo.Channel
	taking  sync.Mutex
	sending sync.Mutex
	behind  bool
}

func (d *ownerDM) open(s *discordgo.Session, ownerID string) (*discordgo.Channel, error) {
	if d.opened != nil {
		return d.opened, nil
	}
	dm, err := s.UserChannelCreate(ownerID)
	if err != nil {
		return nil, fmt.Errorf("open DM with owner: %w", err)
	}
	d.opened = dm
	return dm, nil
}

func (d *ownerDM) markBehind() {
	d.taking.Lock()
	defer d.taking.Unlock()
	d.behind = true
}
