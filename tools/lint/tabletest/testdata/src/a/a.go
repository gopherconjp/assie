package a

type runner struct{ run func() int }

type counter struct{ n int }

func double(n int) int { return n * 2 }

func triple(n int) int { return n * 3 }

func call(r runner) int { return r.run() }

func sum(ns ...int) int { return len(ns) }
