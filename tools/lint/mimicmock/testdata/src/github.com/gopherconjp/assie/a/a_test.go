package a

import (
	"io"

	"github.com/gopherconjp/assie/b"
)

type fakeChat struct{ sent []string } // want `chat の代役を手で書いている`

func (f *fakeChat) Send(text string) { f.sent = append(f.sent, text) }

func (*fakeChat) Close() {}

type askFunc func(string) bool // want `Asker の代役を手で書いている`

func (f askFunc) Ask(text string) bool { return f(text) }

type partly struct { // want `chat の代役を手で書いている`
	chat
	sent int
}

var unset = struct{ b.Asker }{} // want `Asker の代役を手で書いている`

type half struct{}

func (half) Send(string) {}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

type fixture struct{ chat chat }

type wider interface {
	chat
	Open()
}

type numbers struct{}

func (numbers) All() []int { return nil }

var _ = struct{ name string }{}

func local() {
	type inner struct{ b.Asker } // want `Asker の代役を手で書いている`
	_ = inner{}
}
