package a

import "github.com/gopherconjp/assie/b"

type chat interface {
	Send(text string)
	Close()
}

type anything interface{}

type number interface{ ~int | ~string }

type list[T any] interface{ All() []T }

type real struct{}

func (real) Send(string) {}

func (real) Close() {}

var _ b.Asker
