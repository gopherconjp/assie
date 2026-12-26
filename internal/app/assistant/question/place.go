package question

import (
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func PlaceOf(q store.Question) talk.Place {
	switch {
	case q.Guest:
		return talk.Guest(q.ChannelID, q.Member)
	case q.Member != "":
		return talk.Member(q.ChannelID, q.Member)
	case q.ChannelID != "":
		return talk.Channel(q.ChannelID)
	}
	return talk.OwnerDM
}

func SetPlace(q *store.Question, where talk.Place) {
	q.ChannelID, q.Member, q.Guest = where.Channel(), where.Member(), where.Guest()
}
