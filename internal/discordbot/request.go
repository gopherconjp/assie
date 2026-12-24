package discordbot

import (
	"errors"
	"slices"
	"sync"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/store"
)

type request struct {
	message *discordgo.Message
	done    bool
}

type requests struct {
	mu   sync.Mutex
	kept []request
}

func (r *requests) add(m *discordgo.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kept = append(r.kept, request{message: m})
}

func (r *requests) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.kept, func(q request) bool { return q.message.ID == id })
}

func (r *requests) finish(id string, answered bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.kept, func(q request) bool { return q.message.ID == id })
	switch {
	case i < 0:
	case answered:
		r.kept[i].done = true
	default:
		r.kept = slices.Delete(r.kept, i, i+1)
	}
}

func (r *requests) finished() []*discordgo.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := slices.SortedFunc(slices.Values(r.kept), func(a, b request) int { return store.CompareMessageIDs(a.message.ID, b.message.ID) })
	running := map[string]bool{}
	var out []*discordgo.Message
	for _, q := range kept {
		if !q.done {
			running[q.message.ChannelID] = true
		} else if !running[q.message.ChannelID] {
			out = append(out, q.message)
		}
	}
	return out
}

func (r *requests) forget(id string) {
	r.finish(id, false)
}

func (b *Bot) settleRequests() error {
	var errs []error
	for _, m := range b.requests.finished() {
		if err := b.settleRequest(m); err != nil {
			errs = append(errs, err)
			continue
		}
		b.requests.forget(m.ID)
	}
	return errors.Join(errs...)
}

func (b *Bot) settleRequest(m *discordgo.Message) error {
	if err := b.ingestCtx.Err(); err != nil {
		return err
	}
	ch, err := b.channel(m.ChannelID)
	if err != nil || !b.reads(m, ch) {
		return err
	}
	return b.readUnread(ch, b.parentName(ch), b.inbox.LastSeen(), m.ID)
}
