package talk

import (
	"errors"
	"testing"
)

func TestChannel(t *testing.T) {
	t.Parallel()
	if d := Channel(""); d != (Place{}) {
		t.Errorf("place=%+v", d)
	}
	if d := Channel("c9"); d.Channel() != "c9" || d.Member() != "" || d.Guest() {
		t.Errorf("place=%+v", d)
	}
}

func TestMember(t *testing.T) {
	t.Parallel()
	for _, d := range []Place{Member("", "21"), Member("c9", "")} {
		if d != (Place{}) {
			t.Errorf("place=%+v", d)
		}
	}
	if d := Member("c9", "21"); d.Channel() != "c9" || d.Member() != "21" || d.Guest() {
		t.Errorf("place=%+v", d)
	}
}

func TestGuest(t *testing.T) {
	t.Parallel()
	for _, d := range []Place{Guest("", "99"), Guest("c9", "")} {
		if d != (Place{}) {
			t.Errorf("place=%+v", d)
		}
	}
	if d := Guest("c9", "99"); d.Channel() != "c9" || d.Member() != "99" || !d.Guest() {
		t.Errorf("place=%+v", d)
	}
}

func TestPlace_Who(t *testing.T) {
	t.Parallel()
	if got := Member("c9", "21").Who(); got != "運営メンバー <@21>" {
		t.Errorf("who=%q", got)
	}
	if got := Guest("c9", "99").Who(); got != "<@99>（discord.member_ids にない人）" {
		t.Errorf("who=%q", got)
	}
}

func TestPlace_ChannelID(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d    Place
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
	if id, err := (Place{}).ChannelID("dm"); id != "" || !errors.Is(err, ErrNoPlace) {
		t.Errorf("id=%q err=%v", id, err)
	}
}

func TestPlace_Key(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d    Place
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
