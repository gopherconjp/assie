package question

import (
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/store"

	"github.com/google/go-cmp/cmp"
)

func TestView(t *testing.T) {
	t.Parallel()
	at, chosen := time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local), 1
	options := []store.Option{{Label: "a", Description: "あ"}, {Label: "b", Description: "い"}}
	for _, c := range []struct {
		name string
		q    store.Question
		want prompt.Asked
	}{
		{"reply", store.Question{Text: "q", Options: options, AskedAt: at, Reply: "文章", Routine: "朝"}, prompt.Asked{Question: "q", AskedAt: prompt.LocalTime(at), Answer: "文章", Routine: "朝"}},
		{"button", store.Question{Text: "q", Options: options, AskedAt: at, Chosen: &chosen}, prompt.Asked{Question: "q", AskedAt: prompt.LocalTime(at), Answer: "b", Description: "い"}},
	} {
		if diff := cmp.Diff(c.want, View(c.q)); diff != "" {
			t.Errorf("%s (-want +got)\n%s", c.name, diff)
		}
	}
}

func TestViewBefore(t *testing.T) {
	t.Parallel()
	at, chosen := time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local), 0
	q := store.Question{Text: "q", Options: []store.Option{{Label: "a", Description: "あ"}}, AskedAt: at, Then: "次", Chosen: &chosen}
	delivered, withdrawn := q, store.Question{Text: "w", AskedAt: at, WithdrawnAt: at}
	delivered.Delivered = true
	when := prompt.LocalTime(at)
	want := []prompt.Asked{{Question: "q", AskedAt: when, Then: "次"}, {Question: "q", AskedAt: when, Then: "次", Answer: "a", Description: "あ"}, {Question: "w", AskedAt: when, Withdrawn: true}}
	if diff := cmp.Diff(want, ViewBefore([]store.Question{q, delivered, withdrawn})); diff != "" {
		t.Errorf("an answer not yet handed over must be hidden (-want +got)\n%s", diff)
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()
	q := store.Question{Text: "q", Reply: "はい"}
	if got := Describe(q); got != prompt.WrapExternal(View(q)) {
		t.Errorf("got=%q", got)
	}
	q.Routine, q.Then = "朝", "マージ"
	if got := Describe(q); !strings.HasPrefix(got, "尋ねたのはルーティン") || !strings.HasSuffix(got, "\n"+ShowThen(q)) {
		t.Errorf("got=%q", got)
	}
}

func TestShowThen(t *testing.T) {
	t.Parallel()
	if got := ShowThen(store.Question{Then: "マージ\nする"}); got != thenLabel+`: "マージ\nする"` {
		t.Errorf("got=%q", got)
	}
}
