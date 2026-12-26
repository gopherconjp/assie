package dest

import (
	"errors"
	"testing"

	"github.com/gopherconjp/assie/internal/app/store"
)

func TestChannel(t *testing.T) {
	if d := Channel(""); d != (Dest{}) {
		t.Errorf("dest=%+v", d)
	}
	if d := Channel("c9"); d.Channel() != "c9" || d.Member() != "" || d.Guest() {
		t.Errorf("dest=%+v", d)
	}
}

func TestMember(t *testing.T) {
	for _, d := range []Dest{Member("", "21"), Member("c9", "")} {
		if d != (Dest{}) {
			t.Errorf("dest=%+v", d)
		}
	}
	if d := Member("c9", "21"); d.Channel() != "c9" || d.Member() != "21" || d.Guest() {
		t.Errorf("dest=%+v", d)
	}
}

func TestGuest(t *testing.T) {
	for _, d := range []Dest{Guest("", "99"), Guest("c9", "")} {
		if d != (Dest{}) {
			t.Errorf("dest=%+v", d)
		}
	}
	if d := Guest("c9", "99"); d.Channel() != "c9" || d.Member() != "99" || !d.Guest() {
		t.Errorf("dest=%+v", d)
	}
}

func TestOfQuestion(t *testing.T) {
	for _, c := range []struct {
		q    store.Question
		want Dest
	}{
		{store.Question{}, OwnerDM},
		{store.Question{ChannelID: "c9"}, Channel("c9")},
		{store.Question{ChannelID: "c9", Member: "21"}, Member("c9", "21")},
		{store.Question{ChannelID: "c9", Member: "99", Guest: true}, Guest("c9", "99")},
	} {
		if got := OfQuestion(c.q); got != c.want {
			t.Errorf("%+v: dest=%+v", c.q, got)
		}
	}
}

func TestDest_Who(t *testing.T) {
	if got := Member("c9", "21").Who(); got != "運営メンバー <@21>" {
		t.Errorf("who=%q", got)
	}
	if got := Guest("c9", "99").Who(); got != "<@99>（discord.member_ids にない人）" {
		t.Errorf("who=%q", got)
	}
}

func TestDest_ChannelID(t *testing.T) {
	for _, c := range []struct {
		d    Dest
		want string
	}{
		{OwnerDM, "dm"},
		{Channel("c9"), "c9"},
		{Member("c9", "21"), "c9"},
		{Guest("c9", "99"), "c9"},
	} {
		if id, err := c.d.ChannelID("dm"); id != c.want || err != nil {
			t.Errorf("%+v: id=%q err=%v", c.d, id, err)
		}
	}
	if id, err := (Dest{}).ChannelID("dm"); id != "" || !errors.Is(err, ErrNone) {
		t.Errorf("id=%q err=%v", id, err)
	}
}

func TestDest_Key(t *testing.T) {
	for _, c := range []struct {
		d    Dest
		want string
	}{
		{OwnerDM, ""},
		{Channel("c9"), "c9"},
		{Member("c9", "21"), "c9/21"},
		{Guest("c9", "21"), "c9/guest/21"},
	} {
		if got := c.d.Key(); got != c.want {
			t.Errorf("%+v: key=%q", c.d, got)
		}
	}
}
