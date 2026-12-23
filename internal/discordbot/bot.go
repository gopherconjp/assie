package discordbot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/gopherconjp/discord-agent/internal/agent"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/permission"
	"github.com/gopherconjp/discord-agent/internal/store"
)

type Bot struct {
	cfg   config.Discord
	s     *discordgo.Session
	agent *agent.Agent
	log   *slog.Logger
	ctx   context.Context

	dm     string
	ingest chan *discordgo.Message
	roles  []string

	permMu sync.Mutex
	perms  map[string]chan permission.Decision
}

func New(cfg config.Discord, token string, log *slog.Logger) (*Bot, error) {
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("discord session: %w", err)
	}
	s.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMessages |
		discordgo.IntentsDirectMessages | discordgo.IntentsMessageContent
	s.SyncEvents = true
	return &Bot{cfg: cfg, s: s, log: log, ingest: make(chan *discordgo.Message, 1000), perms: map[string]chan permission.Decision{}}, nil
}

func (b *Bot) Start(ctx context.Context, a *agent.Agent) error {
	b.ctx = ctx
	b.agent = a
	dm, err := b.s.UserChannelCreate(b.cfg.OwnerID)
	if err != nil {
		return fmt.Errorf("open DM with owner: %w", err)
	}
	b.dm = dm.ID
	b.s.AddHandler(b.onReady)
	b.s.AddHandler(b.onMessage)
	b.s.AddHandler(b.onInteraction)
	go b.ingestLoop()
	if err := b.s.Open(); err != nil {
		return fmt.Errorf("discord open: %w", err)
	}
	return nil
}

func (b *Bot) ingestLoop() {
	for {
		select {
		case <-b.ctx.Done():
			return
		case m := <-b.ingest:
			if m == nil {
				b.backfill()
				continue
			}
			if err := b.enqueue(m); err != nil {
				b.log.Error("enqueue", "err", err)
			}
		}
	}
}

func (b *Bot) Close() error { return b.s.Close() }

func (b *Bot) onReady(_ *discordgo.Session, r *discordgo.Ready) {
	b.log.Info("discord ready", "user", r.User.Username)
	if m, err := b.s.GuildMember(b.cfg.GuildID, r.User.ID); err == nil {
		b.roles = m.Roles
	} else {
		b.log.Warn("bot member", "err", err)
	}
	b.ingest <- nil
}

func (b *Bot) backfill() {
	chans, names, err := b.watchedChannels()
	if err != nil {
		b.log.Error("list channels", "err", err)
		return
	}
	lastSeen := b.agent.LastSeen()
	for _, ch := range chans {
		if err := b.backfillChannel(ch, names[parentID(ch)], lastSeen); err != nil {
			b.log.Debug("backfill", "channel", ch.Name, "err", err)
		}
	}
	b.log.Info("backfill done", "channels", len(chans))
}

const backfillLimit = 100

func (b *Bot) backfillChannel(ch *discordgo.Channel, parent, lastSeen string) error {
	after := b.agent.Cursor(ch.ID)
	if after == "" {
		after = lastSeen
	}
	latest := cmp.Or(ch.LastMessageID, ch.ID)
	if after == "" {
		if b.cfg.BackfillHours <= 0 {
			return b.agent.SetCursor(ch.ID, latest)
		}
		after = snowflakeAt(time.Now().Add(-time.Duration(b.cfg.BackfillHours) * time.Hour))
	}
	if !agent.SnowflakeLess(after, latest) {
		return nil
	}
	msgs, err := b.s.ChannelMessages(ch.ID, backfillLimit, "", "", "")
	if err != nil {
		return err
	}
	var evs []store.Event
	for _, m := range slices.Backward(msgs) {
		if !agent.SnowflakeLess(after, m.ID) {
			continue
		}
		if ev, ok := b.event(m, ch, parent); ok {
			evs = append(evs, ev)
		}
	}
	return b.agent.Enqueue(evs...)
}

