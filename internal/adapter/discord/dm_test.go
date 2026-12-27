package discord

import "testing"

func Test_ownerDM_open(t *testing.T) {
	t.Parallel()
	b, api := newBareBot(t)
	api.replies["POST /users/@me/channels"] = `{"id":"dm1"}`
	for range 2 {
		if dm, err := b.dm.open(b.s, "owner"); err != nil || dm.ID != "dm1" {
			t.Fatalf("dm=%v err=%v", dm, err)
		}
	}
	only(t, api, "POST /users/@me/channels", `"recipient_id":"owner"`)
}
