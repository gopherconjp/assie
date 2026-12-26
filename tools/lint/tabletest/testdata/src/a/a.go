package a

type runner struct{ run func() int }

type counter struct {
	n    int
	step func() int
}

func (c *counter) add(ns ...int) { c.n += len(ns) }

func (c *counter) value() int { return c.n }

func double(n int) int { return n * 2 }

func triple(n int) int { return n * 3 }

func call(r runner) int { return r.run() }

func sum(ns ...int) int { return len(ns) }