func (b *Bot) watchedChannels() ([]*discordgo.Channel, map[string]string, error) {
	chans, err := b.s.GuildChannels(b.cfg.GuildID)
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
	threads, err := b.s.GuildThreadsActive(b.cfg.GuildID)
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

func (b *Bot) onMessage(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Author == nil || m.Author.ID == s.State.User.ID {
		return
	}
	if m.GuildID == "" {
		if m.Author.ID != b.cfg.OwnerID {
			return
		}
		if msg := b.dmMsg(m.Message); msg.Text != "" || len(msg.Files) > 0 || msg.ReplyTo != nil {
			b.converse(msg)
		}
		return
	}
	if m.GuildID != b.cfg.GuildID {
		return
	}
	if m.Author.ID == b.cfg.OwnerID && b.mentioned(m.Message) {
		b.converse(b.channelMsg(m.Message))
		if m.ID == m.ChannelID {
			b.ingest <- &discordgo.Message{ID: m.ID, ChannelID: m.ChannelID, Author: m.Author}
		}
		return
	}
	b.ingest <- m.Message
}

func (b *Bot) converse(m agent.Msg) {
	if err := b.agent.Converse(b.ctx, m); err != nil {
		b.log.Error("converse", "err", err)
	}
}

func (b *Bot) mentioned(m *discordgo.Message) bool {
	self := b.s.State.User.ID
	return slices.ContainsFunc(m.Mentions, func(u *discordgo.User) bool { return u.ID == self }) ||
		containsAny(b.roles, m.MentionRoles)
}

func (b *Bot) dmMsg(m *discordgo.Message) agent.Msg {
	return agent.Msg{ID: m.ID, Text: strings.TrimSpace(m.Content), Files: fileNames(m), ReplyTo: b.replied(m)}
}

func (b *Bot) channelMsg(m *discordgo.Message) agent.Msg {
	text := m.Content
	for _, id := range append([]string{b.s.State.User.ID}, b.roles...) {
		for _, form := range []string{"<@" + id + ">", "<@!" + id + ">", "<@&" + id + ">"} {
			text = strings.ReplaceAll(text, form, "")
		}
	}
	msg := agent.Msg{ChannelID: m.ChannelID, ID: m.ID, Text: strings.TrimSpace(text), Files: fileNames(m), ReplyTo: b.replied(m)}
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		b.log.Warn("channel", "err", err)
		return msg
	}
	recent, err := b.messages(b.ctx, ch, 20, m.ID, "")
	if err != nil {
		b.log.Warn("recent messages", "err", err)
		return msg
	}
	msg.Recent = recent
	return msg
}

func (b *Bot) replied(m *discordgo.Message) *store.Event {
	ref := m.ReferencedMessage
	if ref == nil || ref.Author == nil {
		return nil
	}
	ch := &discordgo.Channel{ID: ref.ChannelID, Name: "DM"}
	if ref.ChannelID != b.dm {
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
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		return err
	}
	if ev, ok := b.event(m, ch, b.parentName(ch)); ok {
		return b.agent.Enqueue(ev)
	}
	return nil
}

func (b *Bot) event(m *discordgo.Message, ch *discordgo.Channel, parent string) (store.Event, bool) {
	if m.Author == nil || b.ignored(m.Author.ID) || !b.watched(ch) {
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
	}
}

func (b *Bot) link(m *discordgo.Message) string {
	guild := b.cfg.GuildID
	if m.ChannelID == b.dm {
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

func (b *Bot) onInteraction(_ *discordgo.Session, i *discordgo.InteractionCreate) {
	user := i.User
	if i.Member != nil {
		user = i.Member.User
	}
	if user == nil || user.ID != b.cfg.OwnerID {
		b.respondEphemeral(i, "この操作はオーナーだけができます。")
		return
	}
	switch i.Type {
	case discordgo.InteractionMessageComponent:
		if key, allow, ok := parsePermissionID(i.MessageComponentData().CustomID); ok {
			if !b.answerPermission(key, allow) {
				b.respondEphemeral(i, "この確認はもう終わっています。")
				return
			}
			b.deferUpdate(i)
			return
		}
		if id, choice, ok := parseQuestionID(i.MessageComponentData().CustomID); ok {
			b.answerQuestion(i, id, choice)
			return
		}
		id, act, ok := parseCustomID(i.MessageComponentData().CustomID)
		if !ok {
			return
		}
		if b.agent.Superseded(id, i.Message.ID) {
			b.respondEphemeral(i, "この項目は出し直しました。下にある新しいメッセージのボタンを押してください。")
			return
		}
		if act == agent.ActionReject {
			b.askReason(i, id)
			return
		}
		b.deferUpdate(i)
		go b.decide(id, act, "")
	case discordgo.InteractionModalSubmit:
		data := i.ModalSubmitData()
		id, act, ok := parseCustomID(data.CustomID)
		if !ok {
			return
		}
		b.deferUpdate(i)
		go b.decide(id, act, modalValue(data))
	default:
	}
}

func (b *Bot) decide(id int, act agent.Action, reason string) {
	if err := b.agent.Decide(b.ctx, id, act, reason); err != nil {
		b.log.Warn("decide", "id", id, "action", act, "err", err)
	}
}

func (b *Bot) deferUpdate(i *discordgo.InteractionCreate) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		b.log.Warn("interaction respond", "err", err)
	}
}

