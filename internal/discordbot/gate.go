package discordbot

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	respondWithin = 3 * time.Second
	rememberFor   = 2 * time.Minute
	maxHeld       = 500

	resumableClose = 4000
)

type arrival struct {
	event  *discordgo.Event
	passed bool
	held   bool
	at     time.Time
}

func (a arrival) late() bool {
	switch a.event.Struct.(type) {
	case *discordgo.InteractionCreate:
		return time.Since(a.at) >= respondWithin
	case *discordgo.MessageCreate:
		return time.Since(a.at) >= rememberFor
	}
	return false
}

func isReady(a arrival) bool {
	_, ok := a.event.Struct.(*discordgo.Ready)
	return ok
}

func isMessage(a arrival) bool {
	_, ok := a.event.Struct.(*discordgo.MessageCreate)
	return ok
}

type gate struct {
	mu     sync.Mutex
	turn   sync.Mutex
	held   []arrival
	handle func(arrival)
}

func (g *gate) arrive(a arrival) (held bool) {
	g.mu.Lock()
	if g.handle == nil {
		a.held = true
		g.hold(a)
		g.mu.Unlock()
		return true
	}
	g.mu.Unlock()
	g.turn.Lock()
	defer g.turn.Unlock()
	g.handle(a)
	return false
}

func (g *gate) hold(a arrival) {
	g.held = slices.DeleteFunc(g.held, arrival.late)
	if isReady(a) {
		g.held = slices.Insert(slices.DeleteFunc(g.held, isReady), 0, a)
		return
	}
	g.held = append(g.held, a)
	if len(g.held) > maxHeld {
		oldest := max(slices.IndexFunc(g.held, isMessage), 0)
		g.held = slices.Delete(g.held, oldest, oldest+1)
	}
}

func (g *gate) open(handle func(arrival)) {
	g.turn.Lock()
	defer g.turn.Unlock()
	for {
		g.mu.Lock()
		if len(g.held) == 0 {
			g.held, g.handle = nil, handle
			g.mu.Unlock()
			return
		}
		next := g.held[0]
		g.held = g.held[1:]
		g.mu.Unlock()
		if !next.late() {
			handle(next)
		}
	}
}

func decodeEvent(raw json.RawMessage) (*discordgo.Event, error) {
	var e discordgo.Event
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, fmt.Errorf("decode a passed event: %w", err)
	}
	switch e.Type {
	case "MESSAGE_CREATE":
		e.Struct = &discordgo.MessageCreate{}
	case "INTERACTION_CREATE":
		e.Struct = &discordgo.InteractionCreate{}
	default:
		return &e, nil
	}
	if err := json.Unmarshal(e.RawData, e.Struct); err != nil {
		return nil, fmt.Errorf("decode a passed %s: %w", e.Type, err)
	}
	return &e, nil
}

func (b *Bot) Share(in <-chan json.RawMessage, pass func(json.RawMessage) error) {
	b.pass = pass
	go func() {
		for raw := range in {
			e, err := decodeEvent(raw)
			if err != nil {
				b.log.Warn("passed event", "err", err)
				continue
			}
			b.receive(e, true)
		}
	}()
}

func (b *Bot) receive(e *discordgo.Event, passed bool) {
	switch ev := e.Struct.(type) {
	case *discordgo.Ready:
		b.gate.turn.Lock()
		b.learnRoles(ev)
		b.gate.turn.Unlock()
		b.gate.arrive(arrival{event: e, passed: passed, at: time.Now()})
		b.sawReady()
		return
	case *discordgo.MessageCreate, *discordgo.InteractionCreate:
	default:
		return
	}
	if b.gate.arrive(arrival{event: e, passed: passed, at: time.Now()}) && !passed {
		b.passOn(e)
	}
}

func (b *Bot) passOn(e *discordgo.Event) {
	raw, err := json.Marshal(e)
	if err == nil {
		err = b.pass(raw)
	}
	if err != nil {
		b.log.Warn("pass an event to the other version", "type", e.Type, "err", err)
	}
}

func (b *Bot) CatchUp(ctx context.Context) {
	b.onReady()
	b.catchUpDMs(ctx)
}

func (b *Bot) handle(ctx context.Context, a arrival) {
	if isReady(a) {
		if a.held {
			b.onReady()
		} else {
			b.CatchUp(ctx)
		}
		return
	}
	if !b.owner.Accept() {
		if !a.passed {
			b.passOn(a.event)
		}
		return
	}
	defer b.owner.Release()
	switch ev := a.event.Struct.(type) {
	case *discordgo.MessageCreate:
		if a.passed && b.takePassed(ctx, ev.Message) {
			return
		}
		b.onMessage(ctx, b.s, ev)
	case *discordgo.InteractionCreate:
		if b.owner.Take(ev.ID) {
			b.onInteraction(ctx, b.s, ev)
		}
	}
}

func (b *Bot) takePassed(ctx context.Context, m *discordgo.Message) (done bool) {
	switch {
	case m.Author == nil:
		return true
	case m.GuildID == "":
		if m.Author.ID == b.cfg.OwnerID {
			b.catchUpDMs(ctx)
		}
		return false
	case m.GuildID != b.cfg.GuildID || b.request(m):
		return false
	}
	b.answerMember(ctx, m)
	b.ingest <- passedOn{m}
	return true
}
