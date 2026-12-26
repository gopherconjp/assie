package question

//go:generate go tool mimic gen -o chat_mock_test.go -pkg question -skip-ensure . Chat

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

const expireAfter = time.Hour

type fixture struct {
	*Book
	chat *ChatMock
	now  time.Time
}

func newBook(t *testing.T, qs ...store.Question) *fixture {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{now: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)}
	f.chat = &ChatMock{
		PostQuestionFunc:   func(context.Context, store.Question) (string, error) { return "posted", nil },
		UpdateQuestionFunc: func(context.Context, store.Question) error { return nil },
		DeleteMessageFunc:  func(context.Context, talk.Place, string) error { return nil },
	}
	f.Book = &Book{Store: st, Chat: f.chat, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return f.now }, Board: &config.Board{ExpireAfter: expireAfter}, Syncing: &sync.Mutex{}}
	if err := st.Update(func(s *store.State) bool {
		for _, q := range qs {
			if q.AskedAt.IsZero() {
				q.AskedAt = f.now
			}
			s.Questions = append(s.Questions, q)
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) find(t *testing.T, id int) store.Question {
	t.Helper()
	for _, q := range f.selected(func(q store.Question) bool { return q.ID == id }) {
		return q
	}
	t.Fatalf("no question %d", id)
	return store.Question{}
}

func ids(qs []store.Question) []int {
	var out []int
	for _, q := range qs {
		out = append(out, q.ID)
	}
	return out
}

func knowsNothing(int) bool { return false }

func TestBook_Post(t *testing.T) {
	t.Parallel()
	t.Run("saves the question and withdraws the replaced one", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1, MessageID: "old", Text: "前"}, store.Question{ID: 2, MessageID: "kept", Text: "別"})
		id, replaced, err := f.Post(t.Context(), store.Question{Text: "新"}, []int{1}, knowsNothing)
		if err != nil || id != int(f.now.UnixNano()) || !slices.Equal(replaced, []int{1}) {
			t.Fatalf("id=%d replaced=%v err=%v", id, replaced, err)
		}
		if q := f.find(t, id); q.MessageID != "posted" || !q.AskedAt.Equal(f.now) {
			t.Errorf("question=%+v", q)
		}
		if !f.find(t, 1).Withdrawn() || f.find(t, 2).Withdrawn() {
			t.Error("only the replaced question must be withdrawn")
		}
	})

	t.Run("numbers questions asked at the same time differently", func(t *testing.T) {
		t.Parallel()
		f := newBook(t)
		first, _, err := f.Post(t.Context(), store.Question{Text: "先"}, nil, knowsNothing)
		if err != nil {
			t.Fatal(err)
		}
		second, _, err := f.Post(t.Context(), store.Question{Text: "後"}, nil, knowsNothing)
		if err != nil || second != first+1 || f.find(t, second).Text != "後" {
			t.Errorf("first=%d second=%d err=%v", first, second, err)
		}
	})

	t.Run("refuses to replace a question that does not wait here", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1, MessageID: "m", ChannelID: "c9"}, store.Question{ID: 2, MessageID: "m", Expired: true})
		_, _, err := f.Post(t.Context(), store.Question{Text: "新"}, []int{1, 2}, knowsNothing)
		if err == nil || !strings.Contains(err.Error(), NotWaiting([]int{1, 2}, nil)) || len(f.chat.PostQuestionCalls()) != 0 {
			t.Errorf("err=%v", err)
		}
	})

	t.Run("refuses the same question of a routine", func(t *testing.T) {
		t.Parallel()
		q := store.Question{ID: 1, MessageID: "m", Text: "q", Then: "t", Routine: "朝", Options: []store.Option{{Label: "a", Description: "前"}}}
		same := store.Question{Text: "q", Then: "t", Routine: "朝", Options: []store.Option{{Label: "a", Description: "今"}}}
		change := func(fn func(*store.Question)) store.Question {
			changed := same
			fn(&changed)
			return changed
		}
		for _, c := range []struct {
			name    string
			q       store.Question
			replace []int
			knows   bool
			ok      bool
		}{
			{"same", same, nil, false, false},
			{"done in this turn", same, nil, true, true},
			{"replacing it", same, []int{1}, false, true},
			{"other text", change(func(q *store.Question) { q.Text = "x" }), nil, false, true},
			{"other then", change(func(q *store.Question) { q.Then = "x" }), nil, false, true},
			{"other routine", change(func(q *store.Question) { q.Routine = "夜" }), nil, false, true},
			{"other label", change(func(q *store.Question) { q.Options = []store.Option{{Label: "b"}} }), nil, false, true},
		} {
			f := newBook(t, q)
			_, _, err := f.Post(t.Context(), c.q, c.replace, func(id int) bool { return c.knows && id == 1 })
			if (err == nil) != c.ok || (len(f.chat.PostQuestionCalls()) == 1) != c.ok {
				t.Errorf("%s: err=%v", c.name, err)
			}
		}
	})

	t.Run("keeps the replaced question when posting fails", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1, MessageID: "m"})
		down := errors.New("down")
		f.chat.PostQuestionFunc = func(context.Context, store.Question) (string, error) { return "", down }
		if _, _, err := f.Post(t.Context(), store.Question{Text: "新"}, []int{1}, knowsNothing); !errors.Is(err, down) || f.find(t, 1).Withdrawn() {
			t.Errorf("err=%v", err)
		}
	})
}

