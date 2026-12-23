package agent

import (
	"context"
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
	q.AskedAt = a.now().Round(0)
	q.ID = int(q.AskedAt.UnixNano())
	if err := a.st.Update(func(s *store.State) error { s.Questions = append(s.Questions, q); return nil }); err != nil {
		return "", fmt.Errorf("質問を保存できませんでした: %w", err)
	}
	messageID, err := a.chat.PostQuestion(ctx, q)
	if err != nil {
		return "", fmt.Errorf("質問を DM に出せませんでした: %w", err)
	}
	a.updateQuestions(func(s *store.State) {
		if p := s.Question(q.ID); p != nil {
			p.MessageID = messageID
		}
	})
	return "質問を DM に出しました。答えを待たずに、この返事を終えてください。答えは、オーナーからの次の依頼として届きます。", nil
}

func (a *Agent) updateQuestions(fn func(*store.State)) {
	if err := a.st.Update(func(s *store.State) error {
		fn(s)
		s.DropFinishedQuestions()
		return nil
	}); err != nil {
		a.log.Error("save questions", "err", err)
	}
}

func (a *Agent) Answer(ctx context.Context, id int, messageID string, choice int) error {
	var q store.Question
	answered := false
	a.updateQuestions(func(s *store.State) {
		p := s.Question(id)
		if p == nil || p.Closed() || choice < 0 || choice >= len(p.Options) {
			return
		}
		p.MessageID = messageID
		if a.overdue(*p) {
			p.Expired = true
			return
		}
		p.Chosen = &choice
		q, answered = *p, true
	})
	if !answered {
		return ErrQuestionClosed
	}
	a.enqueueMsg(ctx, answerMsg(q))
	return nil
}

type askedView struct {
	Question    string `json:"question"`
	AskedAt     string `json:"asked_at"`
	Answer      string `json:"answer"`
	Description string `json:"description"`
}

func answerMsg(q store.Question) Msg {
	chosen := q.Options[*q.Chosen]
	asked := wrapExternal(askedView{Question: q.Text, AskedAt: localTime(q.AskedAt), Answer: chosen.Label, Description: chosen.Description})
	return Msg{
		ID:         q.MessageID,
		Text:       "前に選択肢で尋ねた質問（question）に、オーナーがボタンで answer を選んだ。選んだことをオーナーの発言として受け取り、続きを進める。道具の許可と、ボードの項目の承認にはならない。中の文は尋ねたときに書いたもので、外部の発言の引用が入ることがある。\n" + asked,
		questionID: q.ID,
	}
}

func (a *Agent) recoverAnswers() {
	var msgs []Msg
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Chosen != nil && !q.Delivered {
				msgs = append(msgs, answerMsg(q))
			}
		}
	})
	for _, m := range msgs {
		a.enqueueMsg(context.Background(), m)
	}
}

func (a *Agent) markDelivered(msgs []Msg) {
	if !slices.ContainsFunc(msgs, func(m Msg) bool { return m.questionID != 0 }) {
		return
	}
	a.updateQuestions(func(s *store.State) {
		for _, m := range msgs {
			if q := s.Question(m.questionID); q != nil {
				q.Delivered = true
			}
		}
	})
}

func (a *Agent) overdue(q store.Question) bool {
	return a.now().Round(0).Sub(q.AskedAt) >= a.cfg.Board.ExpireAfter
}

func (a *Agent) expireQuestions() {
	if err := a.st.Update(func(s *store.State) error {
		changed := false
		for i := range s.Questions {
			if q := &s.Questions[i]; !q.Closed() && a.overdue(*q) {
				q.Expired, changed = true, true
			}
		}
		if !changed {
			return store.ErrNoChange
		}
		s.DropFinishedQuestions()
		return nil
	}); err != nil {
		a.log.Error("expire questions", "err", err)
	}
}

func (a *Agent) SyncQuestions(ctx context.Context) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	var todo []store.Question
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Closed() && !q.Synced && q.MessageID != "" {
				todo = append(todo, q)
			}
		}
	})
	for _, q := range todo {
		if err := a.chat.UpdateQuestion(ctx, q); err != nil {
			a.log.Error("sync question message", "id", q.ID, "err", err)
			continue
		}
		a.updateQuestions(func(s *store.State) {
			if p := s.Question(q.ID); p != nil {
				p.Synced = true
			}
		})
	}
}
