package discord

import (
	"context"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

type intake interface{ markIntake() }

type (
	missed   struct{ again bool }
	arrived  struct{ message *discordgo.Message }
	finished struct {
		message  *discordgo.Message
		answered bool
	}
)

func (missed) markIntake()   {}
func (arrived) markIntake()  {}
func (finished) markIntake() {}

type ingestion struct {
	queue   chan intake
	ctx     context.Context
	stop    context.CancelFunc
	leaving context.Context
	leave   context.CancelFunc
	running sync.WaitGroup
	retry   *time.Timer
}

func newIngestion() *ingestion {
	ctx, stop := context.WithCancel(context.Background())
	leaving, leave := context.WithCancel(context.Background())
	return &ingestion{queue: make(chan intake, 1000), ctx: ctx, stop: stop, leaving: leaving, leave: leave}
}

func (g *ingestion) next() (in intake, ok bool) {
	select {
	case in = <-g.queue:
		return in, true
	default:
	}
	select {
	case <-g.leaving.Done():
		return nil, false
	case <-g.ctx.Done():
		return nil, false
	case in = <-g.queue:
		return in, true
	}
}

func (g *ingestion) finish() {
	g.leave()
	giveUp := time.AfterFunc(closeWithin, g.stop)
	g.running.Wait()
	giveUp.Stop()
	g.stop()
}

func (g *ingestion) scheduleRetry(behind bool) {
	if g.retry != nil {
		g.retry.Stop()
	}
	if !behind {
		return
	}
	ctx := g.ctx
	g.retry = time.AfterFunc(catchUpEvery, func() {
		if ctx.Err() != nil {
			return
		}
		select {
		case g.queue <- missed{again: true}:
		case <-ctx.Done():
		}
	})
}
