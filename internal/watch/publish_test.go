package watch

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPublishSendsTheTokenAndTheState(t *testing.T) {
	var got Report
	var header http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := (Page{URL: srv.URL, ID: "id", Secret: "secret"}).Publish(t.Context(), Report{State: Up, Health: &Health{Running: 1}}); err != nil {
		t.Fatal(err)
	}
	if got.State != Up || got.Health.Running != 1 || header.Get("CF-Access-Client-Id") != "id" || header.Get("CF-Access-Client-Secret") != "secret" || header.Get("Content-Type") != "application/json" {
		t.Errorf("got=%+v header=%v", got, header)
	}
}

func TestPublishFailsWhenAccessAsksToLogIn(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	defer srv.Close()
	if err := (Page{URL: srv.URL}).Publish(t.Context(), Report{State: Up}); err == nil || calls != 1 {
		t.Errorf("err=%v calls=%d", err, calls)
	}
}