func TestNotWaiting(t *testing.T) {
	t.Parallel()
	asked := []int{1, 2, 3}
	if got := NotWaiting(asked, []int{2, 9}); !strings.HasPrefix(got, "#1、#3 は、答えを待っている質問ではありません") || !slices.Equal(asked, []int{1, 2, 3}) {
		t.Errorf("got=%q asked=%v", got, asked)
	}
	if got := NotWaiting(asked, asked); got != "" {
		t.Errorf("got=%q", got)
	}
}

func TestBook_Withdraw(t *testing.T) {
	t.Parallel()
	f := newBook(t, store.Question{ID: 1, MessageID: "m"}, store.Question{ID: 2, MessageID: "m"}, store.Question{ID: 3, MessageID: "m", ChannelID: "c9"}, store.Question{ID: 4, MessageID: "m", Expired: true})
	got, err := f.Withdraw(talk.OwnerDM, []int{1, 3, 4})
	if err != nil || !slices.Equal(ids(got), []int{1}) || !f.find(t, 1).WithdrawnAt.Equal(f.now) {
		t.Errorf("withdrawn=%+v err=%v", got, err)
	}
	for _, id := range []int{2, 3, 4} {
		if f.find(t, id).Withdrawn() {
			t.Errorf("%d must stay", id)
		}
	}
}

func TestBook_Waiting(t *testing.T) {
	t.Parallel()
	f := newBook(t, store.Question{ID: 1, MessageID: "m"}, store.Question{ID: 2}, store.Question{ID: 3, MessageID: "m", Expired: true}, store.Question{ID: 4, MessageID: "m", ChannelID: "c9"})
	for _, c := range []struct {
		place talk.Place
		want  []int
	}{{talk.OwnerDM, []int{1}}, {talk.Channel("c9"), []int{4}}} {
		if got := ids(f.Waiting(c.place)); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v want %v", c.place, got, c.want)
		}
	}
	f.now = f.now.Add(expireAfter)
	if got := f.Waiting(talk.OwnerDM); len(got) != 0 {
		t.Errorf("overdue=%v", got)
	}
}

func TestBook_Undelivered(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	f := newBook(t, store.Question{ID: 1}, store.Question{ID: 2, AnsweredAt: at}, store.Question{ID: 3, AnsweredAt: at, Delivered: true})
	if got := ids(f.Undelivered()); !slices.Equal(got, []int{2}) {
		t.Errorf("undelivered=%v", got)
	}
}

func TestBook_Done(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	f := newBook(t, store.Question{ID: 1}, store.Question{ID: 2, AnsweredAt: at}, store.Question{ID: 3, AnsweredAt: at, Delivered: true}, store.Question{ID: 4, Expired: true})
	if got := f.Done(); !slices.Equal(got, []int{3, 4}) {
		t.Errorf("done=%v", got)
	}
}

