package store

import "cmp"

func CompareMessageIDs(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
}

func (s *State) Advance(channelID, messageID string) bool {
	if CompareMessageIDs(s.Cursors[channelID], messageID) >= 0 {
		return false
	}
	s.Cursors[channelID] = messageID
	return true
}
