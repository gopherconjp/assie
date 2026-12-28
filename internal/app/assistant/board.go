package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

func (a *Assistant) openBoard(t *turn) (string, error) {
	if t.readByOthers() {
		return "", errors.New("チャンネルの会話ではボードを見られません（返事をほかの人も読むため）")
	}
	return prompt.Board(a.posts.cards.openItems()), nil
}

func (c *cards) openItems() []store.Item {
	var open []store.Item
	c.st.View(func(s store.State) { open = boardFor(s, c.now(), false) })
	return open
}

func (c *cards) closeInTalk(id int, reason string) (store.Item, bool, error) {
	return c.updateItem(id, func(it *store.Item) bool {
		if !it.Actionable() {
			return false
		}
		it.Status = store.StatusDone
		it.Result = "会話で済ませた: " + chars.OneLine(reason)
		return true
	})
}

func (a *Assistant) closeFromDM(_ context.Context, t *turn, args query.CloseArgs) (string, error) {
	isDM, closed, err := t.closeInDM(func() (store.Item, bool, error) {
		return a.posts.cards.closeInTalk(args.ItemID, args.Reason)
	})
	if !isDM {
		return "", errors.New("項目を閉じられるのは、オーナーとの DM の会話中だけです")
	}
	if !closed {
		return "", fmt.Errorf("#%d は閉じられません（開いている項目か失敗した項目の番号を渡してください）", args.ItemID)
	}
	if err != nil {
		a.log.Error("close from conversation", "item", args.ItemID, "err", err)
		return "", fmt.Errorf("#%d は閉じましたが、まだ保存できていません。1分ごとに保存をやり直します。保存できないまま常駐プロセスが止まると、開いた状態に戻ります: %w", args.ItemID, err)
	}
	a.log.Info("close from conversation", "item", args.ItemID, "reason", args.Reason)
	return fmt.Sprintf("#%d を閉じました。番号と題名は、オーナーへの返事にプログラムが書き添えます。", args.ItemID), nil
}

func closedNotice(closed []store.Item) string {
	var b strings.Builder
	for _, it := range closed {
		fmt.Fprintf(&b, "\n✅ ボードの #%d「%s」を閉じました。", it.ID, it.Title)
	}
	return b.String()
}