func TestBook_AskedBy(t *testing.T) {
	t.Parallel()
	f := newBook(t, store.Question{ID: 1, MessageID: "m", Routine: "朝"}, store.Question{ID: 2, MessageID: "m", Routine: "夜"}, store.Question{ID: 3, Routine: "朝"}, store.Question{ID: 4, MessageID: "m"})
	if got := ids(f.AskedBy("朝")); !slices.Equal(got, []int{1}) {
		t.Errorf("asked=%v", got)
	}
	if got := f.AskedBy(""); len(got) != 0 {
		t.Errorf("no routine=%v", got)
	}
	f.now = f.now.Add(expireAfter)
	if got := f.AskedBy("朝"); len(got) != 0 {
		t.Errorf("overdue=%v", got)
	}
}

func TestBook_Settle(t *testing.T) {
	t.Parallel()
	is := func(id int) func(store.Question) bool {
		return func(q store.Question) bool { return q.ID == id }
	}
	reply := func(q *store.Question) { q.Reply = "はい" }

	t.Run("only once", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1}, store.Question{ID: 2})
		q, ok := f.Settle("m", is(1), reply)
		if !ok || q.ID != 1 || q.Reply != "はい" || q.MessageID != "m" || !q.AnsweredAt.Equal(f.now) || f.find(t, 2).Closed() {
			t.Fatalf("ok=%v question=%+v", ok, q)
		}
		if _, ok := f.Settle("m", is(1), reply); ok {
			t.Error("a closed question must not be answered again")
		}
	})

	t.Run("overdue", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1})
		f.now = f.now.Add(expireAfter)
		if _, ok := f.Settle("m", is(1), reply); ok || !f.find(t, 1).Expired || f.find(t, 1).Reply != "" {
			t.Errorf("ok=%v question=%+v", ok, f.find(t, 1))
		}
	})
}

func TestBook_MarkDelivered(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 8, 30, 0, 0, time.UTC)
	f := newBook(t, store.Question{ID: 1, MessageID: "m", AnsweredAt: at}, store.Question{ID: 2, MessageID: "m", AnsweredAt: at})
	f.MarkDelivered([]int{1})
	if !f.find(t, 1).Delivered || f.find(t, 2).Delivered {
		t.Error("only the handed over answer must be marked")
	}
}

func TestBook_Expire(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	f := newBook(t, store.Question{ID: 1, MessageID: "m", AskedAt: at.Add(-expireAfter)}, store.Question{ID: 2, MessageID: "m", AskedAt: at.Add(time.Nanosecond - expireAfter)}, store.Question{ID: 3, MessageID: "m", AskedAt: at.Add(-expireAfter), AnsweredAt: at})
	f.Expire()
	if !f.find(t, 1).Expired || f.find(t, 2).Expired || f.find(t, 3).Expired {
		t.Errorf("questions=%+v", f.selected(func(store.Question) bool { return true }))
	}
}

func TestBook_Sync(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 8, 30, 0, 0, time.UTC)

	t.Run("deletes finished and updates answered", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1, MessageID: "open"}, store.Question{ID: 2, MessageID: "gone", ChannelID: "c9", Expired: true}, store.Question{ID: 3, MessageID: "answered", AnsweredAt: at}, store.Question{ID: 4, Expired: true})
		for range 2 {
			f.Sync(t.Context())
		}
		if got := f.chat.DeleteMessageCalls(); len(got) != 1 || got[0].MessageID != "gone" || got[0].To != talk.Channel("c9") {
			t.Errorf("deleted=%+v", got)
		}
		if got := f.chat.UpdateQuestionCalls(); len(got) != 1 || got[0].Q.ID != 3 {
			t.Errorf("updated=%+v", got)
		}
		if q := f.find(t, 3); !q.Synced || q.Deleted {
			t.Errorf("question=%+v", q)
		}
	})

	t.Run("tries again after a failure", func(t *testing.T) {
		t.Parallel()
		f := newBook(t, store.Question{ID: 1, MessageID: "m", Expired: true})
		f.chat.DeleteMessageFunc = func(context.Context, talk.Place, string) error { return errors.New("down") }
		f.Sync(t.Context())
		if f.find(t, 1).Deleted {
			t.Error("a message that could not be deleted must stay marked")
		}
		f.chat.DeleteMessageFunc = func(context.Context, talk.Place, string) error { return nil }
		f.Sync(t.Context())
		if n := len(f.chat.DeleteMessageCalls()); n != 2 {
			t.Errorf("deletes=%d", n)
		}
	})
}
