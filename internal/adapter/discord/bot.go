package discord

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type Inbox interface {
	LastSeen() string
	Cursor(channelID string) string
	SetCursor(channelID, messageID string) error
	Enqueue(evs ...store.Event) error
	MarkBehind()
	MarkCaughtUp()
}

type OwnerActions interface {
	Accept() bool
	Release()
	Go(fn func())
	StartDMs(channelID, latest string) error
	TakeDM(messageID string) bool
	Take(id string) bool
	Converse(ctx context.Context, m assistant.Msg) error
	RequestReflect()
	Decide(ctx context.Context, id int, act board.Action, reason string) error
	Superseded(id int, messageID string) bool
	Answer(ctx context.Context, userID string, id int, messageID string, choice int) error
	SyncQuestions(ctx context.Context)
	AdmitGuest(ctx context.Context, m assistant.Msg) bool
	Requester(turn string) (userID string, running bool)
	PermissionPlace(turn, tool string, input []byte) (to talk.Place, requestID string)
	Pick(ctx context.Context, messageID, key string, n int) error
	IsMember(userID string) bool
	DecideMember(ctx context.Context, messageID, key string, accept bool) error
}

type Bot struct {
	cfg   config.Discord
	s     *discordgo.Session
	conn  *connection
	inbox Inbox
	owner OwnerActions
	log   *slog.Logger

	gate     gate
	dm       ownerDM
	ingest   *ingestion
	backlog  backlog
	requests requests

	roles       []string
	permissions *permissionAsker
	presses     presses
	asked       marks
}

func New(cfg config.Discord, token string, log *slog.Logger) (*Bot, error) {
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("discord session: %w", err)
	}
	s.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMessages |
		discordgo.IntentsDirectMessages | discordgo.IntentsMessageContent
	s.SyncEvents = true
	b := &Bot{
		cfg: cfg, s: s, conn: newConnection(s, log), log: log, permissions: newPermissionAsker(s, log),
		ingest: newIngestion(),
	}
	s.AddHandler(func(_ *discordgo.Session, e *discordgo.Event) { b.receive(e) })
	return b, nil
}

func (b *Bot) StandBy(ctx context.Context) error {
	if _, err := b.dm.open(b.s, b.cfg.OwnerID); err != nil {
		return err
	}
	return b.conn.connect(ctx)
}

func (b *Bot) Start(ctx context.Context, inbox Inbox, owner OwnerActions) error {
	b.inbox = inbox
	b.owner = owner
	dm, err := b.dm.open(b.s, b.cfg.OwnerID)
	if err != nil {
		return err
	}
	b.dm.id = dm.ID
	if err := b.owner.StartDMs(dm.ID, cmp.Or(dm.LastMessageID, snowflakeAt(time.Now()))); err != nil {
		return fmt.Errorf("save dm cursor: %w", err)
	}
	b.s.AddHandler(func(*discordgo.Session, *discordgo.Disconnect) { b.inbox.MarkBehind() })
	b.conn.refresh()
	if err := b.conn.connect(ctx); err != nil || ctx.Err() != nil {
		return err
	}
	b.s.AddHandler(func(*discordgo.Session, *discordgo.Resumed) { b.inbox.MarkCaughtUp() })
	b.gate.open(func(a arrival) { b.handle(ctx, a) })
	b.catchUpDMs(ctx)
	b.ingest.running.Go(b.ingestLoop)
	return nil
}

func (b *Bot) ingestLoop() {
	for b.ingest.ctx.Err() == nil {
		in, ok := b.ingest.next()
		if !ok {
			return
		}
		var err error
		switch in := in.(type) {
		case missed:
			if b.ingest.leaving.Err() != nil && in.again {
				continue
			}
			if b.ingest.leaving.Err() != nil || !b.owner.Accept() {
				return
			}
			b.backfill()
			err = b.settleRequests()
			if !in.again {
				b.inbox.MarkCaughtUp()
			}
			b.owner.Release()
		case arrived:
			err = b.enqueue(in.message)
		case finished:
			if in.answered {
				b.requests.finish(in.message.ID)
			} else {
				b.requests.forget(in.message.ID)
			}
			err = b.settleRequests()
		}
		if err != nil {
			b.log.Error("enqueue", "err", err)
		}
	}
}

func (b *Bot) Close() error {
	b.ingest.finish()
	return b.conn.closeInTime()
}

func (b *Bot) learnRoles(r *discordgo.Ready) {
	b.log.Info("discord ready", "user", r.User.Username)
	roles, err := b.ownRoles(r.User.ID)
	if err != nil {
		b.log.Warn("own roles", "err", err)
	}
	b.roles = roles
}

func (b *Bot) onReady() {
	b.dm.markBehind()
	b.ingest.queue <- missed{}
}

