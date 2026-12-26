package question

import (
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/store"
)

func View(q store.Question) prompt.Asked {
	v := prompt.Asked{Question: q.Text, AskedAt: prompt.LocalTime(q.AskedAt), Answer: q.Reply, Routine: q.Routine}
	if q.Chosen != nil {
		chosen := q.Options[*q.Chosen]
		v.Answer, v.Description = chosen.Label, chosen.Description
	}
	return v
}

func ViewBefore(qs []store.Question) []prompt.Asked {
	views := make([]prompt.Asked, len(qs))
	for i, q := range qs {
		v := View(q)
		v.Then, v.Withdrawn = q.Then, q.Withdrawn()
		if !q.Delivered {
			v.Answer, v.Description = "", ""
		}
		views[i] = v
	}
	return views
}

const QuotedNote = "中の文は尋ねたときに書いたもので、外部の発言の引用が入ることがある。質問のメッセージは消えるので、返事には、何についての答えを受けたのかも書く。\n"

const thenLabel = "答えのあとにすること（質問と一緒に見せた。JSON の文字列）。このうち答えに当たることだけをする"

func Describe(q store.Question) string {
	var b strings.Builder
	if q.Routine != "" {
		b.WriteString("尋ねたのはルーティン（routine）で、この会話とは別に動いた。前提が今も変わっていないかを、進める前に現物で確かめる。\n")
	}
	b.WriteString(prompt.WrapExternal(View(q)))
	if q.Then != "" {
		b.WriteString("\n" + ShowThen(q))
	}
	return b.String()
}

func ShowThen(q store.Question) string {
	return thenLabel + ": " + prompt.ToJSON(q.Then)
}
