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

func (a *Assistant) RequestReflect() { a.digest.request() }

func (a *Assistant) Reflect(untilStop context.Context) error { return a.digest.run(untilStop) }

func (a *Assistant) Run(untilStop context.Context) {
	ctx := context.WithoutCancel(untilStop)
	defer a.keepAlive(ctx)()
	var wg sync.WaitGroup
	wg.Go(func() { a.work.run(untilStop, ctx, a.work.jobs) })
	wg.Go(func() { a.work.run(untilStop, ctx, a.work.guestJobs) })
	wg.Go(func() { a.workRoutines(untilStop, ctx) })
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
			a.work.load.runWithin(func() { a.sweep(ctx) })
			sweepTimer.Reset(sweepEvery)
		case <-tick.C:
			a.work.load.runWithin(func() { a.digest.reflectIfDue(untilStop) })
		}
	}
}

func (a *Assistant) sweep(ctx context.Context) {
	if err := a.st.Flush(); err != nil {
		a.log.Error("save state", "err", err)
	}
	a.posts.cards.expireOpen()
	a.posts.questions.Expire()
	a.posts.questions.Sync(ctx)
	a.posts.cards.syncItems(ctx)
	a.digest.notifyRecovery(ctx)
}
