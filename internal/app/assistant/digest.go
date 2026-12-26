package assistant

type digest struct {
	limit      int
	freshFails int
	trigger    reflectTrigger
	materials  materialCommands
}

func (d *digest) onBatchFail(size int) { d.limit = size / 2 }

func (d *digest) onFreshFail() { d.freshFails++ }

func (d *digest) keepsFailing() bool { return d.freshFails >= maxFreshFails }

func (d *digest) onPass() { d.limit, d.freshFails = min(d.limit*2, maxBatch), 0 }
