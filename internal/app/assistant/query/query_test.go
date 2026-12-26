package query

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func TestNew(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		turn string
		args any
		want string
	}{
		{"", nil, `{"name":"close"}`},
		{"k1", nil, `{"name":"close","turn":"k1"}`},
		{"k1", CloseArgs{ItemID: 1, Reason: "<送った>"}, `{"name":"close","turn":"k1","item_id":1,"reason":"<送った>"}`},
	} {
		q, err := New(Close, c.turn, c.args)
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("(-want +got):\n%s", diff)
		}
	}
	if q, err := New(Close, "k1", func() {}); err == nil || !strings.HasPrefix(err.Error(), "encode close: ") || q.Name != "" {
		t.Errorf("q=%+v err=%v", q, err)
	}
}

func TestSend(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "query")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "q.sock")
	ln, err := socket.Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ln.Close)
	go func() {
		_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q Query) (string, error) {
			return q.Name + " " + q.Turn + " " + string(q.Args), nil
		}, slog.New(slog.DiscardHandler))
	}()
	q, err := New(Withdraw, "k1", WithdrawArgs{QuestionIDs: []int{3, 4}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Send(t.Context(), path, q, &out); err != nil || strings.TrimSpace(out.String()) != `withdraw k1 {"question_ids":[3,4]}` {
		t.Errorf("out=%q err=%v", out.String(), err)
	}
}

func TestReadArgs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args json.RawMessage
		want CloseArgs
	}{{json.RawMessage(`{"item_id":1,"reason":"送った"}`), CloseArgs{ItemID: 1, Reason: "送った"}}, {nil, CloseArgs{}}} {
		if got, err := ReadArgs[CloseArgs](Query{Name: Close, Args: c.args}); err != nil || got != c.want {
			t.Errorf("%s: got=%+v want %+v err=%v", c.args, got, c.want, err)
		}
	}
	for _, args := range []string{`{"item_id":1,"all":true}`, `{"item_id":"x"}`} {
		if _, err := ReadArgs[CloseArgs](Query{Name: Close, Args: json.RawMessage(args)}); err == nil || !strings.HasPrefix(err.Error(), "close の引数を読めません: ") {
			t.Errorf("%s: err=%v", args, err)
		}
	}
}
