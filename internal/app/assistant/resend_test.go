package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type fakeDM struct {
	mu    sync.Mutex
	next  int
	cards map[string]store.Item
	fail  func(call string, id int) error
}

func newDM(chat *ChatMock) *fakeDM {
	dm := &fakeDM{next: 1000, cards: map[string]store.Item{}, fail: func(string, int) error { return nil }}
	post := func(call string, it store.Item, shown store.Item) (string, error) {
		dm.mu.Lock()
		defer dm.mu.Unlock()
		if err := dm.fail(call, it.ID); err != nil {
			return "", err
		}
		dm.next++
		id := strconv.Itoa(dm.next)
		dm.cards[id] = shown
		return id, nil
	}
	chat.PostItemFunc = func(_ context.Context, it store.Item) (string, error) { return post("post", it, it) }
	chat.PostPlaceholderFunc = func(_ context.Context, it store.Item) (string, error) {
		return post("placeholder", it, store.Item{})
	}
	chat.UpdateItemFunc = func(_ context.Context, it store.Item) error {
		dm.mu.Lock()
		defer dm.mu.Unlock()
		if err := dm.fail("update", it.ID); err != nil {
			return err
		}
		if _, ok := dm.cards[it.MessageID]; !ok {
			return errors.New("unknown message")
		}
		dm.cards[it.MessageID] = it
		return nil
	}
	chat.DeleteMessageFunc = func(_ context.Context, _ talk.Place, id string) error {
		dm.mu.Lock()
		defer dm.mu.Unlock()
		if err := dm.fail("delete", 0); err != nil {
			return err
		}
		delete(dm.cards, id)
		return nil
	}
	return dm
}

func (dm *fakeDM) buttons(id int) []string {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	var out []string
	for messageID, it := range dm.cards {
		if it.ID == id && it.Actionable() {
			out = append(out, messageID)
		}
	}
	slices.Sort(out)
	return out
}

func (dm *fakeDM) order() []int {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	var out []int
	for _, messageID := range slices.Sorted(maps.Keys(dm.cards)) {
		out = append(out, dm.cards[messageID].ID)
	}
	return out
}

func boardOf(t *testing.T, llm *RunnerMock, n int) (*Assistant, *store.Store, *ChatMock, *fakeDM) {
	t.Helper()
	a, st, chat := newAgent(t, llm)
	dm := newDM(chat)
	update(t, st, func(s *store.State) {
		for i := range n {
			s.AddItem(store.Item{Kind: store.KindTask, Title: fmt.Sprintf("t%d", i+1), Action: "a"}, time.Now())
		}
	})
	a.posts.cards.syncItems(t.Context())
	return a, st, chat, dm
}

func pressable(a *Assistant, dm *fakeDM, id int) []string {
	return slices.DeleteFunc(dm.buttons(id), func(messageID string) bool { return a.Superseded(id, messageID) })
}

