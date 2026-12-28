package board

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gopherconjp/assie/internal/app/store"
)

const MaxResend = 10

func (b *Board) resendItem(ctx context.Context, id int) error {
	b.Syncing.Lock()
	defer b.Syncing.Unlock()
	it := b.item(id)
	if !it.Actionable() {
		return errors.New("開いている項目か失敗した項目の番号ではありません")
	}
	if unposted := it.MessageID == ""; unposted || it.OldMessageID != "" {
		var err error
		if it, err = b.syncItem(ctx, it); err != nil || unposted {
			return err
		}
		if it.OldMessageID != "" {
			return errors.New("前に出し直したときの古いメッセージを、まだ消せていません")
		}
	}
	messageID, err := b.Chat.PostPlaceholder(ctx, it)
	if err != nil {
		return err
	}
	it, err = b.saveMessage(id, func(p *store.Item) {
		p.OldMessageID, p.MessageID, p.SyncedAt = p.MessageID, messageID, time.Time{}
	})
	if err != nil {
		return err
	}
	_, err = b.syncItem(ctx, it)
	return err
}

func (b *Board) Superseded(id int, messageID string) bool {
	it := b.item(id)
	return !it.SyncedAt.IsZero() && store.CompareMessageIDs(messageID, it.MessageID) < 0
}

func (b *Board) Resend(ctx context.Context, ids []int) ([]int, error) {
	var done []int
	var errs []error
	for _, id := range ids {
		if err := b.resendItem(ctx, id); err != nil {
			b.Log.Error("resend item", "id", id, "err", err)
			errs = append(errs, fmt.Errorf("#%d: %w", id, err))
			continue
		}
		done = append(done, id)
	}
	return done, errors.Join(errs...)
}

func (b *Board) ResendAll(ctx context.Context) (done []int, left []store.Item, err error) {
	b.resending.Lock()
	defer b.resending.Unlock()
	done, err = b.Resend(ctx, oldestCards(b.OpenItems()))
	left = slices.DeleteFunc(b.OpenItems(), func(it store.Item) bool { return slices.Contains(done, it.ID) })
	return done, left, err
}

func oldestCards(open []store.Item) []int {
	open = slices.DeleteFunc(open, func(it store.Item) bool { return !it.Actionable() })
	slices.SortStableFunc(open, func(a, b store.Item) int { return store.CompareMessageIDs(a.MessageID, b.MessageID) })
	ids := IDs(open[:min(len(open), MaxResend)])
	slices.Sort(ids)
	return ids
}

func IDs(items []store.Item) []int {
	ids := make([]int, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}
