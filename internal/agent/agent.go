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
	"github.com/gopherconjp/discord-agent/internal/schedule"
	"github.com/gopherconjp/discord-agent/internal/store"
)

// Chat はオーナーとのやりとりの出口。
type Chat interface {
	// PostItem はボード項目を DM に出し、そのメッセージ ID を返す。
	PostItem(ctx context.Context, it store.Item) (string, error)
	// UpdateItem は出した項目のメッセージを今の状態に書き直す。
	UpdateItem(ctx context.Context, it store.Item) error
	// Send はオーナーへ DM を送る。replyTo が空でなければ、そのメッセージへの返信にする。
	Send(ctx context.Context, replyTo, text string) error
	// Ack は受け取ったことをリアクションで示す。
	Ack(ctx context.Context, messageID string) error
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
	// maxAttempts を超えて読めなかった発言は捨てる。外すと、壊れた発言1件で通知の消化が止まり続ける。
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
	// agentMu は本体（会話・承認後の実行・ルーティン）を1つずつ動かす。
	// 外すと、同じ作業ディレクトリと会話を2つの claude が同時に触る。
	agentMu sync.Mutex

	pendMu       sync.Mutex
	firstPending time.Time
	lastPending  time.Time
	force        bool

	// closeMu と closing は、停止を始めたあとに承認後の実行を始めないためのもの。
	closeMu sync.Mutex
	closing bool
	wg      sync.WaitGroup
	// stale は起動時に失敗にした、DM の書き直しが要る項目。
	stale []store.Item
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
	}
	// 落ちる前に積んであった通知は、起動後すぐ消化する。
	st.View(func(s store.State) {
		if len(s.Inbox) > 0 {
			a.force = true
		}
	})
	a.recoverRunning()
	return a
}

// Shutdown は新しい実行を受け付けないようにして、動いている承認後の実行とルーティンが終わるのを待つ。
func (a *Agent) Shutdown() {
	a.closeMu.Lock()
	a.closing = true
	a.closeMu.Unlock()
	a.wg.Wait()
}

// goTask は停止中でなければ fn を裏で動かす。
func (a *Agent) goTask(fn func()) bool {
	a.closeMu.Lock()
	defer a.closeMu.Unlock()
	if a.closing {
		return false
	}
	a.wg.Go(fn)
	return true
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

// SetCursor は取り込まずにカーソルだけ進める（初回起動で過去を遡らないとき）。
func (a *Agent) SetCursor(channelID, messageID string) error {
	return a.st.Update(func(s *store.State) error {
		if SnowflakeLess(s.Cursors[channelID], messageID) {
			s.Cursors[channelID] = messageID
		}
		return nil
	})
}

// Enqueue は発言を未処理の通知に積み、カーソルを進める。カーソル以前の発言（取り込み済み・再送）は無視する。
// 発言は起動時の取り込みのあとに gateway から古い順に届く前提（discordbot は SyncEvents で順に処理する）。
func (a *Agent) Enqueue(ev store.Event) error {
	added := false
	err := a.st.Update(func(s *store.State) error {
		if !SnowflakeLess(s.Cursors[ev.ChannelID], ev.ID) {
			return nil
		}
		s.Cursors[ev.ChannelID] = ev.ID
		s.Inbox = append(s.Inbox, ev)
		added = true
		return nil
	})
	if err != nil || !added {
		return err
	}
	a.pendMu.Lock()
	now := a.now()
	if a.firstPending.IsZero() {
		a.firstPending = now
	}
	a.lastPending = now
	a.pendMu.Unlock()
	return nil
}

// retryLater は消化に失敗した通知を、max_wait のあとにもう一度消化させる。
func (a *Agent) retryLater() {
	a.pendMu.Lock()
	if a.firstPending.IsZero() {
		a.firstPending = a.now()
	}
	a.pendMu.Unlock()
}

// RequestReflect は次の見回りで、間合いを待たずに消化させる。
func (a *Agent) RequestReflect() {
	a.pendMu.Lock()
	a.force = true
	a.pendMu.Unlock()
}

// shouldReflect は通知が静まったか、待ちすぎたかを判定し、消化するなら待ちを空にする。
func (a *Agent) shouldReflect() bool {
	a.pendMu.Lock()
	defer a.pendMu.Unlock()
	now := a.now()
	due := a.force ||
		(!a.lastPending.IsZero() && now.Sub(a.lastPending) >= a.cfg.Reflect.Quiet) ||
		(!a.firstPending.IsZero() && now.Sub(a.firstPending) >= a.cfg.Reflect.MaxWait)
	if due {
		a.force = false
		a.firstPending = time.Time{}
		a.lastPending = time.Time{}
	}
	return due
}

// Run は通知の消化とルーティンを ctx が終わるまで回す。
func (a *Agent) Run(ctx context.Context) {
	for _, it := range a.stale {
		if it.MessageID != "" {
			if err := a.chat.UpdateItem(ctx, it); err != nil {
				a.log.Error("edit item message", "id", it.ID, "err", err)
			}
		}
	}
	// ルーティンは別のループで1つずつ動かす。外すと、本体が動く間（最長 timeout）通知の消化が止まる。
	a.goTask(func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				a.RunRoutines(ctx)
			}
		}
	})
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// 出せなかった項目は 1 分おきに出し直す。
			if n%30 == 0 {
				a.postUnposted(ctx)
			}
			if !a.shouldReflect() {
				continue
			}
			rctx, cancel := context.WithTimeout(ctx, reflectTimeout)
			err := a.Reflect(rctx)
			cancel()
			if err != nil {
				a.log.Error("reflect", "err", err)
				a.retryLater()
			}
		}
	}
}

