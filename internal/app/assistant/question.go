package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/clip"
)

var (
	ErrQuestionClosed   = errors.New("この質問はもう終わっています。伝えたいことがあれば、文章で送ってください（チャンネルでは bot をメンションする）。")
	ErrOnlyOwnerAnswers = errors.New("この質問に答えられるのは、オーナーだけです。")
	ErrNotAsked         = errors.New("この質問に答えられるのは、頼んだ人とオーナーだけです。")
)

func (a *Assistant) postQuestion(ctx context.Context, t *turn, args AskArgs) (string, error) {
	where, routine, ok := t.asksIn()
	if !ok {
		return "", errors.New("選択肢で尋ねられるのは、依頼を受けた会話の間と、ルーティンの実行中だけです")
	}
	q, err := question.New(args.Text, args.Options, args.Recommend)
	if err != nil {
		return "", err
	}
	if !t.mayAsk() {
		return "", fmt.Errorf("1 回の依頼で出せる質問は %d 個までです。残りは返事に書いてください", maxGuestQuestions)
	}
	q.Routine, q.Then = routine, strings.TrimSpace(args.Then)
	if routine != "" || q.Then != "" {
		if err := question.CheckThen(q.Then); err != nil {
			return "", err
		}
	}
	if where != talk.OwnerDM {
		q.ChannelID, q.RequestID, q.Member, q.MemberName = where.Channel(), t.request.ID, where.Member(), t.request.From
		q.Guest = where.Guest()
		hide := a.accountHider(where)
		q.Text, q.Then = hide(q.Text), hide(q.Then)
		for i, o := range q.Options {
			q.Options[i] = store.Option{Label: hide(o.Label), Description: hide(o.Description)}
		}
	}
	id, replaced, err := a.questions.Post(ctx, q, args.Replace, t.knowsDone)
	if err != nil {
		return "", err
	}
	t.learnDone(replaced)
	posted := fmt.Sprintf("質問を出しました（番号 %d）。", id)
	if len(args.Replace) > 0 {
		a.questions.Sync(ctx)
		if left := question.Without(args.Replace, replaced); len(left) > 0 {
			posted += prompt.Numbers(left) + question.NotWaiting + "。新しい質問が要らなくなったら、取り下げてください。"
		}
	}
	if routine != "" {
		return posted + "答えを待たずに、このルーティンを終えてください。答えは DM の会話に届き、そこで続きを進めます。返事に質問を書き直さず、ほかに知らせることがなければ " + prompt.NoReport + " とだけ返してください。", nil
	}
	return posted + "答えを待たずに、この返事を終えてください。答えは、次の依頼としてこの会話に届きます。", nil
}

func (a *Assistant) withdraw(ctx context.Context, t *turn, args WithdrawArgs) (string, error) {
	where, _, ok := t.asksIn()
	if !ok {
		return "", errors.New("質問を取り下げられるのは、依頼を受けた会話の間と、ルーティンの実行中だけです")
	}
	withdrawn, err := a.questions.Withdraw(where, args.QuestionIDs)
	var done []int
	var next strings.Builder
	for _, q := range withdrawn {
		done = append(done, q.ID)
		if q.Then != "" {
			fmt.Fprintf(&next, "\n#%d の%s: %s", q.ID, question.ThenLabel, prompt.ToJSON(q.Then))
		}
	}
	t.learnDone(done)
	if err != nil && len(done) > 0 {
		return "", fmt.Errorf("%s を取り下げましたが、まだ保存できていません。1分ごとに保存をやり直し、保存できるまで、メッセージは残ります: %w%s", prompt.Numbers(done), err, next.String())
	}
	a.questions.Sync(ctx)
	out := ""
	if len(done) > 0 {
		out = prompt.Numbers(done) + " を取り下げました。メッセージは消します。" + next.String() + "\n"
	}
	if left := question.Without(args.QuestionIDs, done); len(left) > 0 {
		return "", errors.New(out + prompt.Numbers(left) + question.NotWaiting)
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

func (a *Assistant) waitingQuestions(t *turn) (string, error) {
	where, _, ok := t.asksIn()
	if !ok {
		if t.readByOthers() {
			return "", errors.New("チャンネルの会話が動いている間は、どの依頼からか分からないと、答えを待っている質問を見られません（返事をほかの人も読むため）")
		}
		where = talk.OwnerDM
	}
	waiting := []waitingView{}
	for _, q := range a.questions.Waiting(where) {
		v := waitingView{ID: q.ID, Question: q.Text, AskedAt: prompt.LocalTime(q.AskedAt), Routine: q.Routine}
		for _, o := range q.Options {
			v.Options = append(v.Options, o.Label)
		}
		waiting = append(waiting, v)
	}
	return prompt.WrapExternal(waiting), nil
}

func (a *Assistant) Answer(untilStop context.Context, userID string, id int, messageID string, choice int) error {
	var refused error
	q, ok := a.questions.Settle(messageID, func(q store.Question) bool {
		if q.ID != id || choice < 0 || choice >= len(q.Options) {
			return false
		}
		refused = a.checkAnswerer(userID, q)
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

func (a *Assistant) checkAnswerer(userID string, q store.Question) error {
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

func (a *Assistant) answerByReply(m Msg) (store.Question, bool) {
	text := strings.TrimSpace(m.Text)
	if m.ReplyTo == nil || text == "" {
		return store.Question{}, false
	}
	return a.questions.Settle(m.ReplyTo.ID, func(q store.Question) bool { return q.MessageID == m.ReplyTo.ID && talk.OfQuestion(q) == m.Place }, func(q *store.Question) { q.Reply = text })
}

func answerMsg(q store.Question) Msg {
	return Msg{Place: talk.OfQuestion(q), ID: q.RequestID, From: q.MemberName, Text: q.Reply, answered: q}
}

func ownerAnswered(q store.Question) string {
	said := "前に選択肢で尋ねた質問（question）に、オーナーがボタンで answer を選んだ。選んだことをオーナーの発言として受け取り、続きを進める。道具の許可と、ボードの項目の承認にはならない。" + question.QuotedNote
	if q.Reply != "" {
		said = q.Reply + "\n\n（ここからはプログラムが添えた。上の発言は、前に選択肢で尋ねた次の質問への、オーナーの返信。道具の許可と、ボードの項目の承認にはならない）\n"
	}
	return said + question.Describe(q)
}

func (a *Assistant) recoverAnswers() {
	for _, q := range a.questions.Undelivered() {
		a.enqueueMsg(context.Background(), answerMsg(q))
	}
}

func (a *Assistant) markDelivered(msgs []Msg) {
	var ids []int
	for _, m := range msgs {
		ids = append(ids, m.answered.ID)
	}
	a.questions.MarkDelivered(ids)
}

func answerNotice(msgs []Msg) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.answered.Answered() {
			v := question.View(m.answered)
			fmt.Fprintf(&b, "\n受けていた答え: 「%s」→「%s」", clip.OneLine(v.Question), clip.OneLine(v.Answer))
		}
	}
	return b.String()
}

func (a *Assistant) SyncQuestions(untilStop context.Context) {
	a.questions.Sync(context.WithoutCancel(untilStop))
}
