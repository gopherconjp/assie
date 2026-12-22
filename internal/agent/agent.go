// Package agent は通知の消化・ボード・会話・ルーティンを動かす本体。
// Discord とのやりとりは Chat、モデルの呼び出しは claude.Runner に任せる。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/schedule"
	"github.com/gopherconjp/discord-agent/internal/store"
)

// Chat はオーナーとのやりとりの出口。
type Chat interface {
	// PostItem はボード項目を DM に出し、そのメッセージ ID を返す。
	PostItem(ctx context.Context, it store.Item) (string, error)
	// UpdateItem は出した項目のメッセージを今の状態に書き直す。
	UpdateItem(ctx context.Context, it store.Item) error
	// Send は channelID（空ならオーナーとの DM）へ送る。replyTo が空でなければ、そのメッセージへの返信にする。
	Send(ctx context.Context, channelID, replyTo, text string) error
	// Ack は channelID（空なら DM）の messageID に、受け取ったことをリアクションで示す。
	Ack(ctx context.Context, channelID, messageID string) error
}

// Action はボードのボタン。
type Action string

// ボードのボタンの種類。
const (
	// ActionApprove は「する」。task なら本体が実行する。
	ActionApprove Action = "approve"
	// ActionReject は「しない」。理由は知見メモに残る。
	ActionReject Action = "reject"
	// ActionAck は「既読」。
	ActionAck Action = "ack"
	// ActionDismiss は「不要」。同じ種類を上げない材料になる。
	ActionDismiss Action = "dismiss"
)

const (
	// maxBatch は1回の消化で読む発言の数。
	maxBatch = 50
	// maxAttempts 回続けて読めなかった発言は、オーナーに知らせて `!skip` を待つ。
	maxAttempts = 5
	// keepClosed は閉じた項目をボードの材料として残す期間。
	keepClosed = 7 * 24 * time.Hour
	// recentClosed は内省役に見せる、最近閉じた項目の期間。
	recentClosed = 3 * 24 * time.Hour
	// maxMaterial は材料コマンド1つの出力の上限（文字）。
	maxMaterial = 20000
	// reflectTimeout は1回の消化（読み手・材料・内省役）の上限。外すと、止まった claude 1つで消化が止まり続ける。
	reflectTimeout = 10 * time.Minute
)

// Agent は本体。
type Agent struct {
	cfg  *config.Config
	st   *store.Store
	llm  claude.Runner
	chat Chat
	log  *slog.Logger
	now  func() time.Time

	notesPath      string
	principlesPath string
	notesMu        sync.Mutex
	// jobs は本体（会話・承認後の実行）の作業列。Run の worker が1つずつ動かし、ルーティンもそこで動く。
	// 外すと、同じ作業ディレクトリと会話を2つの claude が同時に触る。
	jobs chan func(context.Context)
	// convMu と conv は、作業列で順番を待っている依頼を会話の場所ごとに持つ。待つ間に届いた依頼は1回にまとめて返す。
	convMu sync.Mutex
	conv   map[string][]Msg
	// self は discord-agent 自身の実行ファイル。本体に Discord を読ませる fetch と、権限の確認の MCP に使う。
	self string
	// syncMu は DM のメッセージを項目に合わせる処理を1つずつにする。外すと、同じ項目を2回出す。
	syncMu sync.Mutex

	pendMu sync.Mutex
	// force は `!reflect` で、間合いを待たずに消化させる。
	force bool
	// retryAt は消化に失敗したあと、次に試す時刻。
	retryAt time.Time
}

// New は Agent を作る。
func New(cfg *config.Config, st *store.Store, llm claude.Runner, chat Chat, log *slog.Logger) *Agent {
	a := &Agent{
		cfg:            cfg,
		st:             st,
		llm:            llm,
		chat:           chat,
		log:            log,
		now:            time.Now,
		notesPath:      filepath.Join(cfg.StateDir, "notes.md"),
		principlesPath: filepath.Join(cfg.StateDir, "principles.md"),
		jobs:           make(chan func(context.Context), 100),
		conv:           map[string][]Msg{},
	}
	if self, err := os.Executable(); err == nil {
		a.self = self
	}
	a.recoverRunning()
	return a
}

