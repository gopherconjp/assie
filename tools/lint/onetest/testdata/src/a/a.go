package a

type Spec struct{}

func (Spec) Key() string { return "" }

func (*Spec) reset() {}

type list[T any] struct{}

func (*list[T]) Len() int { return 0 }

type pair[K, V any] struct{}

func (pair[K, V]) Swap() {}

func Due() bool { return false }

func parse() {}
