package health

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPage_Publish(t *testing.T) {
	t.Parallel()
	t.Run("sends the token and the state", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("report is what the dashboard reads", func(t *testing.T) {
		t.Parallel()
		jst := time.FixedZone("JST", 9*60*60)
		at := func(hour, minute, second int) time.Time { return time.Date(2026, 12, 24, hour, minute, second, 0, jst) }
		works := []Work{{Kind: RoutineWork, Name: "問い合わせメール", StartedAt: at(20, 36, 0)}, {Kind: ItemWork, Item: 83, StartedAt: at(20, 48, 0), Asking: true}, {Kind: ChannelWork, Name: "core-general", StartedAt: at(20, 55, 0)}, {Kind: DMWork, StartedAt: at(20, 59, 30)}}
		got, err := json.MarshalIndent(Report{State: Up, LastAlive: at(21, 0, 0), Health: &Health{Version: "v0.8.0", SupervisorVersion: "v0.7.4", StartedAt: at(19, 12, 7), Deploy: &Deploy{State: "waiting", Version: "v0.9.0", At: at(20, 0, 0)}, Running: 4, Waiting: 2, Unanswered: 3, Permissions: 1, Questions: 1, Items: 1, Works: works}, Errors: []Failure{{At: at(17, 40, 0), Kind: "send", Status: Resolved}, {At: at(17, 55, 0), Kind: "常駐プロセスの停止", Status: Fixing}, {At: at(18, 10, 0), Kind: "update proposal", Status: Investigating}, {At: at(18, 30, 0), Kind: "reflect", Status: Unchecked}}}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile("testdata/report.json")
		if err != nil {
			t.Fatal(err)
		}
		if string(got)+"\n" != string(want) {
			t.Errorf("got %s\nwant %s", got, want)
		}
		if Silent != "silent" || Down != "down" {
			t.Errorf("states: %s %s", Silent, Down)
		}
	})

	t.Run("takes only the answer of the page", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>login</html>")) }))
		if err := (Page{URL: srv.URL}).Publish(t.Context(), Report{State: Up}); err == nil || !strings.Contains(err.Error(), "200 OK") {
			t.Errorf("err=%v", err)
		}
		srv.Close()
		for name, url := range map[string]string{"unreachable page": srv.URL, "broken URL": "https://x test/"} {
			if err := (Page{URL: url}).Publish(t.Context(), Report{State: Up}); err == nil {
				t.Errorf("%s must be an error", name)
			}
		}
	})

	t.Run("fails when access asks to log in", func(t *testing.T) {
		t.Parallel()
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			http.Redirect(w, r, "/login", http.StatusFound)
		}))
		defer srv.Close()
		if err := (Page{URL: srv.URL}).Publish(t.Context(), Report{State: Up}); err == nil || calls != 1 {
			t.Errorf("err=%v calls=%d", err, calls)
		}
	})
}
