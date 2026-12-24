package discordbot

import (
	"context"
	"slices"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/store"
)

type request struct {
	id, channelID string
	done          bool
}

type requests struct {
	mu   sync.Mutex
	kept []request
}

func (r *requests) add(m *discordgo.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kept = append(r.kept, request{id: m.ID, channelID: m.ChannelID})
}

func (r *requests) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.kept, func(q request) bool { return q.id == id })
}

func (r *requests) finish(m *discordgo.Message) (upTo string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	running := ""
	for i := range r.kept {
		q := &r.kept[i]
		if q.id == m.ID {
			q.done = true
		}
		if q.channelID == m.ChannelID && !q.done && (running == "" || store.CompareMessageIDs(q.id, running) < 0) {
			running = q.id
		}
	}
	for _, q := range r.kept {
		if q.channelID == m.ChannelID && q.done && (running == "" || store.CompareMessageIDs(q.id, running) < 0) && store.CompareMessageIDs(upTo, q.id) < 0 {
			upTo = q.id
		}
	}
	return upTo
}

func (r *requests) forget(channelID, upTo string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kept = slices.DeleteFunc(r.kept, func(q request) bool {
		return q.channelID == channelID && q.done && store.CompareMessageIDs(q.id, upTo) <= 0
	})
}

func (b *Bot) finishRequest(m *discordgo.Message) error {
	upTo := b.requests.finish(m)
	if upTo == "" {
		return nil
	}
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		return err
	}
	if b.reads(m, ch) {
		ctx, cancel := context.WithTimeout(context.Background(), closeWithin)
		defer cancel()
		if err := b.readUnread(ctx, ch, b.parentName(ch), b.inbox.LastSeen(), upTo); err != nil {
			return err
		}
	}
	b.requests.forget(m.ChannelID, upTo)
	return nil
}

func (b *Bot) finishRequestsLeft() {
	for {
		select {
		case in := <-b.ingest:
			if in, ok := in.(finished); ok {
				if err := b.finishRequest(in.message); err != nil {
					b.log.Error("finish a request", "err", err)
				}
			}
		default:
			return
		}
	}
}
