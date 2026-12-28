package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

type Event struct { //nolint:structsize // 保存する JSON の形と揃えている
	ID           string    `json:"id"`
	ChannelID    string    `json:"channel_id"`
	ChannelName  string    `json:"channel_name"`
	ParentName   string    `json:"parent_name,omitempty"`
	AuthorID     string    `json:"author_id"`
	AuthorName   string    `json:"author_name"`
	Content      string    `json:"content"`
	Link         string    `json:"link"`
	Timestamp    time.Time `json:"timestamp"`
	EnqueuedAt   time.Time `json:"enqueued_at,omitzero"`
	Attempts     int       `json:"attempts,omitempty"`
	Blamed       int       `json:"blamed,omitempty"`
	RetryAt      time.Time `json:"retry_at,omitzero"`
	OthersPassed bool      `json:"others_passed,omitempty"`
	Asked        bool      `json:"asked,omitempty"`
	Guest        bool      `json:"guest,omitempty"`
}

type Kind string

const (
	KindTask   Kind = "task"
	KindDecide Kind = "decide"
	KindInfo   Kind = "info"
)

var Kinds = []Kind{KindTask, KindDecide, KindInfo}

type Status string

const (
	StatusOpen     Status = "open"
	StatusRunning  Status = "running"
	StatusDone     Status = "done"
	StatusRejected Status = "rejected"
	StatusFailed   Status = "failed"
)

type Item struct {
	ID           int       `json:"id"`
	Kind         Kind      `json:"kind"`
	Title        string    `json:"title"`
	Detail       string    `json:"detail"`
	Action       string    `json:"action,omitempty"`
	Links        []string  `json:"links,omitempty"`
	Status       Status    `json:"status"`
	MessageID    string    `json:"message_id,omitempty"`
	OldMessageID string    `json:"old_message_id,omitempty"`
	Result       string    `json:"result,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	SyncedAt     time.Time `json:"synced_at,omitzero"`
}

func (i Item) Closed() bool {
	return i.Status == StatusDone || i.Status == StatusRejected
}

func (i Item) Actionable() bool {
	return i.Status == StatusOpen || i.Status == StatusFailed
}

type Option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type Question struct { //nolint:structsize // 保存する JSON の形と揃えている
	ID          int       `json:"id"`
	MessageID   string    `json:"message_id,omitempty"`
	Text        string    `json:"text"`
	Options     []Option  `json:"options"`
	Recommended bool      `json:"recommended,omitempty"`
	Routine     string    `json:"routine,omitempty"`
	Then        string    `json:"then,omitempty"`
	ChannelID   string    `json:"channel_id,omitempty"`
	RequestID   string    `json:"request_id,omitempty"`
	Member      string    `json:"member,omitempty"`
	MemberName  string    `json:"member_name,omitempty"`
	Guest       bool      `json:"guest,omitempty"`
	ByOwner     bool      `json:"by_owner,omitempty"`
	AskedAt     time.Time `json:"asked_at"`
	Chosen      *int      `json:"chosen,omitempty"`
	Reply       string    `json:"reply,omitempty"`
	AnsweredAt  time.Time `json:"answered_at,omitzero"`
	WithdrawnAt time.Time `json:"withdrawn_at,omitzero"`
	Expired     bool      `json:"expired,omitempty"`
	Delivered   bool      `json:"delivered,omitempty"`
	Synced      bool      `json:"synced,omitempty"`
	Deleted     bool      `json:"deleted,omitempty"`
}

func (q Question) Closed() bool {
	return q.Answered() || q.Withdrawn() || q.Expired
}

func (q Question) Answered() bool {
	return !q.AnsweredAt.IsZero()
}

func (q Question) Withdrawn() bool {
	return !q.WithdrawnAt.IsZero()
}

func (q Question) Done() bool {
	return q.Closed() && (q.Delivered || !q.Answered())
}

func (q Question) UpdatedAt() time.Time {
	switch {
	case q.Answered():
		return q.AnsweredAt
	case q.Withdrawn():
		return q.WithdrawnAt
	}
	return q.AskedAt
}

func (q Question) finished() bool {
	return q.Done() && (q.Deleted || q.MessageID == "")
}

type Outage struct {
	Since     time.Time `json:"since"`
	Last      time.Time `json:"last"`
	Failures  int       `json:"failures"`
	Reflector bool      `json:"reflector,omitempty"`
	Notified  bool      `json:"notified,omitempty"`
	Until     time.Time `json:"until,omitzero"`
}

type Gap struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
}

type ErrorMark struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Status string    `json:"status"`
}

type State struct { //nolint:structsize // 保存する JSON の形と揃えている
	Inbox       []Event              `json:"inbox"`
	Skipped     []string             `json:"skipped,omitempty"`
	Outage      *Outage              `json:"outage,omitempty"`
	Items       []Item               `json:"items"`
	NextItemID  int                  `json:"next_item_id"`
	Questions   []Question           `json:"questions,omitempty"`
	Cursors     map[string]string    `json:"cursors"`
	DMChannel   string               `json:"dm_channel,omitempty"`
	DMCursor    string               `json:"dm_cursor,omitempty"`
	Taken       []string             `json:"taken,omitempty"`
	Sessions    map[string]string    `json:"sessions"`
	Handoffs    map[string]string    `json:"handoffs,omitempty"`
	Failures    map[string]int       `json:"failures,omitempty"`
	Lost        map[string]bool      `json:"lost,omitempty"`
	RoutineLast map[string]time.Time `json:"routine_last"`
	RoutineSkip []string             `json:"routine_skip,omitempty"`
	AliveAt     time.Time            `json:"alive_at,omitzero"`
	Gaps        []Gap                `json:"gaps,omitempty"`
	OwedGaps    map[string][]Gap     `json:"owed_gaps,omitempty"`

	AgentModel     string `json:"agent_model,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`

	MemberChanges map[string]bool `json:"member_changes,omitempty"`
	ErrorMarks    []ErrorMark     `json:"error_marks,omitempty"`
}

