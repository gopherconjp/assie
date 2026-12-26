package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/store"
)

const maxResend = 10

func (a *Assistant) resendItem(ctx context.Context, id int) error {
	a.cards.syncing.Lock()
	defer a.cards.syncing.Unlock()
	it := a.item(id)
	if !it.Actionable() {
		return errors.New("開いている項目か失敗した項目の番号ではありません")
	}
	if unposted := it.MessageID == ""; unposted || it.OldMessageID != "" {
		var err error
		if it, err = a.syncItem(ctx, it); err != nil || unposted {
			return err
		}
		if it.OldMessageID != "" {
			return errors.New("前に出し直したときの古いメッセージを、まだ消せていません")
		}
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

func (a *Assistant) Superseded(id int, messageID string) bool {
	it := a.item(id)
	return !it.SyncedAt.IsZero() && store.CompareMessageIDs(messageID, it.MessageID) < 0
}

func (a *Assistant) resend(ctx context.Context, ids []int) ([]int, error) {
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

func (a *Assistant) resendBoard(ctx context.Context) (done []int, left []store.Item, err error) {
	a.cards.resending.Lock()
	defer a.cards.resending.Unlock()
	done, err = a.resend(ctx, oldestCards(a.openItems()))
	left = slices.DeleteFunc(a.openItems(), func(it store.Item) bool { return slices.Contains(done, it.ID) })
	return done, left, err
}

func oldestCards(open []store.Item) []int {
	open = slices.DeleteFunc(open, func(it store.Item) bool { return !it.Actionable() })
	slices.SortStableFunc(open, func(a, b store.Item) int { return store.CompareMessageIDs(a.MessageID, b.MessageID) })
	ids := itemIDs(open[:min(len(open), maxResend)])
	slices.Sort(ids)
	return ids
}

func (a *Assistant) showBoard(ctx context.Context, m Msg) error {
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
		b.WriteString("今回出し直していない項目:\n" + boardSummary(left))
	}
	if slices.ContainsFunc(left, store.Item.Actionable) {
		b.WriteString("もう一度 `!board` と送ると、古いメッセージの項目から出し直します。\n")
	}
	return b.String()
}

func (a *Assistant) resendFromAgent(ctx context.Context, t *turn, args ResendArgs) (string, error) {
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
		done, left, err = a.resendBoard(ctx)
	} else {
		slices.Sort(args.ItemIDs)
		ids := slices.Compact(args.ItemIDs)
		if len(ids) > maxResend {
			return "", fmt.Errorf("一度に出し直せるのは %d 件までです（%d 件ありました）", maxResend, len(ids))
		}
		done, err = a.resend(ctx, ids)
	}
	var b strings.Builder
	if len(done) > 0 {
		fmt.Fprintf(&b, "%s を、ボタン付きで DM に出し直しました。返事に項目を書き直さないでください。ルーティンでほかに知らせることがなければ、%s とだけ返してください。\n", numbers(done), prompt.NoReport)
	}
	left = slices.DeleteFunc(left, func(it store.Item) bool { return !it.Actionable() })
	if len(left) > 0 {
		fmt.Fprintf(&b, "残りは %s。要るなら、番号を渡して（一度に %d 件まで）出し直してください。\n", numbers(itemIDs(left)), maxResend)
	}
	if err != nil {
		return "", fmt.Errorf("%s出し直せなかった項目があります。\n%w", b.String(), err)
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
