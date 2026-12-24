package discordbot

import (
	"context"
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
	event *discordgo.Event
	held  bool
	at    time.Time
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

func (g *gate) arrive(a arrival) {
	g.mu.Lock()
	if g.handle == nil {
		a.held = true
		g.hold(a)
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	g.turn.Lock()
	defer g.turn.Unlock()
	g.handle(a)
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

func (b *Bot) receive(e *discordgo.Event) {
	switch ev := e.Struct.(type) {
	case *discordgo.Ready:
		b.gate.turn.Lock()
		b.learnRoles(ev)
		b.gate.turn.Unlock()
		b.gate.arrive(arrival{event: e, at: time.Now()})
		b.sawReady()
		return
	case *discordgo.MessageCreate, *discordgo.InteractionCreate:
	default:
		return
	}
	b.gate.arrive(arrival{event: e, at: time.Now()})
}

func (b *Bot) CatchUp(ctx context.Context) {
	b.onReady()
	b.catchUpDMs(ctx)
}

func (b *Bot) handle(ctx context.Context, a arrival) {
	if isReady(a) {
		b.onReady()
		if !a.held {
			b.catchUpDMs(ctx)
		}
		return
	}
	if !b.owner.Accept() {
		return
	}
	defer b.owner.Release()
	switch ev := a.event.Struct.(type) {
	case *discordgo.MessageCreate:
		b.onMessage(ctx, b.s, ev)
	case *discordgo.InteractionCreate:
		if b.owner.Take(ev.ID) {
			b.onInteraction(ctx, b.s, ev)
		}
	}
}
