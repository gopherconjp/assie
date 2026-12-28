package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/pkg/socket"

	"github.com/google/go-cmp/cmp"
)

func Test_ask(t *testing.T) {
	t.Run("commands reach the daemon", func(t *testing.T) {
		t.Setenv(config.StateDirEnv, t.TempDir())
		for _, args := range [][]string{
			{"fetch", "1"},
			{"fetch", "1", "--limit", "5"},
			{"routines"},
			{"status"},
			{"deploy"},
			{"board"},
			{"board", "resend", "--all"},
			{"board", "resend", "3", "#4"},
			{"board", "close", "3", "送った"},
			{"board", "close", "#3", "送った"},
			{"ask", "どれにしますか", "A=早い", "B=x=y"},
			{"ask", "--recommend", "1", "どれにしますか", "A=早い", "B=安い"},
			{"ask", "--then", "はいなら進める", "進めますか", "はい=進める", "いいえ=やめる"},
			{"ask", "--replace", "1,2", "どれにしますか", "A=早い", "B=安い"},
			{"ask", "list"},
			{"ask", "withdraw", "1", "#2"},
			{"notes"},
			{"notes", "edit", "--version", "v", "--old", "- 今の文", "--new", "- 新しい文"},
			{"notes", "edit", "--version", "v", "--old", "", "--new", "末尾に足す文"},
			{"members"},
			{"members", "find", "alice"},
			{"members", "add", "30"},
			{"members", "remove", "30"},
			{"routines", "file"},
			{"routines", "add", "--version", "v", "--name", "朝", "--at", "09:00", "--days", "1,5", "--prompt", "p"},
			{"routines", "change", "1", "--version", "v", "--current", "朝", "--every", "4h"},
			{"routines", "change", "1", "--version", "v", "--current", "朝", "--after-gap", "30m"},
			{"routines", "remove", "#1", "--version", "v", "--current", ""},
		} {
			if _, err := execute(t, args...); err == nil || !strings.Contains(err.Error(), "常駐プロセスに頼めません") {
				t.Errorf("%q: err=%v", args, err)
			}
		}
	})

	t.Run("queries carry the turn", func(t *testing.T) {
		t.Setenv(config.StateDirEnv, shortDir(t))
		t.Setenv("ASSIE_TURN", "k1")
		ln := listen(t, config.ForClient().QuerySocket())
		go func() {
			_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q query.Query) (string, error) { return "turn=" + q.Turn, nil }, slog.New(slog.DiscardHandler))
		}()
		root := newRoot()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"board"})
		if err := root.Execute(); err != nil || !strings.Contains(out.String(), "turn=k1") {
			t.Errorf("out=%q err=%v", out.String(), err)
		}
	})

	t.Run("queries reach the daemon as written", func(t *testing.T) {
		t.Setenv(config.StateDirEnv, shortDir(t))
		t.Setenv("ASSIE_TURN", "k1")
		ln := listen(t, config.ForClient().QuerySocket())
		got := make(chan any, 1)
		go func() {
			_ = socket.ServeText(t.Context(), ln, func(_ context.Context, q any) (string, error) {
				got <- q
				return "", nil
			}, slog.New(slog.DiscardHandler))
		}()
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"notes"}, `{"turn":"k1","name":"notes"}`},
			{[]string{"notes", "edit", "--version", "v", "--old", "- a", "--new", ""}, `{"turn":"k1","name":"edit-notes","version":"v","old":"- a"}`},
			{[]string{"notes", "edit", "--version", "v", "--old", "", "--new", "<b>"}, `{"turn":"k1","name":"edit-notes","version":"v","new":"<b>"}`},
			{[]string{"routines"}, `{"turn":"k1","name":"routines"}`},
			{[]string{"routines", "file"}, `{"turn":"k1","name":"routine-items"}`},
			{[]string{"routines", "add", "--version", "v", "--name", "朝", "--at", "09:00", "--days", "0,5", "--prompt", "- p\n- q"}, `{"turn":"k1","name":"add-routine","version":"v","routine":{"Name":"朝","Every":0,"AfterGap":0,"At":"09:00","Days":[0,5],"Prompt":"- p\n- q"}}`},
			{[]string{"routines", "change", "2", "--version", "v", "--current", "朝", "--every", "90m"}, `{"turn":"k1","name":"change-routine","version":"v","number":2,"current":"朝","routine":{"Name":"","Every":5400000000000,"AfterGap":0,"At":"","Days":null,"Prompt":""}}`},
			{[]string{"routines", "change", "2", "--version", "v", "--current", "朝", "--after-gap", "30m"}, `{"turn":"k1","name":"change-routine","version":"v","number":2,"current":"朝","routine":{"Name":"","Every":0,"AfterGap":1800000000000,"At":"","Days":null,"Prompt":""}}`},
			{[]string{"routines", "remove", "#3", "--version", "v", "--current", "朝"}, `{"turn":"k1","name":"remove-routine","version":"v","number":3,"current":"朝"}`},
			{[]string{"members"}, `{"turn":"k1","name":"members"}`},
			{[]string{"members", "find", "alice b"}, `{"turn":"k1","name":"find-people","person":"alice b"}`},
			{[]string{"members", "add", "30"}, `{"turn":"k1","name":"add-member","user_id":"30"}`},
			{[]string{"members", "remove", "30"}, `{"turn":"k1","name":"remove-member","user_id":"30"}`},
			{[]string{"errors"}, `{"turn":"k1","name":"errors"}`},
			{[]string{"errors", "mark", "resolved", "0a1b2c3d"}, `{"turn":"k1","name":"mark-errors","status":"resolved","error_ids":["0a1b2c3d"]}`},
			{[]string{"errors", "mark", "fixing", "0a1b2c3d", "12345678"}, `{"turn":"k1","name":"mark-errors","status":"fixing","error_ids":["0a1b2c3d","12345678"]}`},
			{[]string{"status"}, `{"turn":"k1","name":"status"}`},
			{[]string{"board"}, `{"turn":"k1","name":"board"}`},
			{[]string{"deploy"}, `{"turn":"k1","name":"deploy"}`},
			{[]string{"board", "resend", "3", "#1"}, `{"turn":"k1","name":"resend","item_ids":[3,1]}`},
			{[]string{"board", "resend", "--all"}, `{"turn":"k1","name":"resend","all":true}`},
			{[]string{"board", "close", "#2", "送った"}, `{"turn":"k1","name":"close","item_id":2,"reason":"送った"}`},
			{[]string{"ask", "list"}, `{"turn":"k1","name":"questions"}`},
			{[]string{"ask", "withdraw", "7", "8"}, `{"turn":"k1","name":"withdraw","question_ids":[7,8]}`},
			{[]string{"ask", "--recommend", "2", "--then", "直す", "--replace", "7,8", "どれ", "A=a=b", "B="}, `{"turn":"k1","name":"ask","text":"どれ","recommend":2,"then":"直す","question_ids":[7,8],"options":[{"label":"A","description":"a=b"},{"label":"B","description":""}]}`},
			{[]string{"ask", "--recommend", "1", "--", "list", "A=a", "B=b"}, `{"turn":"k1","name":"ask","text":"list","recommend":1,"options":[{"label":"A","description":"a"},{"label":"B","description":"b"}]}`},
			{[]string{"ask", "--", "withdraw", "1=a", "2=b"}, `{"turn":"k1","name":"ask","text":"withdraw","options":[{"label":"1","description":"a"},{"label":"2","description":"b"}]}`},
		} {
			root := newRoot()
			root.SetOut(io.Discard)
			root.SetArgs(c.args)
			if err := root.Execute(); err != nil {
				t.Fatalf("%q: %v", c.args, err)
			}
			var want any
			if err := json.Unmarshal([]byte(c.want), &want); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(want, <-got); diff != "" {
				t.Errorf("%q (-want +got):\n%s", c.args, diff)
			}
		}
	})
}
