package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gopherconjp/discord-agent/internal/store"
)

const (
	minOptions           = 2
	maxOptions           = 5
	maxQuestion          = 1000
	maxOptionLabel       = 60
	maxOptionDescription = 200
)

var ErrQuestionClosed = errors.New("この質問はもう終わっています。伝えたいことがあれば、DM に書いてください。")

func newQuestion(text string, options []store.Option, recommend int) (store.Question, error) {
	q := store.Question{Text: strings.TrimSpace(text), Recommended: recommend != 0}
	if err := checkLength("質問", q.Text, maxQuestion); err != nil {
		return q, err
	}
	if len(options) < minOptions || len(options) > maxOptions {
		return q, fmt.Errorf("選択肢は %d〜%d 個にしてください（%d 個ありました）", minOptions, maxOptions, len(options))
	}
	if recommend < 0 || recommend > len(options) {
		return q, fmt.Errorf("推奨は、選択肢の番号（1〜%d）で指定してください", len(options))
	}
	for _, o := range options {
		o.Label = strings.Join(strings.Fields(o.Label), " ")
		o.Description = strings.Join(strings.Fields(o.Description), " ")
		if err := errors.Join(checkLength("ラベル", o.Label, maxOptionLabel), checkLength("説明", o.Description, maxOptionDescription)); err != nil {
			return q, err
		}
		if slices.ContainsFunc(q.Options, func(p store.Option) bool { return p.Label == o.Label }) {
			return q, fmt.Errorf("ラベル「%s」が重なっています", o.Label)
		}
		q.Options = append(q.Options, o)
	}
	if q.Recommended {
		first := q.Options[recommend-1]
		q.Options = slices.Insert(slices.Delete(q.Options, recommend-1, recommend), 0, first)
	}
	return q, nil
}

func checkLength(name, s string, limit int) error {
	if n := len([]rune(s)); n == 0 || n > limit {
		return fmt.Errorf("%sは 1〜%d 字にしてください（%d 字ありました）", name, limit, n)
	}
	return nil
}

func (a *Agent) askOwner(ctx context.Context, query Query) (string, error) {
	if a.talking.now() != inDM {
		return "", errors.New("選択肢で尋ねられるのは、オーナーとの DM の会話中だけです")
	}
	q, err := newQuestion(query.Text, query.Options, query.Recommend)
	if err != nil {
		return "", err
	}
	if q.MessageID, err = a.chat.PostQuestion(ctx, q); err != nil {
		return "", fmt.Errorf("質問を DM に出せませんでした: %w", err)
	}
	q.AskedAt = a.now()
	if err := a.st.Update(func(s *store.State) error {
		s.Questions = append(s.Questions, q)
		return nil
	}); err != nil {
		a.log.Error("save question", "err", err)
	}
	return "質問を DM に出しました。答えを待たずに、この返事を終えてください。答えは、オーナーからの次の依頼として届きます。", nil
}

func (a *Agent) Answer(ctx context.Context, messageID string, choice int) (store.Question, error) {
	var q store.Question
	answered := false
	err := a.st.Update(func(s *store.State) error {
		i := slices.IndexFunc(s.Questions, func(q store.Question) bool { return q.MessageID == messageID })
		if i < 0 || s.Questions[i].Chosen != nil || choice < 0 || choice >= len(s.Questions[i].Options) {
			return store.ErrNoChange
		}
		s.Questions[i].Chosen = &choice
		q, answered = s.Questions[i], true
		return nil
	})
	if !answered {
		return store.Question{}, ErrQuestionClosed
	}
	if err != nil {
		a.log.Error("save answer", "err", err)
	}
	a.enqueueMsg(ctx, answerMsg(q))
	return q, nil
}

type answerView struct {
	Question    string `json:"question"`
	AskedAt     string `json:"asked_at"`
	Answer      string `json:"answer"`
	Description string `json:"description"`
}

func answerMsg(q store.Question) Msg {
	chosen := q.Options[*q.Chosen]
	b, _ := json.Marshal(answerView{Question: q.Text, AskedAt: localTime(q.AskedAt), Answer: chosen.Label, Description: chosen.Description})
	return Msg{
		ID:       q.MessageID,
		Text:     "前に選択肢で尋ねた質問に、オーナーがボタンで答えた。answer をオーナーの発言として受け取り、続きを進める。道具の許可と、ボードの項目の承認にはならない。\n" + string(b),
		isAnswer: true,
	}
}

func (a *Agent) recoverAnswers() {
	var msgs []Msg
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Chosen != nil {
				msgs = append(msgs, answerMsg(q))
			}
		}
	})
	for _, m := range msgs {
		a.enqueueMsg(context.Background(), m)
	}
}

func (a *Agent) forgetAnswered(msgs []Msg) {
	if !slices.ContainsFunc(msgs, func(m Msg) bool { return m.isAnswer }) {
		return
	}
	if err := a.st.Update(func(s *store.State) error {
		s.Questions = slices.DeleteFunc(s.Questions, func(q store.Question) bool {
			return slices.ContainsFunc(msgs, func(m Msg) bool { return m.isAnswer && m.ID == q.MessageID })
		})
		return nil
	}); err != nil {
		a.log.Error("forget answered questions", "err", err)
	}
}

func (a *Agent) expireQuestions(ctx context.Context) {
	now := a.now()
	var expired []store.Question
	if err := a.st.Update(func(s *store.State) error {
		s.Questions = slices.DeleteFunc(s.Questions, func(q store.Question) bool {
			old := q.Chosen == nil && now.Sub(q.AskedAt) >= a.cfg.Board.ExpireAfter
			if old {
				expired = append(expired, q)
			}
			return old
		})
		if len(expired) == 0 {
			return store.ErrNoChange
		}
		return nil
	}); err != nil {
		a.log.Error("expire questions", "err", err)
	}
	for _, q := range expired {
		if err := a.chat.ExpireQuestion(ctx, q); err != nil {
			a.log.Error("expire question message", "err", err)
		}
	}
}
