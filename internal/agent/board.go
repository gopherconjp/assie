package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gopherconjp/discord-agent/internal/store"
)

type dmTurn struct {
	mu     sync.Mutex
	active bool
	closed []store.Item
}

func (d *dmTurn) begin() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active = true
}

func (d *dmTurn) end() []store.Item {
	d.mu.Lock()
	defer d.mu.Unlock()
	closed := d.closed
	d.active, d.closed = false, nil
	return closed
}

func (a *Agent) openBoard() string {
	var open []store.Item
	a.st.View(func(s store.State) { open = boardFor(s, a.now(), false) })
	return wrapExternal(boardViews(open))
}

func (a *Agent) closeFromDM(ctx context.Context, id int, reason string) (string, error) {
	a.dm.mu.Lock()
	defer a.dm.mu.Unlock()
	if !a.dm.active {
		return "", errors.New("項目を閉じられるのは、オーナーとの DM の会話中だけです")
	}
	it, ok := a.changeItem(ctx, id, func(it *store.Item) bool {
		if it.Status != store.StatusOpen && it.Status != store.StatusFailed {
			return false
		}
		it.Status = store.StatusDone
		it.Result = "会話で済ませた: " + oneLine(reason)
		return true
	})
	if !ok {
		return "", fmt.Errorf("#%d は閉じられません（開いている項目か失敗した項目の番号を渡してください）", id)
	}
	a.log.Info("close from conversation", "item", id, "reason", reason)
	a.dm.closed = append(a.dm.closed, it)
	return fmt.Sprintf("#%d「%s」を閉じました。オーナーへの返事にも出ます。", it.ID, it.Title), nil
}

func closedNotice(closed []store.Item) string {
	var b strings.Builder
	for _, it := range closed {
		fmt.Fprintf(&b, "\n✅ ボードの #%d「%s」を閉じました。", it.ID, it.Title)
	}
	return b.String()
}
