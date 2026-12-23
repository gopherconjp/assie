package agent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/gopherconjp/assie/internal/store"
)

func (a *Agent) openBoard(turnKey string) (string, error) {
	if a.turns.readByOthers(turnKey) {
		return "", errors.New("チャンネルの会話ではボードを見られません（返事をほかの人も読むため）")
	}
	return wrapExternal(boardViews(a.openItems())), nil
}

func (a *Agent) openItems() []store.Item {
	var open []store.Item
	a.st.View(func(s store.State) { open = boardFor(s, a.now(), false) })
	return open
}

func (a *Agent) closeFromDM(turnKey string, id int, reason string) (string, error) {
	isDM, closed, err := a.turns.of(turnKey).closeInDM(func() (store.Item, bool, error) {
		return a.updateItem(id, func(it *store.Item) bool {
			if !it.Actionable() {
				return false
			}
			it.Status = store.StatusDone
			it.Result = "会話で済ませた: " + oneLine(reason)
			return true
		})
	})
	if !isDM {
		return "", errors.New("項目を閉じられるのは、オーナーとの DM の会話中だけです")
	}
	if !closed {
		return "", fmt.Errorf("#%d は閉じられません（開いている項目か失敗した項目の番号を渡してください）", id)
	}
	if err != nil {
		a.log.Error("close from conversation", "item", id, "err", err)
		return "", fmt.Errorf("#%d は閉じましたが、まだ保存できていません。1分ごとに保存をやり直します。保存できないまま常駐プロセスが止まると、開いた状態に戻ります: %w", id, err)
	}
	a.log.Info("close from conversation", "item", id, "reason", reason)
	return fmt.Sprintf("#%d を閉じました。番号と題名は、オーナーへの返事にプログラムが書き添えます。", id), nil
}

func closedNotice(closed []store.Item) string {
	var b strings.Builder
	for _, it := range closed {
		fmt.Fprintf(&b, "\n✅ ボードの #%d「%s」を閉じました。", it.ID, it.Title)
	}
	return b.String()
}