// recoverRunning は、実行中に止まった項目を失敗にして「もう一度」を押せるようにする。
// ボタンを受け付ける前（New）に行う。外すと、起動直後に押された実行を、動いているのに失敗にしてしまう。
// DM のメッセージは Run の始めに書き直す（stale に入れておく）。
func (a *Agent) recoverRunning() {
	err := a.st.Update(func(s *store.State) error {
		for i := range s.Items {
			if it := &s.Items[i]; it.Status == store.StatusRunning {
				it.Status = store.StatusFailed
				it.Result = "実行の途中で止まりました"
				it.UpdatedAt = a.now()
				a.stale = append(a.stale, *it)
			}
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
		a.postUnposted(ctx)
	}
	if err := a.resolve(batch); err != nil {
		return err
	}
	if len(batch) == maxBatch || len(batch) == 1 {
		a.RequestReflect()
	}
	return nil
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

// postUnposted は、まだ DM に出ていない項目を出す。出せなかった項目は次の見回りでもう一度出す。
func (a *Agent) postUnposted(ctx context.Context) {
	var pending []store.Item
	a.st.View(func(s store.State) {
		for _, it := range s.Items {
			if it.MessageID == "" && !it.Closed() {
				pending = append(pending, it)
			}
		}
	})
	for _, it := range pending {
		msgID, err := a.chat.PostItem(ctx, it)
		if err != nil {
			a.log.Error("post item", "id", it.ID, "err", err)
			continue
		}
		if err := a.st.Update(func(s *store.State) error {
			if p := s.Item(it.ID); p != nil {
				p.MessageID = msgID
			}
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
			return nil
		}
		p.UpdatedAt = a.now()
		it = *p
		changed = true
		return nil
	})
	if err != nil {
		a.log.Error("update item", "id", id, "err", err)
		return it, false
	}
	if changed && it.MessageID != "" {
		if err := a.chat.UpdateItem(ctx, it); err != nil {
			a.log.Error("edit item message", "id", id, "err", err)
		}
	}
	return it, changed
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
		if serr := a.chat.Send(ctx, "", msg); serr != nil {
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
	ids := eventIDs(batch)
	return a.st.Update(func(s *store.State) error {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(e store.Event) bool { return slices.Contains(ids, e.ID) })
		s.Prune(a.now(), keepClosed)
		return nil
	})
}

// Decide はボードのボタンが押されたときの処理。
func (a *Agent) Decide(ctx context.Context, id int, act Action, reason string) error {
	a.closeMu.Lock()
	closing := a.closing
	a.closeMu.Unlock()
	if closing || ctx.Err() != nil {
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
	switch act {
	case ActionApprove:
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ する", it.Kind, it.Title)); err != nil {
			a.log.Error("note", "err", err)
		}
		if it.Status == store.StatusRunning {
			if !a.goTask(func() { a.execute(context.WithoutCancel(ctx), it) }) {
				// 停止と重なったら、もう一度押せるようにしておく。
				a.changeItem(ctx, it.ID, func(p *store.Item) bool {
					p.Status, p.Result = store.StatusFailed, "停止と重なったので実行していません"
					return true
				})
			}
		}
	case ActionReject, ActionDismiss:
		if err := a.AppendNote(fmt.Sprintf("%s「%s」→ %s", it.Kind, it.Title, it.Result)); err != nil {
			a.log.Error("note", "err", err)
		}
	case ActionAck:
	}
	return nil
}

func (a *Agent) execute(ctx context.Context, it store.Item) {
	a.agentMu.Lock()
	res, err := a.runAgent(ctx, executePrompt(it), "")
	a.agentMu.Unlock()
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
	if err := a.chat.Send(ctx, it.MessageID, prefix+text); err != nil {
		a.log.Error("send result", "id", it.ID, "err", err)
	}
}

// runAgent は本体を1回動かす。呼ぶ側が agentMu を持つ。
func (a *Agent) runAgent(ctx context.Context, prompt, resume string) (claude.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Claude.Timeout)
	defer cancel()
	return a.llm.Run(ctx, claude.Request{
		Model:          a.cfg.Claude.AgentModel,
		AppendSystem:   agentSystem(a.principles(), a.notesPath),
		Prompt:         prompt,
		AllowedTools:   a.cfg.Claude.AllowedTools,
		PermissionMode: a.cfg.Claude.PermissionMode,
		Resume:         resume,
		Persist:        true,
		Dir:            a.cfg.Claude.Workdir,
	})
}

const help = "使えるコマンド:\n- `!board` 開いている項目の一覧\n- `!reflect` 未処理の通知を今すぐ消化\n- `!skip` 消化が止まっている発言を飛ばす\n- `!reset` 会話を新しく始める\n- それ以外は、そのままエージェントへの依頼になります"

// Converse はオーナーからの DM を扱う。
func (a *Agent) Converse(ctx context.Context, messageID, text string) error {
	switch strings.TrimSpace(text) {
	case "!help":
		return a.chat.Send(ctx, messageID, help)
	case "!board":
		return a.chat.Send(ctx, messageID, a.boardSummary())
	case "!skip":
		link, err := a.skip()
		if err != nil {
			return err
		}
		if link == "" {
			return a.chat.Send(ctx, messageID, "止まっている発言はありません。")
		}
		a.RequestReflect()
		return a.chat.Send(ctx, messageID, "飛ばしました: "+link)
	case "!reflect":
		a.RequestReflect()
		return a.chat.Ack(ctx, messageID)
	case "!reset":
		// 動いている会話が終わってから消す。外すと、終わった会話が古い会話 ID を書き戻す。
		a.agentMu.Lock()
		defer a.agentMu.Unlock()
		if err := a.st.Update(func(s *store.State) error { s.AgentSession = ""; return nil }); err != nil {
			return err
		}
		return a.chat.Send(ctx, messageID, "会話を新しく始めます。")
	}
	// 作業に入る前に、受け取ったことを返す。
	if err := a.chat.Ack(ctx, messageID); err != nil {
		a.log.Warn("ack", "err", err)
	}
	// 会話 ID の読み出しから保存までを1つずつ行う。外すと、続けて送った DM が古い会話を続けて上書きする。
	a.agentMu.Lock()
	defer a.agentMu.Unlock()
	var session string
	a.st.View(func(s store.State) { session = s.AgentSession })
	res, err := a.runAgent(ctx, text, session)
	if err != nil {
		// やり直しは自動でしない。途中まで外へ手を動かしていると、二重に実行してしまう。
		return errors.Join(err, a.chat.Send(ctx, messageID, "うまく動きませんでした（`!reset` で会話を新しく始められます）: "+err.Error()))
	}
	if err := a.st.Update(func(s *store.State) error { s.AgentSession = res.SessionID; return nil }); err != nil {
		a.log.Error("save session", "err", err)
	}
	reply := strings.TrimSpace(res.Text)
	if reply == "" {
		reply = "（返事が空でした）"
	}
	return a.chat.Send(ctx, messageID, reply)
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

// RunRoutines は時刻になったルーティンを動かす。
func (a *Agent) RunRoutines(ctx context.Context) {
	now := a.now()
	for _, r := range a.cfg.Routines {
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

func (a *Agent) runRoutine(ctx context.Context, r config.Routine) {
	a.agentMu.Lock()
	res, err := a.runAgent(ctx, routinePrompt(r.Name, r.Prompt), "")
	a.agentMu.Unlock()
	text := strings.TrimSpace(res.Text)
	if err != nil {
		text = "実行に失敗しました: " + err.Error()
	}
	if text == "" || text == noReport {
		return
	}
	if err := a.chat.Send(ctx, "", fmt.Sprintf("【%s】\n%s", r.Name, text)); err != nil {
		a.log.Error("routine send", "name", r.Name, "err", err)
	}
}

func eventIDs(evs []store.Event) []string {
	ids := make([]string, len(evs))
	for i, e := range evs {
		ids[i] = e.ID
	}
	return ids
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
