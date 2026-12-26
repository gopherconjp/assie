package talk

import (
	"errors"

	"github.com/gopherconjp/assie/internal/app/store"
)

var ErrNoPlace = errors.New("送り先のチャンネル ID がありません")

type Place struct {
	dm      bool
	channel string
	member  string
	guest   bool
}

var OwnerDM = Place{dm: true}

func Channel(id string) Place {
	return Place{channel: id}
}

func Member(channelID, userID string) Place {
	if channelID == "" || userID == "" {
		return Place{}
	}
	return Place{channel: channelID, member: userID}
}

func Guest(channelID, userID string) Place {
	p := Member(channelID, userID)
	p.guest = p.member != ""
	return p
}

func OfQuestion(q store.Question) Place {
	switch {
	case q.Guest:
		return Guest(q.ChannelID, q.Member)
	case q.Member != "":
		return Member(q.ChannelID, q.Member)
	case q.ChannelID != "":
		return Channel(q.ChannelID)
	}
	return OwnerDM
}

func (p Place) Channel() string {
	return p.channel
}

func (p Place) Member() string {
	return p.member
}

func (p Place) Guest() bool {
	return p.guest
}

func (p Place) Who() string {
	if p.guest {
		return "<@" + p.member + ">（discord.member_ids にない人）"
	}
	return "運営メンバー <@" + p.member + ">"
}

func (p Place) ChannelID(dm string) (string, error) {
	switch {
	case p.dm:
		return dm, nil
	case p.channel != "":
		return p.channel, nil
	}
	return "", ErrNoPlace
}

func (p Place) Key() string {
	if p.guest {
		return p.channel + "/guest/" + p.member
	}
	if p.member != "" {
		return p.channel + "/" + p.member
	}
	return p.channel
}
