package board

import (
	"context"
	"fmt"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func (b *Board) Sync(ctx context.Context) {
	b.Syncing.Lock()
	defer b.Syncing.Unlock()
	var todo []store.Item
	b.Store.View(func(s store.State) {
		for _, it := range s.Items {
			if (it.MessageID == "" && !it.Closed()) || (it.MessageID != "" && !it.SyncedAt.Equal(it.UpdatedAt)) || it.OldMessageID != "" {
				todo = append(todo, it)
			}
		}
	})
	for _, it := range todo {
		if _, err := b.syncItem(ctx, it); err != nil {
			b.Log.Error("sync item message", "id", it.ID, "err", err)
		}
	}
}

func (b *Board) syncItem(ctx context.Context, it store.Item) (store.Item, error) {
	var err error
	if it.OldMessageID != "" {
		if it, err = b.saveMessage(it.ID, func(*store.Item) {}); err != nil {
			return it, err
		}
	}
	msgID := it.MessageID
	if msgID == "" {
		msgID, err = b.Chat.PostItem(ctx, it)
	} else if !it.SyncedAt.Equal(it.UpdatedAt) {
		err = b.Chat.UpdateItem(ctx, it)
	}
	if err != nil {
		return it, err
	}
	it, err = b.saveMessage(it.ID, func(p *store.Item) { p.MessageID, p.SyncedAt = msgID, it.UpdatedAt })
	if err != nil || it.OldMessageID == "" {
		return it, err
	}
	if err := b.Chat.DeleteMessage(ctx, talk.OwnerDM, it.OldMessageID); err != nil {
		b.Log.Error("delete old item message", "id", it.ID, "err", err)
		return it, nil
	}
	return b.saveMessage(it.ID, func(p *store.Item) { p.OldMessageID = "" })
}

func (b *Board) saveMessage(id int, fn func(*store.Item)) (store.Item, error) {
	it, _, err := b.editItem(id, func(p *store.Item) bool { fn(p); return true })
	if err != nil {
		return it, fmt.Errorf("save message id: %w", err)
	}
	return it, nil
}