func Test_cards_resendItem(t *testing.T) {
	t.Parallel()
	t.Run("stops when the card cannot be brought up to date", func(t *testing.T) {
		t.Parallel()
		a, st, chat, dm := boardOf(t, &RunnerMock{}, 1)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		down := errors.New("down")
		dm.fail = func(string, int) error { return down }
		if err := a.posts.cards.resendItem(t.Context(), 2); !errors.Is(err, down) {
			t.Errorf("an item never shown: %v", err)
		}
		update(t, st, func(s *store.State) { s.Item(1).OldMessageID, s.Item(1).UpdatedAt = "9", time.Now() })
		if err := a.posts.cards.resendItem(t.Context(), 1); !errors.Is(err, down) {
			t.Errorf("an item with an old message: %v", err)
		}
		if n := len(chat.PostPlaceholderCalls()); n != 0 {
			t.Errorf("posted %d times", n)
		}
	})

	t.Run("moves the card and keeps the item", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, &RunnerMock{}, 2)
		setStatus(t, st, 1, store.StatusFailed)
		a.posts.cards.syncItems(t.Context())
		before := itemOf(st, 1)
		a.now = func() time.Time { return before.CreatedAt.Add(time.Hour) }
		if err := a.posts.cards.resendItem(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		after := itemOf(st, 1)
		if got := dm.order(); !slices.Equal(got, []int{2, 1}) || !slices.Equal(dm.buttons(1), []string{after.MessageID}) {
			t.Errorf("order=%v buttons=%v item=%+v", got, dm.buttons(1), after)
		}
		if !a.Superseded(1, before.MessageID) || a.Superseded(1, after.MessageID) {
			t.Errorf("only the new message may work: %+v", after)
		}
		if after.OldMessageID != "" || !after.SyncedAt.Equal(after.UpdatedAt) {
			t.Errorf("item=%+v", after)
		}
		after.MessageID, after.SyncedAt = before.MessageID, before.SyncedAt
		if fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("resending must not change the item:\n%+v\n%+v", before, after)
		}
		a.now = func() time.Time { return itemOf(st, 2).CreatedAt.Add(a.cfg.Board.ExpireAfter) }
		if err := a.posts.cards.resendItem(t.Context(), 2); err != nil {
			t.Fatal(err)
		}
		a.posts.cards.expireOpen()
		if it := itemOf(st, 2); it.Result != "反応なし" {
			t.Errorf("resending must not extend the deadline: %+v", it)
		}
	})

	t.Run("refuses items without buttons", func(t *testing.T) {
		t.Parallel()
		a, st, chat, _ := boardOf(t, &RunnerMock{}, 3)
		for i, s := range []store.Status{store.StatusRunning, store.StatusDone, store.StatusRejected} {
			setStatus(t, st, i+1, s)
		}
		for id := range 5 {
			if err := a.posts.cards.resendItem(t.Context(), id); err == nil {
				t.Errorf("#%d must be refused", id)
			}
		}
		if n := len(chat.PostPlaceholderCalls()); n != 0 {
			t.Errorf("posted %d times", n)
		}
	})

	t.Run("posts an item never shown", func(t *testing.T) {
		t.Parallel()
		a, st, chat, dm := boardOf(t, &RunnerMock{}, 0)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		if err := a.posts.cards.resendItem(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if got := dm.order(); !slices.Equal(got, []int{1}) || len(chat.PostPlaceholderCalls()) != 0 {
			t.Errorf("order=%v", got)
		}
	})

	t.Run("survives failure and crash", func(t *testing.T) {
		t.Parallel()
		type crash struct{}
		for _, call := range []string{"placeholder", "update", "delete"} {
			for _, crashes := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s crash=%v", call, crashes), func(t *testing.T) {
					t.Parallel()
					a, st, chat, dm := boardOf(t, &RunnerMock{}, 1)
					dm.fail = func(c string, _ int) error {
						if c != call {
							return nil
						}
						if crashes {
							panic(crash{})
						}
						return errors.New("down")
					}
					func() {
						defer func() { _ = recover() }()
						_ = a.posts.cards.resendItem(t.Context(), 1)
					}()
					if crashes {
						a, st = restart(t, a, chat)
					}
					if got := pressable(a, dm, 1); len(got) != 1 {
						t.Errorf("exactly one message must work after the failure: %v", got)
					}
					dm.fail = func(string, int) error { return nil }
					a.posts.cards.syncItems(t.Context())
					if got := dm.buttons(1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
						t.Errorf("buttons=%v item=%+v", got, itemOf(st, 1))
					}
					if err := a.Decide(t.Context(), 1, ActionReject, ""); err != nil {
						t.Fatal(err)
					}
					if got := dm.buttons(1); len(got) != 0 {
						t.Errorf("no message may still look open: %v", got)
					}
				})
			}
		}
	})

	t.Run("survives crash after Discord accepted", func(t *testing.T) {
		t.Parallel()
		for _, call := range []string{"placeholder", "update", "delete"} {
			t.Run(call, func(t *testing.T) {
				t.Parallel()
				a, _, chat, dm := boardOf(t, &RunnerMock{}, 1)
				post, edit, remove := chat.PostPlaceholderFunc, chat.UpdateItemFunc, chat.DeleteMessageFunc
				stop := func(c string) {
					if c == call {
						panic("crash")
					}
				}
				chat.PostPlaceholderFunc = func(ctx context.Context, it store.Item) (string, error) {
					defer stop("placeholder")
					return post(ctx, it)
				}
				chat.UpdateItemFunc = func(ctx context.Context, it store.Item) error {
					defer stop("update")
					return edit(ctx, it)
				}
				chat.DeleteMessageFunc = func(ctx context.Context, to talk.Place, id string) error {
					defer stop("delete")
					return remove(ctx, to, id)
				}
				func() {
					defer func() { _ = recover() }()
					_ = a.posts.cards.resendItem(t.Context(), 1)
				}()
				chat.PostPlaceholderFunc, chat.UpdateItemFunc, chat.DeleteMessageFunc = post, edit, remove
				a, st := restart(t, a, chat)
				if got := pressable(a, dm, 1); len(got) == 0 {
					t.Error("one message must work right after the restart")
				}
				a.posts.cards.syncItems(t.Context())
				if got := dm.buttons(1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
					t.Errorf("buttons=%v item=%+v", got, itemOf(st, 1))
				}
			})
		}
	})

	t.Run("waits until the old message is gone", func(t *testing.T) {
		t.Parallel()
		a, _, chat, dm := boardOf(t, &RunnerMock{}, 1)
		dm.fail = func(call string, _ int) error {
			if call == "delete" {
				return errors.New("down")
			}
			return nil
		}
		if err := a.posts.cards.resendItem(t.Context(), 1); err != nil {
			t.Errorf("the new message already works: %v", err)
		}
		if err := a.posts.cards.resendItem(t.Context(), 1); err == nil {
			t.Error("the message that could not be deleted must not be forgotten")
		}
		if n := len(chat.PostPlaceholderCalls()); n != 1 {
			t.Errorf("posted %d times", n)
		}
	})

	t.Run("resent item is approved once", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "済"}, nil)
		a, st, _, _ := boardOf(t, llm, 1)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() { errs[i] = a.Decide(t.Context(), 1, ActionApprove, "") })
			wg.Go(func() { _ = a.posts.cards.resendItem(t.Context(), 1) })
		}
		wg.Wait()
		runJobs(a)
		a.posts.cards.syncItems(t.Context())
		if n := len(slices.DeleteFunc(errs, func(err error) bool { return err != nil })); n != 1 {
			t.Errorf("approved %d times", n)
		}
		if n := len(llm.RunCalls()); n != 1 || itemOf(st, 1).Status != store.StatusDone {
			t.Errorf("ran %d times: %+v", n, itemOf(st, 1))
		}
	})

	t.Run("replaces a message that is gone", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, &RunnerMock{}, 1)
		update(t, st, func(s *store.State) {
			s.Item(1).Status, s.Item(1).UpdatedAt = store.StatusFailed, time.Now()
		})
		dm.cards = map[string]store.Item{}
		if err := a.posts.cards.resendItem(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if got := pressable(a, dm, 1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
			t.Errorf("buttons=%v", got)
		}
	})

	t.Run("old message stays until the new ID is saved", func(t *testing.T) {
		t.Parallel()
		a, _, chat, dm := boardOf(t, &RunnerMock{}, 1)
		unblock := blockSaves(t, a)
		if err := a.posts.cards.resendItem(t.Context(), 1); err == nil {
			t.Error("want the save error")
		}
		a.posts.cards.syncItems(t.Context())
		a.posts.cards.syncItems(t.Context())
		if got := dm.buttons(1); len(chat.DeleteMessageCalls()) != 0 || !slices.Equal(got, []string{"1001"}) {
			t.Errorf("only the saved message may have buttons: %v", got)
		}
		unblock()
		a.posts.cards.syncItems(t.Context())
		_, st := restart(t, a, chat)
		if got := dm.buttons(1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
			t.Errorf("buttons=%v item=%+v", got, itemOf(st, 1))
		}
	})
}

