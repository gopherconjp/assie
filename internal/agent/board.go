package agent

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gopherconjp/discord-agent/internal/store"
)

type place int

const (
	notTalking place = iota
	inDM
	inChannel
)

type turn struct {
	mu      sync.Mutex
	place   place
	routine string
	closed  []store.Item
}

func (t *turn) begin(p place) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.place = p
}

func (t *turn) beginRoutine(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.routine = name
}

func (t *turn) now() (place, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.place, t.routine
}

func (t *turn) end() []store.Item {
	t.mu.Lock()
	defer t.mu.Unlock()
	closed := t.closed
	t.place, t.routine, t.closed = notTalking, "", nil
	return closed
}

func (a *Agent) openBoard() (string, error) {
	a.talking.mu.Lock()
	defer a.talking.mu.Unlock()
	if a.talking.place == inChannel {
		return "", errors.New("チャンネルの会話ではボードを見られません（返事をほかの人も読むため）")
	}
	return wrapExternal(boardViews(a.openItems())), nil
}

func (a *Agent) openItems() []store.Item {
	var open []store.Item
	a.st.View(func(s store.State) { open = boardFor(s, a.now(), false) })
	return open
}

func (a *Agent) closeFromDM(id int, reason string) (string, error) {
	a.talking.mu.Lock()
	defer a.talking.mu.Unlock()
	if a.talking.place != inDM {
		return "", errors.New("項目を閉じられるのは、オーナーとの DM の会話中だけです")
	}
	it, ok, err := a.updateItem(id, func(it *store.Item) bool {
		if !it.Actionable() {
			return false
		}
		it.Status = store.StatusDone
		it.Result = "会話で済ませた: " + oneLine(reason)
		return true
	})
	if !ok {
		return "", fmt.Errorf("#%d は閉じられません（開いている項目か失敗した項目の番号を渡してください）", id)
	}
	a.talking.closed = append(a.talking.closed, it)
	if err != nil {
		a.log.Error("close from conversation", "item", id, "err", err)
		return "", fmt.Errorf("#%d は閉じましたが、保存できませんでした。常駐プロセスを再起動すると開いた状態に戻ることがあります: %w", id, err)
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
