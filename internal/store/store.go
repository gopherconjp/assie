// Package store はボード・未処理の通知・カーソルを JSON ファイルに保つ。
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Event は Discord から取り込んだ、まだ消化していない発言。
type Event struct {
	ID          string    `json:"id"`
	ChannelID   string    `json:"channel_id"`
	ChannelName string    `json:"channel_name"`
	ParentName  string    `json:"parent_name,omitempty"`
	AuthorID    string    `json:"author_id"`
	AuthorName  string    `json:"author_name"`
	Content     string    `json:"content"`
	Link        string    `json:"link"`
	Timestamp   time.Time `json:"timestamp"`
	// EnqueuedAt は取り込んだ時刻。消化の間合い（静けさ・最大待ち）はこれで測る。
	EnqueuedAt time.Time `json:"enqueued_at,omitzero"`
	Attempts   int       `json:"attempts,omitempty"`
}

// Kind はボード項目の種類。
type Kind string

const (
	// KindTask は承認されたら本体が実行する作業（Issue の作成・更新など）。
	KindTask Kind = "task"
	// KindDecide は人間が決めること。
	KindDecide Kind = "decide"
	// KindInfo は読むだけのお知らせ。
	KindInfo Kind = "info"
)

// Status はボード項目の状態。
type Status string

// ボード項目の状態の一覧。
const (
	StatusOpen     Status = "open"
	StatusRunning  Status = "running"
	StatusDone     Status = "done"
	StatusRejected Status = "rejected"
	StatusFailed   Status = "failed"
)

// Item はボードの1項目。Discord の DM の1メッセージに対応する。
type Item struct {
	ID        int       `json:"id"`
	Kind      Kind      `json:"kind"`
	Title     string    `json:"title"`
	Detail    string    `json:"detail"`
	Action    string    `json:"action,omitempty"`
	Links     []string  `json:"links,omitempty"`
	Status    Status    `json:"status"`
	MessageID string    `json:"message_id,omitempty"`
	Result    string    `json:"result,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// SyncedAt は DM のメッセージに出した版の UpdatedAt。UpdatedAt より古ければ書き直す。
	SyncedAt time.Time `json:"synced_at,omitzero"`
}

// Closed は人間か本体が片づけた項目かを返す。
func (i Item) Closed() bool {
	return i.Status == StatusDone || i.Status == StatusRejected
}

// State は永続化する状態のすべて。
type State struct {
	Inbox      []Event           `json:"inbox"`
	Items      []Item            `json:"items"`
	NextItemID int               `json:"next_item_id"`
	Cursors    map[string]string `json:"cursors"`
	// Sessions は会話の場所（DM は ""、チャンネルはその ID）ごとの claude の session ID。
	Sessions map[string]string `json:"sessions"`
	// Handoffs は会話を新しくしたときの引き継ぎ。次の会話の始めに渡して消す。
	Handoffs    map[string]string    `json:"handoffs,omitempty"`
	RoutineLast map[string]time.Time `json:"routine_last"`
}

// Item は id の項目へのポインタを返す。無ければ nil。
func (s *State) Item(id int) *Item {
	for i := range s.Items {
		if s.Items[i].ID == id {
			return &s.Items[i]
		}
	}
	return nil
}

// AddItem は新しい項目を採番して足す。
func (s *State) AddItem(it Item, now time.Time) *Item {
	s.NextItemID++
	it.ID = s.NextItemID
	it.Status = StatusOpen
	it.CreatedAt = now
	it.UpdatedAt = now
	s.Items = append(s.Items, it)
	return &s.Items[len(s.Items)-1]
}

// Prune は閉じてから keep より古い項目を消す。
func (s *State) Prune(now time.Time, keep time.Duration) {
	kept := s.Items[:0]
	for _, it := range s.Items {
		if it.Closed() && now.Sub(it.UpdatedAt) > keep {
			continue
		}
		kept = append(kept, it)
	}
	s.Items = kept
}

// Store は State をファイルに保ち、排他して読み書きする。
type Store struct {
	mu   sync.Mutex
	path string
	st   State
}

// Open は dir/state.json を読む。無ければ空の状態で始める。
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	s := &Store{path: filepath.Join(dir, "state.json")}
	b, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("read state: %w", err)
	default:
		if err := json.Unmarshal(b, &s.st); err != nil {
			return nil, fmt.Errorf("parse state: %w", err)
		}
	}
	if s.st.Cursors == nil {
		s.st.Cursors = map[string]string{}
	}
	if s.st.RoutineLast == nil {
		s.st.RoutineLast = map[string]time.Time{}
	}
	if s.st.Sessions == nil {
		s.st.Sessions = map[string]string{}
	}
	if s.st.Handoffs == nil {
		s.st.Handoffs = map[string]string{}
	}
	return s, nil
}

// View は状態の写しを渡して読む。
func (s *Store) View(fn func(State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.st)
}

// ErrNoChange を fn が返すと、Update は書き出さずに nil を返す。
var ErrNoChange = errors.New("no change")

// Update は状態を書き換え、fn が成功したらファイルへ書き出す。
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(&s.st); err != nil {
		if errors.Is(err, ErrNoChange) {
			return nil
		}
		return err
	}
	return s.save()
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	// 途中で落ちても壊れた state.json を残さないよう、別名に書いてから置き換える。
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace state: %w", err)
	}
	return nil
}