func (b *Bot) backfill() {
	again := b.backlog.isBehind()
	b.backlog.startFrom(b.windowStart())
	chans, names, err := b.watchedChannels()
	b.backlog.startOver(err != nil && !isRefused(err))
	if err != nil {
		b.log.Error("list channels", "err", err)
	}
	lastSeen := b.inbox.LastSeen()
	if again {
		lastSeen = b.backlog.since(lastSeen)
	}
	for _, ch := range chans {
		err := b.backfillChannel(ch, names[parentID(ch)], lastSeen)
		if err == nil {
			continue
		}
		b.log.Debug("backfill", "channel", ch.Name, "err", err)
		if !isRefused(err) {
			b.leaveUnread(ch.ID, lastSeen)
		}
	}
	if !b.backlog.unlisted {
		b.enqueueWaiting()
	}
	b.scheduleBackfill()
	b.log.Info("backfill done", "channels", len(chans), "behind", b.backlog.isBehind())
}

func (b *Bot) windowStart() string {
	return snowflakeAt(time.Now().Add(-time.Duration(b.cfg.BackfillHours) * time.Hour))
}

func (b *Bot) enqueueWaiting() {
	for _, m := range b.backlog.takeWaiting() {
		if b.ingest.ctx.Err() != nil {
			return
		}
		if err := b.enqueue(m); err != nil {
			b.log.Error("enqueue", "err", err)
		}
	}
}

func isRefused(err error) bool {
	rest, ok := errors.AsType[*discordgo.RESTError](err)
	return ok && rest.Response != nil && (rest.Response.StatusCode == http.StatusForbidden || rest.Response.StatusCode == http.StatusNotFound)
}

func (b *Bot) leaveUnread(channelID, lastSeen string) {
	b.backlog.markUnread(channelID)
	from := b.backlog.since(lastSeen)
	if from == "" || b.inbox.Cursor(channelID) != "" {
		return
	}
	if err := b.inbox.SetCursor(channelID, from); err != nil {
		b.log.Error("save cursor", "err", err)
	}
}

func (b *Bot) scheduleBackfill() {
	b.ingest.scheduleRetry(b.backlog.isBehind())
}

const backfillLimit = 100

func (b *Bot) newest(channelID, before string) ([]*discordgo.Message, error) {
	msgs, err := b.s.ChannelMessages(channelID, backfillLimit, before, "", "", discordgo.WithContext(b.ingest.ctx))
	if err != nil {
		return nil, fmt.Errorf("get messages: %w", err)
	}
	return msgs, nil
}

func (b *Bot) backfillChannel(ch *discordgo.Channel, parent, lastSeen string) error {
	return b.readUnread(ch, parent, lastSeen, "")
}

func (b *Bot) readUnread(ch *discordgo.Channel, parent, lastSeen, before string) error {
	after := b.inbox.Cursor(ch.ID)
	if after == "" {
		after = lastSeen
	}
	latest := cmp.Or(before, ch.LastMessageID, ch.ID)
	if after == "" {
		if b.cfg.BackfillHours <= 0 {
			return b.inbox.SetCursor(ch.ID, latest)
		}
		after = b.windowStart()
	}
	if store.CompareMessageIDs(after, latest) >= 0 {
		return nil
	}
	msgs, err := b.newest(ch.ID, before)
	if err != nil {
		return err
	}
	var evs []store.Event
	for _, m := range slices.Backward(msgs) {
		if store.CompareMessageIDs(after, m.ID) >= 0 || b.requests.has(m.ID) {
			continue
		}
		if ev, ok := b.event(m, ch, parent); ok {
			evs = append(evs, ev)
		}
	}
	return b.inbox.Enqueue(evs...)
}

func (b *Bot) watchedChannels() ([]*discordgo.Channel, map[string]string, error) {
	chans, err := b.s.GuildChannels(b.cfg.GuildID, discordgo.WithContext(b.ingest.ctx))
	if err != nil {
		return nil, nil, fmt.Errorf("guild %s channels: %w", b.cfg.GuildID, err)
	}
	names := map[string]string{}
	var out []*discordgo.Channel
	for _, ch := range chans {
		names[ch.ID] = ch.Name
		if (ch.Type == discordgo.ChannelTypeGuildText || ch.Type == discordgo.ChannelTypeGuildNews) && b.watched(ch) {
			out = append(out, ch)
		}
	}
	threads, err := b.s.GuildThreadsActive(b.cfg.GuildID, discordgo.WithContext(b.ingest.ctx))
	if err != nil && !isRefused(err) {
		return nil, nil, fmt.Errorf("guild %s threads: %w", b.cfg.GuildID, err)
	}
	if err != nil {
		b.log.Warn("list active threads", "err", err)
		return out, names, nil
	}
	for _, th := range threads.Threads {
		if b.watched(th) {
			out = append(out, th)
		}
	}
	return out, names, nil
}

