package agent

import "errors"

var ErrNoDest = errors.New("送り先のチャンネル ID がありません")

type Dest struct {
	place     place
	channelID string
}

var OwnerDM = Dest{place: inDM}

func ChannelDest(id string) Dest {
	if id == "" {
		return Dest{}
	}
	return Dest{place: inChannel, channelID: id}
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
	return d.channelID
}
