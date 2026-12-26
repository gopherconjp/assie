package assistant

type digest struct {
	limit      int
	freshFails int
	trigger    reflectTrigger
	materials  materialCommands
}

func (d *digest) onPass() { d.limit, d.freshFails = min(d.limit*2, maxBatch), 0 }