func Test_cards_resend(t *testing.T) {
	t.Parallel()
	a, _, _, dm := boardOf(t, &RunnerMock{}, 2)
	log := logOf(a)
	dm.fail = func(_ string, id int) error {
		if id == 1 {
			return errors.New("down")
		}
		return nil
	}
	if done, err := a.posts.cards.resend(t.Context(), []int{1, 2}); err == nil || err.Error() != "#1: down" || !slices.Equal(done, []int{2}) {
		t.Errorf("done=%v err=%v", done, err)
	}
	hasLog(t, log, `level=ERROR msg="resend item" id=1 err=down`)
}

func restart(t *testing.T, a *Assistant, chat *ChatMock) (*Assistant, *store.Store) {
	t.Helper()
	st, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	b := New(a.cfg, st, a.agent.llm, chat, "/bin/assie", slog.New(slog.DiscardHandler))
	b.routines.fixed = a.routines.fixed
	b.process.keepCheckouts = a.process.keepCheckouts
	if err := b.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	return b, st
}

func Test_cards_resendBoard(t *testing.T) {
	t.Parallel()
	llm := &RunnerMock{}
	a, st, _, _ := boardOf(t, llm, 2)
	if _, _, err := a.posts.cards.resendBoard(t.Context()); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	if len(llm.RunCalls()) != 0 || itemOf(st, 1).Status != store.StatusOpen || itemOf(st, 2).Status != store.StatusOpen {
		t.Errorf("items=%+v %+v", itemOf(st, 1), itemOf(st, 2))
	}
}

