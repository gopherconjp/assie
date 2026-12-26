package assistant

import (
	"errors"

	"github.com/gopherconjp/assie/internal/app/store"
)

var ErrNoDest = errors.New("送り先のチャンネル ID がありません")

type Dest struct {
	place     place
	channelID string
	member    string
	guest     bool
}

var OwnerDM = Dest{place: inDM}

func ChannelDest(id string) Dest {
	if id == "" {
		return Dest{}
	}
	return Dest{place: inChannel, channelID: id}
}

func MemberDest(channelID, userID string) Dest {
	if channelID == "" || userID == "" {
		return Dest{}
	}
	return Dest{place: inChannel, channelID: channelID, member: userID}
}

func GuestDest(channelID, userID string) Dest {
	d := MemberDest(channelID, userID)
	d.guest = d.member != ""
	return d
}

func (d Dest) who() string {
	if d.guest {
		return "<@" + d.member + ">（discord.member_ids にない人）"
	}
	return "運営メンバー <@" + d.member + ">"
}

func QuestionDest(q store.Question) Dest {
	switch {
	case q.Guest:
		return GuestDest(q.ChannelID, q.Member)
	case q.Member != "":
		return MemberDest(q.ChannelID, q.Member)
	case q.ChannelID != "":
		return ChannelDest(q.ChannelID)
	}
	return OwnerDM
}

func (d Dest) ChannelID(dm string) (string, error) {
	switch d.place {
	case inDM:
		return dm, nil
	case inChannel:
		return d.channelID, nil
	case notTalking:
	}
	return "", ErrNoDest
}

func (d Dest) stateKey() string {
	if d.guest {
		return d.channelID + "/guest/" + d.member
	}
	if d.member != "" {
		return d.channelID + "/" + d.member
	}
	return d.channelID
}