// submit は本体の作業列に job を積む。停止中なら積まずに false を返す。
func (a *Agent) submit(ctx context.Context, job func(context.Context)) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case a.jobs <- job:
		return true
	case <-ctx.Done():
		return false
	}
}

// work は作業列とルーティンを1つずつ動かす。動いている作業は ctx が終わっても最後まで動かす
// （途中で止めると、外へ手を動かしかけたまま失敗になり、やり直しで二重に実行してしまう）。
func (a *Agent) work(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	jctx := context.WithoutCancel(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.jobs:
			job(jctx)
		case <-tick.C:
			a.runRoutines(jctx)
		}
	}
}

// Cursor は channelID で最後に取り込んだメッセージ ID を返す。
func (a *Agent) Cursor(channelID string) string {
	var c string
	a.st.View(func(s store.State) { c = s.Cursors[channelID] })
	return c
}

// LastSeen はすべてのチャンネルで最後に取り込んだ発言の ID を返す。まだ何も取り込んでいなければ空。
func (a *Agent) LastSeen() string {
	var last string
	a.st.View(func(s store.State) {
		for _, c := range s.Cursors {
			if SnowflakeLess(last, c) {
				last = c
			}
		}
	})
	return last
}

// SetCursor は取り込まずにカーソルだけ進める。
func (a *Agent) SetCursor(channelID, messageID string) error {
	return a.st.Update(func(s *store.State) error {
		if !SnowflakeLess(s.Cursors[channelID], messageID) {
			return store.ErrNoChange
		}
		s.Cursors[channelID] = messageID
		return nil
	})
}

// Enqueue は発言のカーソルを進め、本文のある発言を未処理の通知に積む。カーソル以前の発言（取り込み済み・再送）は無視する。
// 発言はチャンネルごとに古い順に届く前提（discordbot は SyncEvents と取り込みの列で順に処理する）。
func (a *Agent) Enqueue(evs ...store.Event) error {
	now := a.now()
	return a.st.Update(func(s *store.State) error {
		changed := false
		for _, ev := range evs {
			if !SnowflakeLess(s.Cursors[ev.ChannelID], ev.ID) {
				continue
			}
			s.Cursors[ev.ChannelID] = ev.ID
			changed = true
			if strings.TrimSpace(ev.Content) != "" {
				ev.EnqueuedAt = now
				s.Inbox = append(s.Inbox, ev)
			}
		}
		if !changed {
			return store.ErrNoChange
		}
		return nil
	})
}

// RequestReflect は次の見回りで、間合いを待たずに消化させる。
func (a *Agent) RequestReflect() {
	a.pendMu.Lock()
	a.force = true
	a.pendMu.Unlock()
}

// shouldReflect は未処理の通知があり、`!reflect` されたか、最後の通知から静まったか、最初の通知から待ちすぎたかを返す。
// 失敗のあとは retryAt まで待つ。
func (a *Agent) shouldReflect() bool {
	var first, last time.Time
	n := 0
	a.st.View(func(s store.State) {
		if n = len(s.Inbox); n > 0 {
			first, last = s.Inbox[0].EnqueuedAt, s.Inbox[n-1].EnqueuedAt
		}
	})
	a.pendMu.Lock()
	defer a.pendMu.Unlock()
	force := a.force
	a.force = false
	now := a.now()
	switch {
	case n == 0:
		return false
	case force:
		return true
	case now.Before(a.retryAt):
		return false
	}
	return now.Sub(last) >= a.cfg.Reflect.Quiet || now.Sub(first) >= a.cfg.Reflect.MaxWait
}