func parentID(ch *discordgo.Channel) string {
	if ch.IsThread() {
		return ch.ParentID
	}
	return ""
}

func (b *Bot) watched(ch *discordgo.Channel) bool {
	ids := []string{ch.ID}
	if p := parentID(ch); p != "" {
		ids = append(ids, p)
	}
	if containsAny(b.cfg.IgnoreChannels, ids) {
		return false
	}
	return len(b.cfg.Channels) == 0 || containsAny(b.cfg.Channels, ids)
}

func (b *Bot) onMessage(ctx context.Context, s *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Author == nil || m.Author.ID == s.State.User.ID {
		return
	}
	if m.GuildID == "" {
		if m.Author.ID != b.cfg.OwnerID {
			return
		}
		b.onDM(ctx, m.Message)
		return
	}
	if m.GuildID != b.cfg.GuildID {
		return
	}
	if b.request(m.Message) {
		if !b.owner.Take(m.ID) {
			return
		}
		b.requests.add(m.Message)
		msg := b.channelMsg(ctx, m.Message)
		msg.Done = func(answered bool) { b.ingest.queue <- finished{m.Message, answered} }
		b.converse(ctx, msg)
		return
	}
	b.answerMember(ctx, m.Message)
	b.ingest.queue <- arrived{m.Message}
}

func (b *Bot) onDM(ctx context.Context, m *discordgo.Message) {
	b.dm.taking.Lock()
	defer b.dm.taking.Unlock()
	if b.dm.behind {
		b.readDMs(ctx)
	}
	if !b.dm.behind {
		b.takeDM(ctx, m)
	}
}

const catchUpEvery = 30 * time.Second

func (b *Bot) catchUpDMs(ctx context.Context) {
	b.dm.taking.Lock()
	defer b.dm.taking.Unlock()
	if b.readDMs(ctx); b.dm.behind {
		time.AfterFunc(catchUpEvery, func() {
			if b.ingest.ctx.Err() == nil {
				b.catchUpDMs(ctx)
			}
		})
	}
}

func (b *Bot) readDMs(ctx context.Context) {
	b.dm.behind = true
	if ctx.Err() != nil {
		return
	}
	msgs, err := b.newest(b.dm.id, "")
	if err != nil {
		b.log.Error("catch up on DMs", "err", err)
		return
	}
	for _, m := range slices.Backward(msgs) {
		if ctx.Err() != nil {
			return
		}
		if m.Author != nil && m.Author.ID == b.cfg.OwnerID {
			b.takeDM(ctx, m)
		}
	}
	b.dm.behind = false
}

func (b *Bot) takeDM(ctx context.Context, m *discordgo.Message) {
	if !b.owner.Accept() {
		b.log.Info("left a DM for the next version")
		return
	}
	defer b.owner.Release()
	msg := b.dmMsg(m)
	if msg.Text == "" && len(msg.Files) == 0 && msg.ReplyTo == nil {
		return
	}
	if b.owner.TakeDM(m.ID) {
		b.converse(ctx, msg)
	}
}

func (b *Bot) converse(ctx context.Context, m assistant.Msg) {
	if err := b.owner.Converse(ctx, m); err != nil {
		b.log.Error("converse", "err", err)
	}
}

func (b *Bot) request(m *discordgo.Message) bool {
	return m.Author.ID == b.cfg.OwnerID && b.mentioned(m)
}

func (b *Bot) mentioned(m *discordgo.Message) bool {
	self := b.s.State.User.ID
	return slices.ContainsFunc(m.Mentions, func(u *discordgo.User) bool { return u.ID == self }) ||
		containsAny(b.roles, m.MentionRoles)
}

func (b *Bot) dmMsg(m *discordgo.Message) assistant.Msg {
	return assistant.Msg{Place: talk.OwnerDM, ID: m.ID, Text: strings.TrimSpace(m.Content), Files: fileNames(m), ReplyTo: b.replied(m)}
}

func (b *Bot) channelMsg(ctx context.Context, m *discordgo.Message) assistant.Msg {
	msg := b.mentionMsg(m)
	msg.Recent = b.recent(ctx, m)
	return msg
}

func (b *Bot) mentionMsg(m *discordgo.Message) assistant.Msg {
	text := m.Content
	for _, id := range append([]string{b.s.State.User.ID}, b.roles...) {
		for _, form := range []string{"<@" + id + ">", "<@!" + id + ">", "<@&" + id + ">"} {
			text = strings.ReplaceAll(text, form, "")
		}
	}
	return assistant.Msg{Place: talk.Channel(m.ChannelID), ID: m.ID, Text: strings.TrimSpace(text), Files: fileNames(m), ReplyTo: b.replied(m)}
}

