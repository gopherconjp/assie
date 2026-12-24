package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/gopherconjp/assie/internal/store"
)

const (
	minOptions           = 2
	maxOptions           = 5
	maxQuestion          = 1000
	maxOptionLabel       = 60
	maxOptionDescription = 200
	maxThen              = 1000
)

var (
	ErrQuestionClosed   = errors.New("この質問はもう終わっています。伝えたいことがあれば、文章で送ってください（チャンネルでは bot をメンションする）。")
	ErrOnlyOwnerAnswers = errors.New("この質問に答えられるのは、オーナーだけです。")
	ErrNotAsked         = errors.New("この質問に答えられるのは、頼んだ人とオーナーだけです。")
)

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

func (a *Agent) postQuestion(ctx context.Context, t *turn, args AskArgs) (string, error) {
	where, routine, ok := t.asksIn()
	if !ok {
		return "", errors.New("選択肢で尋ねられるのは、依頼を受けた会話の間と、ルーティンの実行中だけです")
	}
	q, err := newQuestion(args.Text, args.Options, args.Recommend)
	if err != nil {
		return "", err
	}
	if !t.mayAsk() {
		return "", fmt.Errorf("1 回の依頼で出せる質問は %d 個までです。残りは返事に書いてください", maxGuestQuestions)
	}
	q.Routine, q.Then = routine, strings.TrimSpace(args.Then)
	if routine != "" || q.Then != "" {
		if err := checkLength("答えのあとにすること（--then）", q.Then, maxThen); err != nil {
			return "", err
		}
		if strings.Contains(q.Then, "```") || strings.ContainsFunc(q.Then, hidden) {
			return "", errors.New("答えのあとにすること（--then）に、``` と、見えない文字は書けません（渡す文をそのまま見せるため）")
		}
	}
	if where != OwnerDM {
		q.ChannelID, q.RequestID, q.Member, q.MemberName = where.channelID, t.request.ID, where.member, t.request.From
		q.Guest = where.guest
		hide := a.accountHider(where)
		q.Text, q.Then = hide(q.Text), hide(q.Then)
		for i, o := range q.Options {
			q.Options[i] = store.Option{Label: hide(o.Label), Description: hide(o.Description)}
		}
	}
	q.AskedAt = a.now().Round(0)
	q.ID = int(q.AskedAt.UnixNano())
	asked := false
	var gone []int
	if err := a.st.Update(func(s *store.State) bool {
		var open []int
		for _, p := range s.Questions {
			if !p.Closed() && QuestionDest(p) == where {
				open = append(open, p.ID)
			}
		}
		gone = without(args.Replace, open)
		asked = slices.ContainsFunc(s.Questions, func(p store.Question) bool {
			return p.Text == q.Text && p.Then == q.Then && slices.EqualFunc(p.Options, q.Options, sameLabel) && !t.knowsDone(p.ID) && a.shownBy(routine, p) && !slices.Contains(args.Replace, p.ID)
		})
		if asked || len(gone) > 0 {
			return false
		}
		s.Questions = append(s.Questions, q)
		return true
	}); err != nil {
		return "", fmt.Errorf("質問を出しませんでした: %w", err)
	}
	if len(gone) > 0 {
		return "", fmt.Errorf("質問を出しませんでした: %s%s", numbers(gone), notWaiting)
	}
	if asked {
		return "", errors.New("質問を出しませんでした: 同じ質問が、もうオーナーの答えを待っているか、このルーティンが動いている間に済みました")
	}
	messageID, err := a.chat.PostQuestion(ctx, q)
	if err != nil {
		return "", fmt.Errorf("質問を出せませんでした: %w", err)
	}
	var replaced []int
	a.updateQuestions(func(p *store.Question) bool {
		if p.ID == q.ID {
			p.MessageID = messageID
			return true
		}
		if !a.withdrawIfAsked(where, p, args.Replace) {
			return false
		}
		replaced = append(replaced, p.ID)
		return true
	})
	t.learnDone(replaced)
	posted := fmt.Sprintf("質問を出しました（番号 %d）。", q.ID)
	if len(args.Replace) > 0 {
		a.syncQuestions(ctx)
		if left := without(args.Replace, replaced); len(left) > 0 {
			posted += numbers(left) + notWaiting + "。新しい質問が要らなくなったら、取り下げてください。"
		}
	}
	if routine != "" {
		return posted + "答えを待たずに、このルーティンを終えてください。答えは DM の会話に届き、そこで続きを進めます。返事に質問を書き直さず、ほかに知らせることがなければ " + noReport + " とだけ返してください。", nil
	}
	return posted + "答えを待たずに、この返事を終えてください。答えは、次の依頼としてこの会話に届きます。", nil
}