// Run は通知の消化と本体の作業列を ctx が終わるまで回し、動いている作業が終わるのを待って戻る。
// 消化は本体と別に回す。外すと、本体が動く間（最長 timeout）通知の消化が止まる。
func (a *Agent) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { a.work(ctx) })
	defer wg.Wait()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// 1 分おきに、反応のない項目を閉じ、DM に出せなかった・書き直せなかった項目をやり直す。
			if n%30 == 0 {
				a.expireOpen()
				a.syncItems(ctx)
			}
			if !a.shouldReflect() {
				continue
			}
			rctx, cancel := context.WithTimeout(ctx, reflectTimeout)
			err := a.Reflect(rctx)
			cancel()
			if err != nil {
				a.log.Error("reflect", "err", err)
				a.pendMu.Lock()
				a.retryAt = a.now().Add(a.cfg.Reflect.MaxWait)
				a.pendMu.Unlock()
			}
		}
	}
}

// expireOpen は、反応がないまま board.expire_after たった項目を「反応なし」で閉じ、知見メモに残す。
// 外すと、上げても答えのない項目がボードに残り続け、内省役も「上げなくてよい種類」を学べない。
func (a *Agent) expireOpen() {
	now := a.now()
	var expired []store.Item
	err := a.st.Update(func(s *store.State) error {
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusOpen && now.Sub(it.CreatedAt) >= a.cfg.Board.ExpireAfter {
				it.Status, it.Result, it.UpdatedAt = store.StatusRejected, "反応なし", now
				expired = append(expired, *it)
			}
		}
		if len(expired) == 0 {
			return store.ErrNoChange
		}
		return nil
	})
	if err != nil {
		a.log.Error("expire items", "err", err)
		return
	}
	for _, it := range expired {
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ 反応なし", it.Kind, it.Title)); err != nil {
			a.log.Error("note", "err", err)
		}
	}
}

// recoverRunning は、実行中に止まった項目を失敗にして「もう一度」を押せるようにする。DM は Run の syncItems が書き直す。
// ボタンを受け付ける前（New）に行う。外すと、起動直後に押された実行を、動いているのに失敗にしてしまう。
func (a *Agent) recoverRunning() {
	err := a.st.Update(func(s *store.State) error {
		changed := false
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusRunning {
				it.Status = store.StatusFailed
				it.Result = "実行の途中で止まりました"
				it.UpdatedAt = a.now()
				changed = true
			}
		}
		if !changed {
			return store.ErrNoChange
		}
		return nil
	})
	if err != nil {
		a.log.Error("recover running items", "err", err)
	}
}

func (a *Agent) principles() string {
	if b, err := os.ReadFile(a.principlesPath); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return string(b)
	}
	return defaultPrinciples
}

// notes は読み手と内省役に渡す知見メモ。判定の記録は増え続けるので、長ければ頭（知見）と末尾（最近の判定）だけ渡す。
func (a *Agent) notes() string {
	a.notesMu.Lock()
	b, err := os.ReadFile(a.notesPath)
	a.notesMu.Unlock()
	if err != nil {
		return ""
	}
	const head, tail = 4000, 8000
	r := []rune(string(b))
	if len(r) <= head+tail {
		return string(r)
	}
	return string(r[:head]) + "\n…（中略）…\n" + string(r[len(r)-tail:])
}

// AppendNote は判定の記録を知見メモの末尾の「判定の記録」に足す。
func (a *Agent) AppendNote(line string) error {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	f, err := os.OpenFile(a.notesPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open notes: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat notes: %w", err)
	}
	if info.Size() == 0 {
		if _, err := f.WriteString("# 知見\n\n# 判定の記録\n\n"); err != nil {
			return fmt.Errorf("write notes: %w", err)
		}
	}
	_, err = fmt.Fprintf(f, "- %s %s\n", a.now().Format("01/02"), oneLine(line))
	if err != nil {
		return fmt.Errorf("write notes: %w", err)
	}
	return nil
}

func (a *Agent) purpose() string {
	if strings.TrimSpace(a.cfg.Purpose) != "" {
		return a.cfg.Purpose
	}
	return defaultPurpose
}

// boardFor は内省役・読み手に見せる項目（開いているものと最近閉じたもの）を返す。
func boardFor(s store.State, now time.Time, withClosed bool) []store.Item {
	var out []store.Item
	for _, it := range s.Items {
		if !it.Closed() || (withClosed && now.Sub(it.UpdatedAt) <= recentClosed) {
			out = append(out, it)
		}
	}
	return out
}

