package discordbot

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestMessengerSendsToTheOwnersDMWithoutTheGateway(t *testing.T) {
	m, err := NewMessenger("owner", "token")
	if err != nil {
		t.Fatal(err)
	}
	api := &fakeDiscord{replies: map[string]string{"POST /users/@me/channels": `{"id":"dm"}`}, refused: map[string]bool{}}
	m.s.Client = &http.Client{Transport: api}
	if err := m.Send(t.Context(), "止まりました @everyone"); err != nil {
		t.Fatal(err)
	}
	calls := api.take()
	if got := routes(calls); !slices.Equal(got, []string{"POST /users/@me/channels", "POST /channels/dm/messages"}) {
		t.Fatalf("calls=%q", got)
	}
	if !strings.Contains(calls[0].body, `"owner"`) || !strings.Contains(calls[1].body, "止まりました") || !strings.Contains(calls[1].body, `"parse":[]`) {
		t.Errorf("calls=%q", calls)
	}
	api.refused["POST /channels/dm/messages"] = true
	if err := m.Send(t.Context(), "x"); err == nil {
		t.Error("a refused message must be an error")
	}
}
