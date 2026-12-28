package discord

import (
	"fmt"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
)

func Test_parseCustomID(t *testing.T) {
	t.Parallel()
	t.Run("round trip", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			id   fmt.Stringer
			want string
		}{
			{itemID{42, board.Approve}, "item:42:approve"},
			{itemID{42, board.Reject}, "item:42:reject"},
			{itemID{42, board.Ack}, "item:42:ack"},
			{itemID{42, board.Dismiss}, "item:42:dismiss"},
			{permissionID{"k1", true}, "perm:k1:allow"},
			{permissionID{"k1", false}, "perm:k1:deny"},
			{questionID{7, 0}, "ask:7:0"},
			{questionID{7, 3}, "ask:7:3"},
			{pickerID{"k1"}, "pick:k1:select"},
			{menuID{assistant.CommandBoard}, "menu:!board:press"},
			{menuID{menuReflect}, "menu:reflect:press"},
			{proposalID{"k1", true}, "member:k1:accept"},
			{proposalID{"k1", false}, "member:k1:decline"},
		}
		for _, c := range cases {
			s := c.id.String()
			if s != c.want {
				t.Errorf("got %q want %q", s, c.want)
			}
			if got := parseCustomID(s); got != c.id {
				t.Errorf("parseCustomID(%q)=%#v want %#v", s, got, c.id)
			}
		}
	})

	t.Run("rejects unknown", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{
			"", "item", "other:1:approve",
			"item:1", "item:x:approve", "item:1:delete", "item:1:ack:x", "item:k:allow",
			"perm:k", "perm:k:maybe", "perm:k:allow:x",
			"ask:1", "ask:x:1", "ask:1:x", "ask:1:1:1",
			"pick:k", "pick:k:1", "menu:!board", "menu:!board:x", "menu:!menu:press", "menu:こんにちは:press",
			"member:k", "member:k:allow", "member:k:accept:x",
		} {
			if got := parseCustomID(bad); got != nil {
				t.Errorf("accepted %q as %#v", bad, got)
			}
		}
	})
}