// Reflect は未処理の通知を読み手と内省役に通し、ボードへ反映する。
func (a *Agent) Reflect(ctx context.Context) error {
	var batch []store.Event
	var open, recent []store.Item
	now := a.now()
	a.st.View(func(s store.State) {
		n := maxBatch
		if len(s.Inbox) > 0 && s.Inbox[0].Attempts > 0 {
			n = 1
		}
		batch = slices.Clone(s.Inbox[:min(len(s.Inbox), n)])
		open = boardFor(s, now, false)
		recent = boardFor(s, now, true)
	})
	if len(batch) == 0 {
		return nil
	}
	notes := a.notes()

	read, err := a.read(ctx, notes, open, batch)
	if err != nil {
		return a.failed(ctx, err, batch)
	}
	var sums []summarized
	for _, ev := range batch {
		if r, ok := read[ev.ID]; ok && r.Relevant {
			sums = append(sums, summarized{Event: ev, Summary: r.Summary, Suggestion: r.Suggestion})
		}
	}
	if len(sums) > 0 {
		ops, err := a.reflect(ctx, notes, recent, sums)
		if err != nil {
			return a.failed(ctx, err, batch)
		}
		a.apply(ctx, ops)
		a.syncItems(ctx)
	}
	return a.resolve(batch)
}

func (a *Agent) read(ctx context.Context, notes string, open []store.Item, batch []store.Event) (map[string]readEvent, error) {
	res, err := a.llm.Run(ctx, claude.Request{
		Model:   a.cfg.Claude.ReaderModel,
		System:  readerSystem,
		Prompt:  readerPrompt(a.purpose(), notes, open, batch),
		Schema:  readerSchema(),
		NoTools: true,
		Dir:     a.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reader: %w", err)
	}
	var out readerOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reader: decode: %w", err)
	}
	m := make(map[string]readEvent, len(out.Events))
	for _, e := range out.Events {
		m[e.ID] = e
	}
	return m, nil
}

func (a *Agent) reflect(ctx context.Context, notes string, board []store.Item, sums []summarized) ([]op, error) {
	res, err := a.llm.Run(ctx, claude.Request{
		Model:   a.cfg.Claude.ReflectorModel,
		System:  reflectorSystem,
		Prompt:  reflectorPrompt(a.purpose(), notes, board, a.materials(ctx), sums),
		Schema:  reflectorSchema(),
		NoTools: true,
		Dir:     a.cfg.StateDir,
	})
	if err != nil {
		return nil, fmt.Errorf("reflector: %w", err)
	}
	var out reflectorOutput
	if err := json.Unmarshal(res.Structured, &out); err != nil {
		return nil, fmt.Errorf("reflector: decode: %w", err)
	}
	return out.Ops, nil
}

// materials は設定の読み取り専用コマンドを動かし、内省役の材料にする。
func (a *Agent) materials(ctx context.Context) map[string]string {
	out := make(map[string]string, len(a.cfg.ContextCommands))
	for _, cc := range a.cfg.ContextCommands {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		cmd := exec.CommandContext(cctx, cc.Run[0], cc.Run[1:]...)
		cmd.Dir = a.cfg.Claude.Workdir
		cmd.WaitDelay = 5 * time.Second // 孫プロセスが出力をつかんでいても待ち続けない
		b, err := cmd.Output()
		cancel()
		text := string(b)
		if err != nil {
			text = "（取得に失敗: " + err.Error() + "）"
		}
		if r := []rune(text); len(r) > maxMaterial {
			text = string(r[:maxMaterial]) + "\n…（以下略）"
		}
		out[cc.Name] = text
	}
	return out
}

