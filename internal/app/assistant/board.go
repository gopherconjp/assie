package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

type cards struct {
	board.Board
}

func (c *cards) openBoard(t *turn) (string, error) {
	if t.readByOthers() {
		return "", errors.New("チャンネルの会話ではボードを見られません（返事をほかの人も読むため）")
	}
	return prompt.Board(c.OpenItems()), nil
}

func (c *cards) closeFromDM(_ context.Context, t *turn, args query.CloseArgs) (string, error) {
	isDM, closed, err := t.closeInDM(func() (store.Item, bool, error) {
		return c.Close(args.ItemID, args.Reason)
	})
	if !isDM {
		return "", errors.New("項目を閉じられるのは、オーナーとの DM の会話中だけです")
	}
	if !closed {
		return "", fmt.Errorf("#%d は閉じられません（開いている項目か失敗した項目の番号を渡してください）", args.ItemID)
	}
	if err != nil {
		c.Log.Error("close from conversation", "item", args.ItemID, "err", err)
		return "", fmt.Errorf("#%d は閉じましたが、まだ保存できていません。1分ごとに保存をやり直します。保存できないまま常駐プロセスが止まると、開いた状態に戻ります: %w", args.ItemID, err)
	}
	c.Log.Info("close from conversation", "item", args.ItemID, "reason", args.Reason)
	return fmt.Sprintf("#%d を閉じました。番号と題名は、オーナーへの返事にプログラムが書き添えます。", args.ItemID), nil
}

func closedNotice(closed []store.Item) string {
	var b strings.Builder
	for _, it := range closed {
		fmt.Fprintf(&b, "\n✅ ボードの #%d「%s」を閉じました。", it.ID, it.Title)
	}
	return b.String()
}

func (a *Assistant) Superseded(id int, messageID string) bool {
	return a.cards.Superseded(id, messageID)
}

func (a *Assistant) showBoard(ctx context.Context, m Msg) error {
	done, left, _ := a.cards.ResendAll(ctx)
	return a.talks.answerInDM(ctx, m, boardNotice(len(done), left))
}

func boardNotice(done int, left []store.Item) string {
	if done == 0 && len(left) == 0 {
		return "開いている項目はありません。"
	}
	var b strings.Builder
	if done > 0 {
		fmt.Fprintf(&b, "%d 件を、ボタン付きで出し直しました。\n", done)
	}
	if len(left) > 0 {
		b.WriteString("今回出し直していない項目:\n" + boardSummary(left))
	}
	if slices.ContainsFunc(left, store.Item.Actionable) {
		b.WriteString("もう一度 `!board` と送ると、古いメッセージの項目から出し直します。\n")
	}
	return b.String()
}

func (c *cards) resendFromAgent(ctx context.Context, t *turn, args query.ResendArgs) (string, error) {
	if _, ok := t.withOwner(); !ok {
		return "", errors.New("項目を出し直せるのは、オーナーとの DM の会話中と、ルーティンの実行中だけです")
	}
	if len(args.ItemIDs) == 0 && !args.All {
		return "", errors.New("出し直す項目の番号か、すべてを指定してください")
	}
	var done []int
	var left []store.Item
	var err error
	if args.All {
		done, left, err = c.ResendAll(ctx)
	} else {
		slices.Sort(args.ItemIDs)
		ids := slices.Compact(args.ItemIDs)
		if len(ids) > board.MaxResend {
			return "", fmt.Errorf("一度に出し直せるのは %d 件までです（%d 件ありました）", board.MaxResend, len(ids))
		}
		done, err = c.Resend(ctx, ids)
	}
	var b strings.Builder
	if len(done) > 0 {
		fmt.Fprintf(&b, "%s を、ボタン付きで DM に出し直しました。返事に項目を書き直さないでください。ルーティンでほかに知らせることがなければ、%s とだけ返してください。\n", prompt.Numbers(done), prompt.NoReport)
	}
	left = slices.DeleteFunc(left, func(it store.Item) bool { return !it.Actionable() })
	if len(left) > 0 {
		fmt.Fprintf(&b, "残りは %s。要るなら、番号を渡して（一度に %d 件まで）出し直してください。\n", prompt.Numbers(board.IDs(left)), board.MaxResend)
	}
	if err != nil {
		return "", fmt.Errorf("%s出し直せなかった項目があります。\n%w", b.String(), err)
	}
	if b.Len() == 0 {
		return "出し直せる項目はありません。", nil
	}
	return strings.TrimSpace(b.String()), nil
}

func boardSummary(items []store.Item) string {
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "- #%d [%s] %s", it.ID, it.Status.Label(), it.Title)
		if it.Status == store.StatusFailed && it.Result != "" {
			fmt.Fprintf(&b, "（%s）", chars.OneLine(it.Result))
		}
		b.WriteString("\n")
	}
	return b.String()
}
