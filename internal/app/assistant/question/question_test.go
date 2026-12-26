package question

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/gopherconjp/assie/internal/app/store"
)

func TestNew(t *testing.T) {
	t.Parallel()
	t.Run("limits", func(t *testing.T) {
		t.Parallel()
		options := func(n int) []store.Option {
			out := make([]store.Option, n)
			for i := range out {
				out[i] = store.Option{Label: strconv.Itoa(i), Description: "説明"}
			}
			return out
		}
		one := func(label, description string) []store.Option {
			return append(options(1), store.Option{Label: label, Description: description})
		}
		long := func(n int) string { return strings.Repeat("あ", n) }
		cases := []struct {
			name, text string
			options    []store.Option
			recommend  int
			want       string
		}{
			{"fewest", "q", options(2), 0, ""},
			{"most", long(maxQuestion), options(5), 5, ""},
			{"longest option", "q", one(long(maxOptionLabel), long(maxOptionDescription)), 1, ""},
			{"no question", " \n", options(2), 0, "質問は"},
			{"long question", long(maxQuestion + 1), options(2), 0, "質問は"},
			{"one option", "q", options(1), 0, "2〜5 個"},
			{"six options", "q", options(6), 0, "2〜5 個"},
			{"no such option", "q", options(2), 3, "推奨は"},
			{"negative", "q", options(2), -1, "推奨は"},
			{"no label", "q", one(" ", "x"), 0, "ラベルは"},
			{"long label", "q", one(long(maxOptionLabel+1), "x"), 0, "ラベルは"},
			{"no description", "q", one("a", ""), 0, "説明は"},
			{"long description", "q", one("a", long(maxOptionDescription+1)), 0, "説明は"},
			{"same label", "q", one(" 0", "x"), 0, "重なって"},
		}
		for _, c := range cases {
			q, err := New(c.text, c.options, c.recommend)
			if c.want == "" {
				if err != nil || q.Recommended != (c.recommend != 0) || len(q.Options) != len(c.options) {
					t.Errorf("%s: q=%+v err=%v", c.name, q, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: err=%v", c.name, err)
			}
		}
	})

	t.Run("puts recommended first and folds spaces", func(t *testing.T) {
		t.Parallel()
		q, err := New(" 次は\nどれ ", []store.Option{{Label: "a", Description: "あ"}, {Label: " b ", Description: "い\nう"}, {Label: "c", Description: "え"}}, 2)
		want := store.Question{Text: "次は\nどれ", Recommended: true, Options: []store.Option{{Label: "b", Description: "い う"}, {Label: "a", Description: "あ"}, {Label: "c", Description: "え"}}}
		if diff := cmp.Diff(want, q); diff != "" || err != nil {
			t.Errorf("err=%v (-want +got)\n%s", err, diff)
		}
	})
}

func TestCheckThen(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("あ", maxThen)
	for _, c := range []struct {
		name, then string
		ok         bool
	}{
		{"empty", "", false},
		{"longest", long, true},
		{"too long", long + "あ", false},
		{"fence", "x\n```\ny", false},
		{"invisible text", "x\u202ey", false},
		{"hangul filler", "x\u3164y", false},
		{"variation selector supplement", "x\U000e0100y", false},
		{"line separator", "x\u2028y", false},
		{"emoji", "\u26a0\ufe0f", true},
		{"control character", "x\x00y", false},
		{"lines and tabs", "x\n\ty", true},
	} {
		if err := CheckThen(c.then); (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), "--then") {
			t.Errorf("%s: err=%v", c.name, err)
		}
	}
}