func (a *Agent) apply(ctx context.Context, ops []op) {
	for _, o := range ops {
		switch o.Op {
		case "add":
			a.addItem(o)
		case "update":
			a.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Closed() || it.Status == store.StatusRunning {
					return false
				}
				if o.Title != "" {
					it.Title = o.Title
				}
				if o.Detail != "" {
					it.Detail = o.Detail
				}
				it.Links = mergeLinks(it.Links, o.Links)
				return true
			})
		case "close":
			a.changeItem(ctx, o.ItemID, func(it *store.Item) bool {
				if it.Status != store.StatusOpen {
					return false
				}
				it.Status = store.StatusDone
				it.Result = "自動で閉じた: " + o.Reason
				return true
			})
		}
	}
}

func (a *Agent) addItem(o op) {
	kind := store.Kind(o.Kind)
	if kind != store.KindTask && kind != store.KindDecide && kind != store.KindInfo {
		kind = store.KindInfo
	}
	err := a.st.Update(func(s *store.State) error {
		s.AddItem(store.Item{Kind: kind, Title: o.Title, Detail: o.Detail, Action: o.Action, Links: mergeLinks(nil, o.Links)}, a.now())
		return nil
	})
	if err != nil {
		a.log.Error("add item", "err", err)
	}
}

// syncItems は DM のメッセージを項目の今の状態に合わせる。まだ出ていない開いた項目は出し、出した版より新しい項目は書き直す。
// うまくいかなかった項目は、次に呼ばれたときにもう一度試す。
func (a *Agent) syncItems(ctx context.Context) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	var todo []store.Item
	a.st.View(func(s store.State) {
		for _, it := range s.Items {
			if (it.MessageID == "" && !it.Closed()) || (it.MessageID != "" && it.SyncedAt.Before(it.UpdatedAt)) {
				todo = append(todo, it)
			}
		}
	})
	for _, it := range todo {
		msgID := it.MessageID
		var err error
		if msgID == "" {
			msgID, err = a.chat.PostItem(ctx, it)
		} else {
			err = a.chat.UpdateItem(ctx, it)
		}
		if err != nil {
			a.log.Error("sync item message", "id", it.ID, "err", err)
			continue
		}
		if err := a.st.Update(func(s *store.State) error {
			p := s.Item(it.ID)
			if p == nil {
				return store.ErrNoChange
			}
			p.MessageID, p.SyncedAt = msgID, it.UpdatedAt
			return nil
		}); err != nil {
			a.log.Error("save message id", "id", it.ID, "err", err)
		}
	}
}

// changeItem は id の項目を fn で書き換え、変わったら DM のメッセージも書き直す。
func (a *Agent) changeItem(ctx context.Context, id int, fn func(*store.Item) bool) (store.Item, bool) {
	var it store.Item
	changed := false
	err := a.st.Update(func(s *store.State) error {
		p := s.Item(id)
		if p == nil || !fn(p) {
			return store.ErrNoChange
		}
		p.UpdatedAt = a.now()
		it, changed = *p, true
		return nil
	})
	if err != nil {
		a.log.Error("update item", "id", id, "err", err)
		return store.Item{}, false
	}
	if !changed {
		return it, false
	}
	a.syncItems(ctx)
	return it, true
}

// failed は消化の失敗を、残っている中で一番古い発言1件に数える。数えた発言があるあいだは1件ずつ消化する。
// 発言のせいか障害のせいかは見分けられないので、自動では捨てない。maxAttempts 回続いたら一度だけ知らせ、
// 飛ばすかはオーナーが `!skip` で決める（障害なら、待てばそのまま進む）。
func (a *Agent) failed(ctx context.Context, err error, batch []store.Event) error {
	var stuck *store.Event
	uerr := a.st.Update(func(s *store.State) error {
		if len(s.Inbox) == 0 || s.Inbox[0].ID != batch[0].ID {
			return nil
		}
		s.Inbox[0].Attempts++
		if s.Inbox[0].Attempts == maxAttempts {
			e := s.Inbox[0]
			stuck = &e
		}
		return nil
	})
	if stuck != nil {
		msg := fmt.Sprintf("通知の消化が %d 回続けて失敗しています（%s）。止まっている発言: %s\nこの発言を飛ばすなら `!skip` と送ってください。", maxAttempts, oneLine(err.Error()), stuck.Link)
		if serr := a.chat.Send(ctx, "", "", msg); serr != nil {
			a.log.Error("send stuck notice", "err", serr)
		}
	}
	return errors.Join(err, uerr)
}