func TestAssistant_showBoard(t *testing.T) {
	t.Parallel()
	t.Run("resends oldest cards first", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, chat, dm := boardOf(t, &RunnerMock{}, maxResend+3)
			setStatus(t, st, 2, store.StatusRunning)
			setStatus(t, st, 3, store.StatusFailed)
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "!board"})
			synctest.Wait()
			if got := dm.order(); !slices.Equal(got, []int{2, 12, 13, 1, 3, 4, 5, 6, 7, 8, 9, 10, 11}) {
				t.Errorf("order=%v", got)
			}
			want := "10 件を、ボタン付きで出し直しました。\n今回出し直していない項目:\n- #2 [進めています] t2\n- #12 [あなたの番] t12\n- #13 [あなたの番] t13\nもう一度 `!board` と送ると、古いメッセージの項目から出し直します。\n"
			if got := sent(chat); !slices.Equal(got, []string{want}) || !slices.Equal(sentTo(chat), []string{"/m"}) {
				t.Errorf("sent=%q to=%q", got, sentTo(chat))
			}
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "!board"})
			synctest.Wait()
			if got := dm.order(); !slices.Equal(got[len(got)-2:], []int{12, 13}) {
				t.Errorf("the rest must come next: %v", got)
			}
		})
	})

	t.Run("commands take turns", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, _, dm := boardOf(t, &RunnerMock{}, maxResend+2)
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "1", Text: "!board"})
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "2", Text: "!board"})
			synctest.Wait()
			if got := dm.order(); !slices.Equal(got, []int{9, 10, 1, 2, 3, 4, 5, 6, 7, 8, 11, 12}) {
				t.Errorf("the second must start from what the first left: %v", got)
			}
		})
	})
}

func Test_boardNotice(t *testing.T) {
	t.Parallel()
	running := store.Item{ID: 1, Status: store.StatusRunning, Title: "t"}
	for _, c := range []struct {
		done int
		left []store.Item
		want string
	}{
		{0, nil, "開いている項目はありません。"},
		{2, nil, "2 件を、ボタン付きで出し直しました。\n"},
		{0, []store.Item{running}, "今回出し直していない項目:\n- #1 [進めています] t\n"},
	} {
		if got := boardNotice(c.done, c.left); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestAssistant_resendFromAgent(t *testing.T) {
	t.Parallel()
	t.Run("board and items", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, &RunnerMock{}, maxResend+2)
		talking := a.talks.turns.begin(inDM, "")
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: []int{3, 1, 3}}))); !strings.HasPrefix(out, "#1、#3 を") || strings.Contains(out, "残り") || strings.Contains(out, "t1") {
			t.Errorf("out=%s", out)
		}
		if got := dm.order(); !slices.Equal(got[len(got)-3:], []int{12, 1, 3}) {
			t.Errorf("order=%v", got)
		}
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{All: true}))); !strings.Contains(out, "残りは #1、#3。") {
			t.Errorf("out=%s", out)
		}
		many := make([]int, maxResend+1)
		for i := range many {
			many[i] = i + 1
		}
		if _, err := a.answer(t.Context(), in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: many}))); err == nil {
			t.Error("want an error over the limit")
		}
		_, err := a.answer(t.Context(), in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: []int{1, 99}})))
		if err == nil || !strings.Contains(err.Error(), "#1 を") || !strings.Contains(err.Error(), "#99: ") {
			t.Errorf("err=%v", err)
		}
		dm.fail = func(call string, id int) error {
			if call == "placeholder" && id == 2 {
				return errors.New("down")
			}
			return nil
		}
		_, err = a.answer(t.Context(), in(talking, queryOf(query.Resend, query.ResendArgs{All: true})))
		if err == nil || !strings.Contains(err.Error(), "残りは ") || !strings.Contains(err.Error(), "#2: down") {
			t.Errorf("a failure must not hide what is left: %v", err)
		}
		if _, err := a.answer(t.Context(), in(talking, query.Query{Name: query.Resend})); err == nil {
			t.Error("no number must not mean every item")
		}
		update(t, st, func(s *store.State) { s.Items = nil })
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{All: true}))); out != "出し直せる項目はありません。" {
			t.Errorf("out=%s", out)
		}
	})

	t.Run("only where the owner is the reader", func(t *testing.T) {
		t.Parallel()
		var errs []error
		llm := &RunnerMock{}
		a, _, chat, _ := boardOf(t, llm, 2)
		llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
			_, err := a.answer(ctx, from(req, queryOf(query.Resend, query.ResendArgs{ItemIDs: []int{1}})))
			errs = append(errs, err)
			return claude.Result{Text: prompt.NoReport, SessionID: "s"}, nil
		}
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "出して"})
		a.routines.run(t.Context(), config.Routine{Name: "board", Prompt: "知らせて"})
		allowed := len(chat.PostPlaceholderCalls())
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: "出して"})
		if err := a.Decide(t.Context(), 2, ActionApprove, ""); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
		if len(errs) != 4 || errs[0] != nil || errs[1] != nil || errs[2] == nil || errs[3] == nil {
			t.Errorf("errs=%v", errs)
		}
		if n := len(chat.PostPlaceholderCalls()); allowed != 2 || n != allowed {
			t.Errorf("posted %d, then %d", allowed, n)
		}
	})
}