func (b *Bot) recent(ctx context.Context, m *discordgo.Message) []store.Event {
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		b.log.Warn("channel", "err", err)
		return nil
	}
	recent, err := b.messages(ctx, ch, 20, m.ID, "")
	if err != nil {
		b.log.Warn("recent messages", "err", err)
		return nil
	}
	return recent
}

func (b *Bot) replied(m *discordgo.Message) *store.Event {
	ref := m.ReferencedMessage
	if ref == nil || ref.Author == nil {
		return nil
	}
	ch := &discordgo.Channel{ID: ref.ChannelID, Name: "DM"}
	if ref.ChannelID != b.dm.id {
		if c, err := b.channel(ref.ChannelID); err == nil {
			ch = c
		}
	}
	ev := b.toEvent(ref, ch, b.parentName(ch))
	return &ev
}

func (b *Bot) parentName(ch *discordgo.Channel) string {
	if p := parentID(ch); p != "" {
		if pc, err := b.channel(p); err == nil {
			return pc.Name
		}
	}
	return ""
}

func (b *Bot) events(msgs []*discordgo.Message, ch *discordgo.Channel) []store.Event {
	parent := b.parentName(ch)
	var evs []store.Event
	for _, m := range slices.Backward(msgs) {
		if m.Type == discordgo.MessageTypeThreadStarterMessage && m.ReferencedMessage != nil {
			m = m.ReferencedMessage
		}
		if m.Author != nil {
			evs = append(evs, b.toEvent(m, ch, parent))
		}
	}
	return evs
}

func (b *Bot) enqueue(m *discordgo.Message) error {
	if b.backlog.covers(m.ChannelID) {
		b.log.Debug("left a message for the next backfill", "message", m.ID)
		b.backlog.keep(m)
		return nil
	}
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		if !isRefused(err) {
			b.leaveUnread(m.ChannelID, b.inbox.LastSeen())
			b.backlog.keep(m)
			b.scheduleBackfill()
		}
		return err
	}
	if ev, ok := b.event(m, ch, b.parentName(ch)); ok {
		return b.inbox.Enqueue(ev)
	}
	return nil
}

func (b *Bot) reads(m *discordgo.Message, ch *discordgo.Channel) bool {
	return m.Author != nil && !b.ignored(m.Author.ID) && b.watched(ch)
}

func (b *Bot) event(m *discordgo.Message, ch *discordgo.Channel, parent string) (store.Event, bool) {
	if !b.reads(m, ch) {
		return store.Event{}, false
	}
	return b.toEvent(m, ch, parent), true
}

func (b *Bot) ignored(authorID string) bool {
	return authorID == b.s.State.User.ID || slices.Contains(b.cfg.IgnoreAuthors, authorID)
}

func (b *Bot) toEvent(m *discordgo.Message, ch *discordgo.Channel, parent string) store.Event {
	text := messageText(m)
	if m.Thread != nil {
		text += fmt.Sprintf("\n[スレッド: %s %s]", m.Thread.ID, m.Thread.Name)
	}
	who := b.asked.who(m.ID)
	return store.Event{
		ID:          m.ID,
		ChannelID:   m.ChannelID,
		ChannelName: ch.Name,
		ParentName:  parent,
		AuthorID:    m.Author.ID,
		AuthorName:  displayName(m),
		Content:     text,
		Link:        b.link(m),
		Timestamp:   m.Timestamp,
		Asked:       who != notRequesting,
		Guest:       who == guest,
	}
}

func (b *Bot) link(m *discordgo.Message) string {
	guild := b.cfg.GuildID
	if m.ChannelID == b.dm.id {
		guild = "@me"
	}
	return fmt.Sprintf("https://discord.com/channels/%s/%s/%s", guild, m.ChannelID, m.ID)
}

func (b *Bot) channel(id string) (*discordgo.Channel, error) {
	if ch, err := b.s.State.Channel(id); err == nil {
		return ch, nil
	}
	ch, err := b.s.Channel(id)
	if err != nil {
		return nil, fmt.Errorf("channel %s: %w", id, err)
	}
	return ch, nil
}

func (b *Bot) ChannelName(id string) string {
	name, parent := b.cachedChannel(id)
	if parent != "" {
		name, _ = b.cachedChannel(parent)
	}
	return name
}

func (b *Bot) cachedChannel(id string) (name, parent string) {
	ch, err := b.s.State.Channel(id)
	if err != nil {
		return "", ""
	}
	b.s.State.RLock()
	defer b.s.State.RUnlock()
	return ch.Name, parentID(ch)
}

func containsAny(list, ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(list, id) })
}

const discordEpoch = 1420070400000

func snowflakeAt(t time.Time) string {
	return strconv.FormatInt((t.UnixMilli()-discordEpoch)<<22, 10)
}