func (s *State) Item(id int) *Item {
	for i := range s.Items {
		if s.Items[i].ID == id {
			return &s.Items[i]
		}
	}
	return nil
}

func (s *State) AddItem(it Item, now time.Time) *Item {
	s.NextItemID++
	it.ID = s.NextItemID
	it.Status = StatusOpen
	it.CreatedAt = now
	it.UpdatedAt = now
	s.Items = append(s.Items, it)
	return &s.Items[len(s.Items)-1]
}

func (s *State) DropFinishedQuestions(keepRoutineSince time.Time) {
	s.Questions = slices.DeleteFunc(s.Questions, func(q Question) bool {
		return q.finished() && (q.Routine == "" || !q.UpdatedAt().After(keepRoutineSince))
	})
}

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

const FileName = "state.json"

var ErrUnreadable = errors.New("parse state")

func (s *State) clone() State {
	c := *s
	c.Inbox = slices.Clone(c.Inbox)
	c.Skipped = slices.Clone(c.Skipped)
	if c.Outage != nil {
		c.Outage = new(*c.Outage)
	}
	c.Items = slices.Clone(c.Items)
	for i := range c.Items {
		c.Items[i].Links = slices.Clone(c.Items[i].Links)
	}
	c.Questions = slices.Clone(c.Questions)
	for i := range c.Questions {
		q := &c.Questions[i]
		q.Options = slices.Clone(q.Options)
		if q.Chosen != nil {
			q.Chosen = new(*q.Chosen)
		}
	}
	c.Cursors = maps.Clone(c.Cursors)
	c.Taken = slices.Clone(c.Taken)
	c.Sessions = maps.Clone(c.Sessions)
	c.Handoffs = maps.Clone(c.Handoffs)
	c.Failures = maps.Clone(c.Failures)
	c.Lost = maps.Clone(c.Lost)
	c.RoutineLast = maps.Clone(c.RoutineLast)
	c.MemberChanges = maps.Clone(c.MemberChanges)
	c.ErrorMarks = slices.Clone(c.ErrorMarks)
	c.RoutineSkip = slices.Clone(c.RoutineSkip)
	c.Gaps = slices.Clone(c.Gaps)
	c.OwedGaps = maps.Clone(c.OwedGaps)
	for key, gaps := range c.OwedGaps {
		c.OwedGaps[key] = slices.Clone(gaps)
	}
	return c
}

type Store struct {
	mu      sync.Mutex
	path    string
	st      State
	unsaved bool
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	s := &Store{path: filepath.Join(dir, FileName)}
	b, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("read state: %w", err)
	default:
		if err := json.Unmarshal(b, &s.st); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUnreadable, err)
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
	if s.st.Failures == nil {
		s.st.Failures = map[string]int{}
	}
	if s.st.Lost == nil {
		s.st.Lost = map[string]bool{}
	}
	return s, nil
}

func (s *Store) View(fn func(State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.st.clone())
}

func (s *Store) Update(fn func(*State) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn(&s.st) {
		s.unsaved = true
	}
	if !s.unsaved {
		return nil
	}
	if err := s.save(); err != nil {
		return err
	}
	s.unsaved = false
	return nil
}

func (s *Store) Flush() error {
	return s.Update(func(*State) bool { return false })
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := writeSynced(tmp, b); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace state: %w", err)
	}
	return nil
}

func writeSynced(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = syscall.Fsync(int(f.Fd()))
	}
	return errors.Join(err, f.Close())
}

const (
	MaxTitle  = 200
	MaxDetail = 2000
	MaxAction = 1000
)
