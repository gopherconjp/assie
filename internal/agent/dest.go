package agent

import (
	"errors"

	"github.com/gopherconjp/assie/internal/store"
)

var ErrNoDest = errors.New("送り先のチャンネル ID がありません")

type Dest struct {
	place     place
	channelID string
	member    string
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

func QuestionDest(q store.Question) Dest {
	switch {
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
	}
	return "", ErrNoDest
}

func (d Dest) stateKey() string {
	if d.member != "" {
		return d.channelID + "/" + d.member
	}
	return d.channelID
}
