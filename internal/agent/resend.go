package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/discord-agent/internal/store"
)

const maxResend = 10

func (a *Agent) resendItem(ctx context.Context, id int) error {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	it := a.item(id)
	if !it.Actionable() {
		return errors.New("開いている項目か失敗した項目の番号ではありません")
	}
	unposted := it.MessageID == ""
	it, err := a.syncItem(ctx, it)
	if err != nil || unposted {
		return err
	}
	if it.OldMessageID != "" {
		return errors.New("前に出し直したときの古いメッセージを、まだ消せていません")
	}
	messageID, err := a.chat.PostPlaceholder(ctx, it)
	if err != nil {
		return err
	}
	it, err = a.saveMessage(id, func(p *store.Item) {
		p.OldMessageID, p.MessageID, p.SyncedAt = p.MessageID, messageID, time.Time{}
	})
	if err != nil {
		return err
	}
	_, err = a.syncItem(ctx, it)
	return err
}

func (a *Agent) Superseded(id int, messageID string) bool {
	it := a.item(id)
	return !it.SyncedAt.IsZero() && SnowflakeLess(messageID, it.MessageID)
}

func (a *Agent) resend(ctx context.Context, ids []int) ([]int, error) {
	var done []int
	var errs []error
	for _, id := range ids {
		if err := a.resendItem(ctx, id); err != nil {
			a.log.Error("resend item", "id", id, "err", err)
			errs = append(errs, fmt.Errorf("#%d: %w", id, err))
			continue
		}
		done = append(done, id)
	}
	return done, errors.Join(errs...)
}

func (a *Agent) resendBoard(ctx context.Context) (done []int, left []store.Item, err error) {
	done, err = a.resend(ctx, oldestCards(a.openItems()))
	left = slices.DeleteFunc(a.openItems(), func(it store.Item) bool { return slices.Contains(done, it.ID) })
	return done, left, err
}

func oldestCards(open []store.Item) []int {
	open = slices.DeleteFunc(open, func(it store.Item) bool { return !it.Actionable() })
	slices.SortStableFunc(open, func(a, b store.Item) int {
		switch {
		case SnowflakeLess(a.MessageID, b.MessageID):
			return -1
		case SnowflakeLess(b.MessageID, a.MessageID):
			return 1
		}
		return 0
	})
	ids := itemIDs(open[:min(len(open), maxResend)])
	slices.Sort(ids)
	return ids
}

func (a *Agent) showBoard(ctx context.Context, m Msg) error {
	done, left, _ := a.resendBoard(ctx)
	return a.answerInDM(ctx, m, boardNotice(len(done), left))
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
		b.WriteString("出し直していない項目:\n" + boardSummary(left))
	}
	if slices.ContainsFunc(left, store.Item.Actionable) {
		b.WriteString("もう一度 `!board` と送ると、続きを出し直します。\n")
	}
	return b.String()
}

func (a *Agent) resendFromAgent(ctx context.Context, ids []int) (string, error) {
	if place, routine := a.talking.now(); place != inDM && routine == "" {
		return "", errors.New("項目を出し直せるのは、オーナーとの DM の会話中と、ルーティンの実行中だけです")
	}
	var done []int
	var left []store.Item
	var err error
	if len(ids) == 0 {
		done, left, err = a.resendBoard(ctx)
	} else {
		slices.Sort(ids)
		if ids = slices.Compact(ids); len(ids) > maxResend {
			return "", fmt.Errorf("一度に出し直せるのは %d 件までです（%d 件ありました）", maxResend, len(ids))
		}
		done, err = a.resend(ctx, ids)
	}
	var b strings.Builder
	if len(done) > 0 {
		fmt.Fprintf(&b, "%s を、ボタン付きで DM に出し直しました。返事に項目を書き直さないでください。ルーティンでほかに知らせることがなければ、%s とだけ返してください。\n", numbers(done), noReport)
	}
	if err != nil {
		return "", fmt.Errorf("%s出し直せなかった項目があります。\n%w", b.String(), err)
	}
	left = slices.DeleteFunc(left, func(it store.Item) bool { return !it.Actionable() })
	if len(left) > 0 {
		fmt.Fprintf(&b, "残りは %s。もう一度打つと、続きを出し直します。\n", numbers(itemIDs(left)))
	}
	if b.Len() == 0 {
		return "出し直せる項目はありません。", nil
	}
	return strings.TrimSpace(b.String()), nil
}

func itemIDs(items []store.Item) []int {
	ids := make([]int, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

func numbers(ids []int) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = fmt.Sprintf("#%d", id)
	}
	return strings.Join(out, "、")
}