const notWaiting = " は、答えを待っている質問ではありません（先に答えが届いたか、もう終わっています。届いた答えは、次の依頼として会話に渡ります）"

func (a *Agent) withdrawIfAsked(where Dest, q *store.Question, ids []int) bool {
	if q.Closed() || QuestionDest(*q) != where || !slices.Contains(ids, q.ID) {
		return false
	}
	q.WithdrawnAt = a.now().Round(0)
	return true
}

func without(ids, drop []int) []int {
	return slices.DeleteFunc(slices.Clone(ids), func(id int) bool { return slices.Contains(drop, id) })
}

func (a *Agent) withdraw(ctx context.Context, t *turn, args WithdrawArgs) (string, error) {
	where, _, ok := t.asksIn()
	if !ok {
		return "", errors.New("質問を取り下げられるのは、依頼を受けた会話の間と、ルーティンの実行中だけです")
	}
	var done []int
	var next strings.Builder
	err := a.changeQuestions(func(q *store.Question) bool {
		if !a.withdrawIfAsked(where, q, args.QuestionIDs) {
			return false
		}
		done = append(done, q.ID)
		if q.Then != "" {
			fmt.Fprintf(&next, "\n#%d の%s: %s", q.ID, thenLabel, toJSON(q.Then))
		}
		return true
	})
	t.learnDone(done)
	if err != nil && len(done) > 0 {
		return "", fmt.Errorf("%s を取り下げましたが、まだ保存できていません。1分ごとに保存をやり直し、保存できるまで、メッセージは残ります: %w%s", numbers(done), err, next.String())
	}
	a.syncQuestions(ctx)
	out := ""
	if len(done) > 0 {
		out = numbers(done) + " を取り下げました。メッセージは消します。" + next.String() + "\n"
	}
	if left := without(args.QuestionIDs, done); len(left) > 0 {
		return "", errors.New(out + numbers(left) + notWaiting)
	}
	return strings.TrimSpace(out), nil
}