// skip は未処理の通知の先頭（消化が止まっている発言）を捨てる。
func (a *Agent) skip() (string, error) {
	var link string
	err := a.st.Update(func(s *store.State) error {
		if len(s.Inbox) > 0 && s.Inbox[0].Attempts > 0 {
			link = s.Inbox[0].Link
			s.Inbox = s.Inbox[1:]
		}
		return nil
	})
	return link, err
}

func (a *Agent) resolve(batch []store.Event) error {
	return a.st.Update(func(s *store.State) error {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(e store.Event) bool {
			return slices.ContainsFunc(batch, func(b store.Event) bool { return b.ID == e.ID })
		})
		s.Prune(a.now(), keepClosed)
		return nil
	})
}

// Decide はボードのボタンが押されたときの処理。
func (a *Agent) Decide(ctx context.Context, id int, act Action, reason string) error {
	if ctx.Err() != nil {
		return errors.New("shutting down")
	}
	it, ok := a.changeItem(ctx, id, func(it *store.Item) bool {
		if it.Status != store.StatusOpen && it.Status != store.StatusFailed {
			return false
		}
		switch act {
		case ActionApprove:
			if it.Kind == store.KindTask || it.Action != "" {
				it.Status = store.StatusRunning
			} else {
				it.Status = store.StatusDone
				it.Result = "承認"
			}
		case ActionReject:
			it.Status = store.StatusRejected
			it.Result = "しない"
			if reason != "" {
				it.Result += ": " + reason
			}
		case ActionAck:
			it.Status = store.StatusDone
			it.Result = "既読"
		case ActionDismiss:
			it.Status = store.StatusRejected
			it.Result = "不要"
		default:
			return false
		}
		return true
	})
	if !ok {
		return fmt.Errorf("item %d is not open", id)
	}
	if act != ActionAck {
		verdict := it.Result
		if act == ActionApprove {
			verdict = "する"
		}
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ %s", it.Kind, it.Title, verdict)); err != nil {
			a.log.Error("note", "err", err)
		}
	}
	// 積めなかった（停止と重なった）ときは実行中のまま残り、次の起動で recoverRunning が失敗にする。
	if it.Status == store.StatusRunning && !a.submit(ctx, func(ctx context.Context) { a.execute(ctx, it) }) {
		return errors.New("shutting down")
	}
	return nil
}

func (a *Agent) execute(ctx context.Context, it store.Item) {
	res, err := a.runAgent(ctx, executePrompt(it), "")
	status, text := store.StatusDone, strings.TrimSpace(res.Text)
	if err != nil {
		status, text = store.StatusFailed, "実行に失敗しました: "+err.Error()
	}
	it, _ = a.changeItem(ctx, it.ID, func(p *store.Item) bool {
		p.Status = status
		p.Result = text
		return true
	})
	prefix := "反映しました: "
	if status == store.StatusFailed {
		prefix = ""
	}
	if err := a.chat.Send(ctx, "", it.MessageID, prefix+text); err != nil {
		a.log.Error("send result", "id", it.ID, "err", err)
	}
}

// runAgent は本体を1回動かす。作業列（work）の中から呼ぶ。
func (a *Agent) runAgent(ctx context.Context, prompt, resume string) (claude.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Claude.Timeout)
	defer cancel()
	req := claude.Request{
		Model:          a.cfg.Claude.AgentModel,
		AppendSystem:   agentSystem(a.principles(), a.notesPath, a.cfg.RoutinesPath(), a.fetchCommand()),
		Prompt:         prompt,
		AllowedTools:   a.cfg.Claude.AllowedTools,
		PermissionMode: a.cfg.Claude.PermissionMode,
		Resume:         resume,
		Persist:        true,
		Dir:            a.cfg.Claude.Workdir,
	}
	if fetch := a.fetchCommand(); fetch != "" {
		req.AllowedTools = append(slices.Clone(req.AllowedTools), "Bash("+fetch+" *)")
	}
	if *a.cfg.Claude.AskPermission && a.self != "" {
		req.MCPConfig = permission.MCPConfig(a.self, a.cfg.PermissionSocket())
		req.PermissionTool = permission.PromptTool
	}
	return a.llm.Run(ctx, req)
}

