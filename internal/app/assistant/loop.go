package assistant

import (
	"context"
	"sync"
	"time"
)

const (
	reflectCheckEvery = 2 * time.Second
	sweepEvery        = time.Minute
)

func (a *Assistant) RequestReflect() { a.digest.Request() }

func (a *Assistant) Reflect(untilStop context.Context) error { return a.digest.Run(untilStop) }

func (a *Assistant) Run(untilStop context.Context) {
	ctx := context.WithoutCancel(untilStop)
	defer a.routines.keepAlive(ctx)()
	var wg sync.WaitGroup
	wg.Go(func() { a.work.Run(untilStop, ctx) })
	wg.Go(func() { a.routines.work(untilStop, ctx) })
	defer wg.Wait()
	tick := time.NewTicker(reflectCheckEvery)
	defer tick.Stop()
	sweepTimer := time.NewTimer(0)
	defer sweepTimer.Stop()
	for {
		select {
		case <-untilStop.Done():
			return
		case <-sweepTimer.C:
			a.work.RunWithin(func() { a.sweep(ctx) })
			sweepTimer.Reset(sweepEvery)
		case <-tick.C:
			a.work.RunWithin(func() { a.digest.ReflectIfDue(untilStop) })
		}
	}
}

func (a *Assistant) sweep(ctx context.Context) {
	if err := a.st.Flush(); err != nil {
		a.log.Error("save state", "err", err)
	}
	a.cards.expireOpen()
	a.questions.Expire()
	a.questions.Sync(ctx)
	a.cards.syncItems(ctx)
	a.digest.NotifyRecovery(ctx)
}