type waitingView struct {
	ID       int      `json:"id"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
	AskedAt  string   `json:"asked_at"`
	Routine  string   `json:"routine,omitempty"`
}

func (a *Agent) waitingQuestions(t *turn) (string, error) {
	where, _, ok := t.asksIn()
	if !ok {
		if t.readByOthers() {
			return "", errors.New("チャンネルの会話が動いている間は、どの依頼からか分からないと、答えを待っている質問を見られません（返事をほかの人も読むため）")
		}
		where = OwnerDM
	}
	waiting := []waitingView{}
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if QuestionDest(q) == where && !q.Closed() && q.MessageID != "" && !a.overdue(q) {
				v := waitingView{ID: q.ID, Question: q.Text, AskedAt: localTime(q.AskedAt), Routine: q.Routine}
				for _, o := range q.Options {
					v.Options = append(v.Options, o.Label)
				}
				waiting = append(waiting, v)
			}
		}
	})
	return WrapExternal(waiting), nil
}

func sameLabel(a, b store.Option) bool {
	return a.Label == b.Label
}

func hidden(r rune) bool {
	return r != '\n' && r != '\t' && unicode.In(r, unicode.Cc, unicode.Cf)
}

func (a *Agent) shownBy(routine string, q store.Question) bool {
	return routine != "" && q.Routine == routine && q.MessageID != "" && !a.overdue(q)
}

func (a *Agent) doneQuestions() []int {
	var ids []int
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Done() {
				ids = append(ids, q.ID)
			}
		}
	})
	return ids
}

func (a *Agent) askedBy(routine string) []askedView {
	var out []askedView
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if a.shownBy(routine, q) {
				v := viewAsked(q)
				v.Then, v.Withdrawn = q.Then, q.Withdrawn()
				if !q.Delivered {
					v.Answer, v.Description = "", ""
				}
				out = append(out, v)
			}
		}
	})
	return out
}

func (a *Agent) updateQuestions(fn func(*store.Question) bool) {
	if err := a.changeQuestions(fn); err != nil {
		a.log.Error("save questions", "err", err)
	}
}

func (a *Agent) changeQuestions(fn func(*store.Question) bool) error {
	return a.st.Update(func(s *store.State) bool {
		changed := false
		for i := range s.Questions {
			changed = fn(&s.Questions[i]) || changed
		}
		if !changed {
			return false
		}
		s.DropFinishedQuestions(a.now().Add(-a.cfg.Board.ExpireAfter))
		return true
	})
}

func (a *Agent) Answer(untilStop context.Context, userID string, id int, messageID string, choice int) error {
	var refused error
	q, ok := a.settle(messageID, func(q store.Question) bool {
		if q.ID != id || choice < 0 || choice >= len(q.Options) {
			return false
		}
		refused = a.mayAnswer(userID, q)
		return refused == nil
	}, func(q *store.Question) { q.Chosen, q.ByOwner = &choice, userID == a.cfg.Discord.OwnerID })
	if refused != nil {
		return refused
	}
	if !ok {
		return ErrQuestionClosed
	}
	a.enqueueMsg(untilStop, answerMsg(q))
	return nil
}

func (a *Agent) mayAnswer(userID string, q store.Question) error {
	switch {
	case userID == a.cfg.Discord.OwnerID:
		return nil
	case q.Member == "":
		return ErrOnlyOwnerAnswers
	case q.Guest:
		if userID != q.Member || !a.cfg.Discord.Guests.Answered() {
			return ErrNotAsked
		}
		if !a.guests.take(userID, a.now(), a.cfg.Discord.Guests) {
			return ErrGuestsBusy
		}
		return nil
	case userID == q.Member && slices.Contains(a.cfg.Discord.MemberIDs, userID):
		return nil
	}
	return ErrNotAsked
}

func (a *Agent) answerByReply(m Msg) (store.Question, bool) {
	text := strings.TrimSpace(m.Text)
	if m.ReplyTo == nil || text == "" {
		return store.Question{}, false
	}
	return a.settle(m.ReplyTo.ID, func(q store.Question) bool { return q.MessageID == m.ReplyTo.ID && QuestionDest(q) == m.Dest }, func(q *store.Question) { q.Reply = text })
}

func (a *Agent) settle(messageID string, match func(store.Question) bool, answer func(*store.Question)) (store.Question, bool) {
	var q store.Question
	a.updateQuestions(func(p *store.Question) bool {
		if p.Closed() || !match(*p) {
			return false
		}
		p.MessageID = messageID
		if a.overdue(*p) {
			p.Expired = true
			return true
		}
		answer(p)
		p.AnsweredAt = a.now().Round(0)
		q = *p
		return true
	})
	return q, q.Answered()
}

type askedView struct {
	Question    string `json:"question"`
	AskedAt     string `json:"asked_at"`
	Answer      string `json:"answer"`
	Description string `json:"description"`
	Routine     string `json:"routine,omitempty"`
	Then        string `json:"then,omitempty"`
	Withdrawn   bool   `json:"withdrawn,omitempty"`
}

func viewAsked(q store.Question) askedView {
	v := askedView{Question: q.Text, AskedAt: localTime(q.AskedAt), Answer: q.Reply, Routine: q.Routine}
	if q.Chosen != nil {
		chosen := q.Options[*q.Chosen]
		v.Answer, v.Description = chosen.Label, chosen.Description
	}
	return v
}

const quotedNote = "中の文は尋ねたときに書いたもので、外部の発言の引用が入ることがある。質問のメッセージは消えるので、返事には、何についての答えを受けたのかも書く。\n"

func answerMsg(q store.Question) Msg {
	return Msg{Dest: QuestionDest(q), ID: q.RequestID, From: q.MemberName, Text: q.Reply, answered: q}
}

func ownerAnswered(q store.Question) string {
	said := "前に選択肢で尋ねた質問（question）に、オーナーがボタンで answer を選んだ。選んだことをオーナーの発言として受け取り、続きを進める。道具の許可と、ボードの項目の承認にはならない。" + quotedNote
	if q.Reply != "" {
		said = q.Reply + "\n\n（ここからはプログラムが添えた。上の発言は、前に選択肢で尋ねた次の質問への、オーナーの返信。道具の許可と、ボードの項目の承認にはならない）\n"
	}
	return said + askedContext(q)
}

const thenLabel = "答えのあとにすること（質問と一緒に見せた。JSON の文字列）。このうち答えに当たることだけをする"

func askedContext(q store.Question) string {
	var b strings.Builder
	if q.Routine != "" {
		b.WriteString("尋ねたのはルーティン（routine）で、この会話とは別に動いた。前提が今も変わっていないかを、進める前に現物で確かめる。\n")
	}
	b.WriteString(WrapExternal(viewAsked(q)))
	if q.Then != "" {
		b.WriteString("\n" + thenLabel + ": " + toJSON(q.Then))
	}
	return b.String()
}

func (a *Agent) recoverAnswers() {
	var msgs []Msg
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.Answered() && !q.Delivered {
				msgs = append(msgs, answerMsg(q))
			}
		}
	})
	for _, m := range msgs {
		a.enqueueMsg(context.Background(), m)
	}
}

func answerNotice(msgs []Msg) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.answered.Answered() {
			v := viewAsked(m.answered)
			fmt.Fprintf(&b, "\n受けていた答え: 「%s」→「%s」", oneLine(v.Question), oneLine(v.Answer))
		}
	}
	return b.String()
}

func (a *Agent) markDelivered(msgs []Msg) {
	a.updateQuestions(func(q *store.Question) bool {
		if !slices.ContainsFunc(msgs, func(m Msg) bool { return m.answered.ID == q.ID }) {
			return false
		}
		q.Delivered = true
		return true
	})
}

func (a *Agent) overdue(q store.Question) bool {
	return a.now().Round(0).Sub(q.UpdatedAt()) >= a.cfg.Board.ExpireAfter
}

func (a *Agent) expireQuestions() {
	a.updateQuestions(func(q *store.Question) bool {
		if q.Closed() || !a.overdue(*q) {
			return false
		}
		q.Expired = true
		return true
	})
}

func (a *Agent) SyncQuestions(untilStop context.Context) {
	a.syncQuestions(context.WithoutCancel(untilStop))
}

func (a *Agent) syncQuestions(ctx context.Context) {
	a.cards.syncing.Lock()
	defer a.cards.syncing.Unlock()
	var todo []store.Question
	a.st.View(func(s store.State) {
		for _, q := range s.Questions {
			if q.MessageID != "" && (q.Done() && !q.Deleted || q.Answered() && !q.Delivered && !q.Synced) {
				todo = append(todo, q)
			}
		}
	})
	if len(todo) == 0 {
		return
	}
	if err := a.st.Flush(); err != nil {
		a.log.Error("save questions before closing messages", "err", err)
		return
	}
	for _, q := range todo {
		var err error
		if q.Done() {
			err = a.chat.DeleteMessage(ctx, QuestionDest(q), q.MessageID)
		} else {
			err = a.chat.UpdateQuestion(ctx, q)
		}
		if err != nil {
			a.log.Error("sync question message", "id", q.ID, "err", err)
			continue
		}
		a.updateQuestions(func(p *store.Question) bool {
			if p.ID != q.ID {
				return false
			}
			p.Synced, p.Deleted = true, q.Done()
			return true
		})
	}
}