// fetchCommand は本体が Discord の発言を読むコマンド（読み取りだけ）。
func (a *Agent) fetchCommand() string {
	if a.self == "" {
		return ""
	}
	return a.self + " fetch"
}

func (a *Agent) boardSummary() string {
	var b strings.Builder
	a.st.View(func(s store.State) {
		for _, it := range boardFor(s, a.now(), false) {
			fmt.Fprintf(&b, "- #%d [%s] %s", it.ID, StatusLabel(it.Status), it.Title)
			if it.Status == store.StatusFailed && it.Result != "" {
				fmt.Fprintf(&b, "（%s）", oneLine(it.Result))
			}
			b.WriteString("\n")
		}
	})
	if b.Len() == 0 {
		return "開いている項目はありません。"
	}
	return b.String()
}

// StatusLabel は状態の日本語の名前を返す。
func StatusLabel(s store.Status) string {
	switch s {
	case store.StatusOpen:
		return "あなたの番"
	case store.StatusRunning:
		return "進めています"
	case store.StatusFailed:
		return "失敗"
	case store.StatusDone:
		return "完了"
	case store.StatusRejected:
		return "しない"
	}
	return string(s)
}

// runRoutines は時刻になったルーティンを動かす。作業列（work）の中から呼ぶ。
func (a *Agent) runRoutines(ctx context.Context) {
	now := a.now()
	for _, r := range a.routines() {
		var last time.Time
		a.st.View(func(s store.State) { last = s.RoutineLast[r.Name] })
		if !schedule.Due(schedule.Spec{Every: r.Every, At: r.At, Days: r.Days}, last, now) {
			continue
		}
		// 先に記録する。外すと、失敗し続けるルーティンが毎分動く。
		if err := a.st.Update(func(s *store.State) error { s.RoutineLast[r.Name] = now; return nil }); err != nil {
			a.log.Error("routine", "name", r.Name, "err", err)
			continue
		}
		a.runRoutine(ctx, r)
	}
}

// routines は設定のルーティンと、本体が routines.yaml に書いたルーティンを返す。
// 書いたものは毎回読み直すので、再起動せずに効く。壊れたもの・設定と名前が重なるものは飛ばす。
func (a *Agent) routines() []config.Routine {
	rs := slices.Clone(a.cfg.Routines)
	extra, err := config.LoadRoutines(a.cfg.RoutinesPath())
	if err != nil {
		a.log.Warn("routines file", "err", err)
		return rs
	}
	for _, r := range extra {
		if err := r.Validate(); err != nil {
			a.log.Warn("routines file", "err", err)
			continue
		}
		if slices.ContainsFunc(rs, func(c config.Routine) bool { return c.Name == r.Name }) {
			a.log.Warn("routines file: duplicate name", "name", r.Name)
			continue
		}
		rs = append(rs, r)
	}
	return rs
}

func (a *Agent) runRoutine(ctx context.Context, r config.Routine) {
	res, err := a.runAgent(ctx, routinePrompt(r.Name, r.Prompt), "")
	text := strings.TrimSpace(res.Text)
	if err != nil {
		text = "実行に失敗しました: " + err.Error()
	}
	if text == "" || text == noReport {
		return
	}
	if err := a.chat.Send(ctx, "", "", fmt.Sprintf("【%s】\n%s", r.Name, text)); err != nil {
		a.log.Error("routine send", "name", r.Name, "err", err)
	}
}

func mergeLinks(a, b []string) []string {
	out := slices.Clone(a)
	for _, l := range b {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// SnowflakeLess は Discord の ID（10進の snowflake）として a < b かを返す。空は最小。
func SnowflakeLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}