func (b *Bot) respondEphemeral(i *discordgo.InteractionCreate, text string) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: text, Flags: discordgo.MessageFlagsEphemeral},
	}); err != nil {
		b.log.Warn("interaction respond", "err", err)
	}
}

func (b *Bot) askReason(i *discordgo.InteractionCreate, id int) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseModal,
		Data: &discordgo.InteractionResponseData{
			CustomID: customID(id, agent.ActionReject),
			Title:    "しない理由（任意）",
			Components: []discordgo.MessageComponent{
				discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.TextInput{
						CustomID:    "reason",
						Label:       "理由（次から判断の材料になります）",
						Style:       discordgo.TextInputParagraph,
						Required:    false,
						MaxLength:   500,
						Placeholder: "例: 個人の設定だけで済む話は上げなくていい",
					},
				}},
			},
		},
	})
	if err != nil {
		b.log.Warn("open modal", "err", err)
	}
}

func modalValue(data discordgo.ModalSubmitInteractionData) string {
	for _, c := range data.Components {
		row, ok := c.(*discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, cc := range row.Components {
			if ti, ok := cc.(*discordgo.TextInput); ok && ti.CustomID == "reason" {
				return strings.TrimSpace(ti.Value)
			}
		}
	}
	return ""
}

var noMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}

func (b *Bot) postCard(embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) (string, error) {
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      comps,
		AllowedMentions: noMentions,
	})
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

func (b *Bot) editCard(messageID string, embed *discordgo.MessageEmbed, comps []discordgo.MessageComponent) error {
	embeds := []*discordgo.MessageEmbed{embed}
	_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: messageID, Channel: b.dm, Embeds: &embeds, Components: &comps})
	return err
}

