package dest

import (
	"errors"

	"github.com/gopherconjp/assie/internal/app/store"
)

var ErrNone = errors.New("送り先のチャンネル ID がありません")

type Dest struct {
	dm      bool
	channel string
	member  string
	guest   bool
}

var OwnerDM = Dest{dm: true}

func Channel(id string) Dest {
	return Dest{channel: id}
}

func Member(channelID, userID string) Dest {
	if channelID == "" || userID == "" {
		return Dest{}
	}
	return Dest{channel: channelID, member: userID}
}

func Guest(channelID, userID string) Dest {
	d := Member(channelID, userID)
	d.guest = d.member != ""
	return d
}

func OfQuestion(q store.Question) Dest {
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

func (d Dest) Channel() string {
	return d.channel
}

func (d Dest) Member() string {
	return d.member
}

func (d Dest) Guest() bool {
	return d.guest
}

func (d Dest) Who() string {
	if d.guest {
		return "<@" + d.member + ">（discord.member_ids にない人）"
	}
	return "運営メンバー <@" + d.member + ">"
}

func (d Dest) ChannelID(dm string) (string, error) {
	switch {
	case d.dm:
		return dm, nil
	case d.channel != "":
		return d.channel, nil
	}
	return "", ErrNone
}

func (d Dest) Key() string {
	if d.guest {
		return d.channel + "/guest/" + d.member
	}
	if d.member != "" {
		return d.channel + "/" + d.member
	}
	return d.channel
}
