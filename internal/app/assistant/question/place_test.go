package question

import (
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func TestPlaceOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		q    store.Question
		want talk.Place
	}{
		{store.Question{}, talk.OwnerDM},
		{store.Question{ChannelID: "c9"}, talk.Channel("c9")},
		{store.Question{ChannelID: "c9", Member: "21"}, talk.Member("c9", "21")},
		{store.Question{ChannelID: "c9", Member: "99", Guest: true}, talk.Guest("c9", "99")},
	} {
		if got := PlaceOf(c.q); got != c.want {
			t.Errorf("%+v: place=%+v", c.q, got)
		}
	}
}

func TestSetPlace(t *testing.T) {
	t.Parallel()
	for _, where := range []talk.Place{talk.OwnerDM, talk.Channel("c9"), talk.Member("c9", "21"), talk.Guest("c9", "99")} {
		var q store.Question
		if SetPlace(&q, where); PlaceOf(q) != where {
			t.Errorf("%+v: question=%+v", where, q)
		}
	}
}