func (b *Bot) PostItem(_ context.Context, it store.Item) (string, error) {
	id, err := b.postCard(itemEmbed(it), itemComponents(it))
	if err != nil {
		return "", fmt.Errorf("post item: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateItem(_ context.Context, it store.Item) error {
	if err := b.editCard(it.MessageID, itemEmbed(it), itemComponents(it)); err != nil {
		return fmt.Errorf("edit item: %w", err)
	}
	return nil
}

func (b *Bot) PostPlaceholder(_ context.Context, it store.Item) (string, error) {
	id, err := b.postCard(placeholderEmbed(it), nil)
	if err != nil {
		return "", fmt.Errorf("post placeholder: %w", err)
	}
	return id, nil
}

func (b *Bot) DeleteMessage(_ context.Context, messageID string) error {
	err := b.s.ChannelMessageDelete(b.dm, messageID)
	if rest, ok := errors.AsType[*discordgo.RESTError](err); ok && rest.Message != nil && rest.Message.Code == discordgo.ErrCodeUnknownMessage {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

func (b *Bot) PostQuestion(_ context.Context, q store.Question) (string, error) {
	id, err := b.postCard(questionEmbed(q), questionComponents(q))
	if err != nil {
		return "", fmt.Errorf("post question: %w", err)
	}
	return id, nil
}

func (b *Bot) UpdateQuestion(_ context.Context, q store.Question) error {
	if err := b.editCard(q.MessageID, questionEmbed(q), questionComponents(q)); err != nil {
		return fmt.Errorf("edit question: %w", err)
	}
	return nil
}

func (b *Bot) answerQuestion(i *discordgo.InteractionCreate, id, choice int) {
	if err := b.agent.Answer(b.ctx, id, i.Message.ID, choice); err != nil {
		b.respondEphemeral(i, err.Error())
		return
	}
	b.deferUpdate(i)
	go b.agent.SyncQuestions(b.ctx)
}

func (b *Bot) Send(_ context.Context, channelID, replyTo, text string) error {
	to := b.to(channelID)
	var errs []error
	for n, chunk := range SplitMessage(text, 1900) {
		send := &discordgo.MessageSend{Content: chunk, AllowedMentions: noMentions}
		if n == 0 && replyTo != "" {
			send.Reference = &discordgo.MessageReference{MessageID: replyTo, ChannelID: to, FailIfNotExists: new(false)}
		}
		if _, err := b.s.ChannelMessageSendComplex(to, send); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (b *Bot) Ack(_ context.Context, channelID, messageID string) error {
	return b.s.MessageReactionAdd(b.to(channelID), messageID, "👀")
}

func (b *Bot) Typing(ctx context.Context, channelID string) error {
	return b.s.ChannelTyping(b.to(channelID), discordgo.WithContext(ctx))
}

func (b *Bot) Before(ctx context.Context, channelID, messageID string, limit int) ([]store.Event, error) {
	ch, err := b.channel(channelID)
	if err != nil {
		return nil, err
	}
	evs, err := b.messages(ctx, ch, min(limit*beforeOverfetch, 100), messageID, "")
	if err != nil {
		return nil, err
	}
	return b.lastRead(evs, limit), nil
}

const beforeOverfetch = 4

func (b *Bot) lastRead(evs []store.Event, limit int) []store.Event {
	evs = slices.DeleteFunc(evs, func(ev store.Event) bool { return b.ignored(ev.AuthorID) })
	return evs[max(len(evs)-limit, 0):]
}

func (b *Bot) messages(ctx context.Context, ch *discordgo.Channel, limit int, before, around string) ([]store.Event, error) {
	msgs, err := b.s.ChannelMessages(ch.ID, limit, before, "", around, discordgo.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("messages in %s: %w", ch.ID, err)
	}
	return b.events(msgs, ch), nil
}

func (b *Bot) to(channelID string) string {
	if channelID == "" {
		return b.dm
	}
	return channelID
}

func (b *Bot) AskPermission(ctx context.Context, req permission.Request) (permission.Decision, error) {
	key := strconv.FormatInt(time.Now().UnixNano(), 36)
	answer := make(chan permission.Decision, 1)
	b.permMu.Lock()
	b.perms[key] = answer
	b.permMu.Unlock()
	defer func() {
		b.permMu.Lock()
		delete(b.perms, key)
		b.permMu.Unlock()
	}()
	embed, files := permissionMessage(req)
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      permissionComponents(key),
		Files:           files,
		AllowedMentions: noMentions,
	})
	if err != nil {
		return permission.Decision{}, fmt.Errorf("post permission request: %w", err)
	}
	var d permission.Decision
	select {
	case d = <-answer:
	case <-ctx.Done():
		d = permission.Decision{Message: "時間内にオーナーの答えがありませんでした"}
	}
	embed.Footer = &discordgo.MessageEmbedFooter{Text: permissionResult(d, ctx.Err() != nil)}
	embeds := []*discordgo.MessageEmbed{embed}
	comps := []discordgo.MessageComponent{}
	if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msg.ID, Channel: b.dm, Embeds: &embeds, Components: &comps}); err != nil {
		b.log.Warn("edit permission request", "err", err)
	}
	return d, nil
}

func (b *Bot) answerPermission(key string, allow bool) bool {
	b.permMu.Lock()
	answer, ok := b.perms[key]
	b.permMu.Unlock()
	if !ok {
		return false
	}
	select {
	case answer <- permission.Decision{Allow: allow}:
	default:
	}
	return true
}

func customID(id int, act agent.Action) string {
	return fmt.Sprintf("item:%d:%s", id, act)
}

func parseCustomID(s string) (int, agent.Action, bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || parts[0] != "item" {
		return 0, "", false
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, "", false
	}
	act := agent.Action(parts[2])
	switch act {
	case agent.ActionApprove, agent.ActionReject, agent.ActionAck, agent.ActionDismiss:
		return id, act, true
	}
	return 0, "", false
}

func containsAny(list, ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(list, id) })
}

const discordEpoch = 1420070400000

func snowflakeAt(t time.Time) string {
	return strconv.FormatInt((t.UnixMilli()-discordEpoch)<<22, 10)
}
