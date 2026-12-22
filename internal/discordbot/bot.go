// Package discordbot は Discord の gateway と REST を agent につなぐ。
package discordbot

import (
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

// Bot は Discord への接続。agent.Chat を実装する。
type Bot struct {
	cfg   config.Discord
	s     *discordgo.Session
	agent *agent.Agent
	log   *slog.Logger
	ctx   context.Context

	// dm はオーナーとの DM チャンネル。ボードと返事はここに出す。
	dm string
	// ingest は取り込みの列。gateway の発言と Ready での取り込みの指示（nil）を届いた順に1つずつ処理する。
	// 外すと、起動時の取り込みと gateway の発言が競い、カーソルが先に進んで止まっていた間の発言を取りこぼす。
	ingest chan *discordgo.Message
	// roles は bot のサーバーでのロール。ロールへのメンションも bot を呼んだとみなす。
	roles []string

	// permMu と perms は、DM で答えを待っている権限の確認（ボタンの key ごと）。
	permMu sync.Mutex
	perms  map[string]chan permission.Decision
}

// New は token で Discord のセッションを作る（まだ接続しない）。
func New(cfg config.Discord, token string, log *slog.Logger) (*Bot, error) {
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("discord session: %w", err)
	}
	// MessageContent は特権 intent。Developer Portal で有効にしないと本文が空で届く。
	s.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMessages |
		discordgo.IntentsDirectMessages | discordgo.IntentsMessageContent
	// イベントを届いた順に1つずつ処理させる。外すと discordgo はハンドラを goroutine で動かし、
	// 発言や DM の順番が入れ替わる（新しい発言が先に入ると、古い発言はカーソルで弾かれて消える）。
	// ハンドラは重い処理をせず、取り込みは ingest、本体の作業は agent の作業列に渡す。
	s.SyncEvents = true
	return &Bot{cfg: cfg, s: s, log: log, ingest: make(chan *discordgo.Message, 1000), perms: map[string]chan permission.Decision{}}, nil
}

// Start は agent をつなぎ、gateway に接続する。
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

// ingestLoop は取り込みの列を順に処理する。取り込みの指示が来たら、カーソルから今までの発言を取り込んでから、
// 後ろに並んだ gateway の発言に進む。取り込み済みの発言はカーソルで弾かれる。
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

// Close は gateway を切る。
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

// backfill は止まっていた間の発言を、チャンネルごとのカーソルから取り込む。
func (b *Bot) backfill() {
	chans, names, err := b.watchedChannels()
	if err != nil {
		b.log.Error("list channels", "err", err)
		return
	}
	lastSeen := b.agent.LastSeen()
	for _, ch := range chans {
		if err := b.backfillChannel(ch, names[ch.ParentID], lastSeen); err != nil {
			b.log.Debug("backfill", "channel", ch.Name, "err", err)
		}
	}
	b.log.Info("backfill done", "channels", len(chans))
}

// maxBackfillPages は1チャンネルで遡るページ数（100件ずつ）。長く止まっていたときは新しい側だけを取り込む。
const maxBackfillPages = 5

// backfillChannel は ch のカーソルから取り込む。parent はスレッドの親チャンネルの名前、
// lastSeen はどこかのチャンネルで最後に取り込んだ発言の ID。
func (b *Bot) backfillChannel(ch *discordgo.Channel, parent, lastSeen string) error {
	after := b.agent.Cursor(ch.ID)
	if after == "" && lastSeen != "" {
		// 止まっていた間に見えるようになったチャンネル・スレッドは、最後に見た時点（作られたのが後ならそこ）から取り込む。
		after = lastSeen
		if agent.SnowflakeLess(after, ch.ID) {
			after = ch.ID
		}
	}
	if after == "" {
		if b.cfg.BackfillHours <= 0 {
			// 初回は遡らない。最新の発言にカーソルを合わせ、起動後の発言から見る。
			if ch.LastMessageID != "" {
				return b.agent.SetCursor(ch.ID, ch.LastMessageID)
			}
			return nil
		}
		after = snowflakeAt(time.Now().Add(-time.Duration(b.cfg.BackfillHours) * time.Hour))
	}
	if !agent.SnowflakeLess(after, ch.LastMessageID) {
		return nil // 新しい発言はない
	}
	// 新しい側から after まで遡る。
	var got []*discordgo.Message
	before := ""
	for range maxBackfillPages {
		msgs, err := b.s.ChannelMessages(ch.ID, 100, before, "", "")
		if err != nil {
			return err
		}
		reached := len(msgs) < 100
		for _, m := range msgs {
			if agent.SnowflakeLess(after, m.ID) {
				got = append(got, m)
			} else {
				reached = true
			}
		}
		if reached {
			break
		}
		before = msgs[len(msgs)-1].ID
	}
	slices.SortFunc(got, func(x, y *discordgo.Message) int {
		if agent.SnowflakeLess(x.ID, y.ID) {
			return -1
		}
		return 1
	})
	var evs []store.Event
	for _, m := range got {
		if ev, ok := b.event(m, ch, parent); ok {
			evs = append(evs, ev)
		}
	}
	return b.agent.Enqueue(evs...)
}

// watchedChannels は見張るチャンネルと進行中のスレッド、それにチャンネル ID から名前への表を返す。
func (b *Bot) watchedChannels() ([]*discordgo.Channel, map[string]string, error) {
	// Ready の時点では State にチャンネルがまだ無いので、REST で取る。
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

// parentID はスレッドの親チャンネルの ID を返す。スレッドでなければ空。
func parentID(ch *discordgo.Channel) string {
	if ch.IsThread() {
		return ch.ParentID
	}
	return ""
}

// watched は ch（スレッドなら親も）が見張る対象かを返す。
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
		if m.Author.ID == b.cfg.OwnerID {
			b.converse(agent.Msg{ID: m.ID, Text: m.Content, ReplyTo: b.replied(m.Message)})
		}
		return
	}
	if m.GuildID != b.cfg.GuildID {
		return
	}
	// チャンネルでオーナーに呼ばれたら、そのチャンネルで返す依頼として扱う（ボードの材料には入れない）。
	if m.Author.ID == b.cfg.OwnerID && b.mentioned(m.Message) {
		b.converse(b.channelMsg(m.Message))
		return
	}
	b.ingest <- m.Message
}

func (b *Bot) converse(m agent.Msg) {
	if err := b.agent.Converse(b.ctx, m); err != nil {
		b.log.Error("converse", "err", err)
	}
}

// mentioned は m が bot（または bot のロール）をメンションしているかを返す。
func (b *Bot) mentioned(m *discordgo.Message) bool {
	self := b.s.State.User.ID
	return slices.ContainsFunc(m.Mentions, func(u *discordgo.User) bool { return u.ID == self }) ||
		containsAny(b.roles, m.MentionRoles)
}

// channelMsg はチャンネルでの依頼に、返信先とチャンネルの直近の発言を添える。
func (b *Bot) channelMsg(m *discordgo.Message) agent.Msg {
	text := m.Content
	for _, id := range append([]string{b.s.State.User.ID}, b.roles...) {
		for _, form := range []string{"<@" + id + ">", "<@!" + id + ">", "<@&" + id + ">"} {
			text = strings.ReplaceAll(text, form, "")
		}
	}
	msg := agent.Msg{ChannelID: m.ChannelID, ID: m.ID, Text: strings.TrimSpace(text), ReplyTo: b.replied(m)}
	ch, err := b.channel(m.ChannelID)
	if err != nil {
		b.log.Warn("channel", "err", err)
		return msg
	}
	recent, err := b.s.ChannelMessages(m.ChannelID, 20, m.ID, "", "")
	if err != nil {
		b.log.Warn("recent messages", "err", err)
		return msg
	}
	msg.Recent = b.events(recent, ch, b.parentName(ch))
	return msg
}

// replied はオーナーが返信した先の発言を返す。返信でなければ nil。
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

// events は新しい順に返る ChannelMessages の結果を、古い順の store.Event にする（絞り込みはしない）。
func (b *Bot) events(msgs []*discordgo.Message, ch *discordgo.Channel, parent string) []store.Event {
	var evs []store.Event
	for _, m := range slices.Backward(msgs) {
		if m.Author != nil {
			evs = append(evs, b.toEvent(m, ch, parent))
		}
	}
	return evs
}

// enqueue は gateway から届いた発言を取り込む。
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

// event は見張る対象の発言を store.Event にする。自分・無視する人・見張らないチャンネルの発言は false。
func (b *Bot) event(m *discordgo.Message, ch *discordgo.Channel, parent string) (store.Event, bool) {
	if m.Author == nil || m.Author.ID == b.s.State.User.ID || slices.Contains(b.cfg.IgnoreAuthors, m.Author.ID) || !b.watched(ch) {
		return store.Event{}, false
	}
	return b.toEvent(m, ch, parent), true
}

// toEvent は発言を store.Event にする。スレッドを始めた発言には、そのスレッドを書き添える。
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
		id, act, ok := parseCustomID(i.MessageComponentData().CustomID)
		if !ok {
			return
		}
		if act == agent.ActionReject {
			b.askReason(i, id)
			return
		}
		b.deferUpdate(i)
		b.decide(id, act, "")
	case discordgo.InteractionModalSubmit:
		data := i.ModalSubmitData()
		id, act, ok := parseCustomID(data.CustomID)
		if !ok {
			return
		}
		b.deferUpdate(i)
		b.decide(id, act, modalValue(data))
	default:
	}
}

func (b *Bot) decide(id int, act agent.Action, reason string) {
	if err := b.agent.Decide(b.ctx, id, act, reason); err != nil {
		b.log.Warn("decide", "id", id, "action", act, "err", err)
	}
}

func (b *Bot) deferUpdate(i *discordgo.InteractionCreate) {
	// 3 秒以内に応答しないとボタンが「失敗」になるので、先に受け取りだけ返す。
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

// noMentions は送る文に含まれる @ で誰かを呼ばないようにする。
var noMentions = &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}

// PostItem は agent.Chat の実装。
func (b *Bot) PostItem(_ context.Context, it store.Item) (string, error) {
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{itemEmbed(it)},
		Components:      itemComponents(it),
		AllowedMentions: noMentions,
	})
	if err != nil {
		return "", fmt.Errorf("post item: %w", err)
	}
	return msg.ID, nil
}

// UpdateItem は agent.Chat の実装。
func (b *Bot) UpdateItem(_ context.Context, it store.Item) error {
	embeds := []*discordgo.MessageEmbed{itemEmbed(it)}
	comps := itemComponents(it)
	_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{
		ID: it.MessageID, Channel: b.dm, Embeds: &embeds, Components: &comps,
	})
	if err != nil {
		return fmt.Errorf("edit item: %w", err)
	}
	return nil
}

// Send は agent.Chat の実装。2000 字を超える文は分けて送る。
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

// Ack は agent.Chat の実装。
func (b *Bot) Ack(_ context.Context, channelID, messageID string) error {
	return b.s.MessageReactionAdd(b.to(channelID), messageID, "👀")
}

// to は送り先のチャンネル。空ならオーナーとの DM。
func (b *Bot) to(channelID string) string {
	if channelID == "" {
		return b.dm
	}
	return channelID
}

// AskPermission は permission.Asker の実装。DM に許可・拒否のボタンを出し、押されるか ctx が終わるまで待つ。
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
	embed := permissionEmbed(req)
	msg, err := b.s.ChannelMessageSendComplex(b.dm, &discordgo.MessageSend{
		Embeds:          []*discordgo.MessageEmbed{embed},
		Components:      permissionComponents(key),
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

// answerPermission は権限の確認のボタンの答えを、待っている AskPermission に渡す。待っていなければ false。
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

// discordEpoch は snowflake の起点（2015-01-01T00:00:00Z の Unix ミリ秒）。
const discordEpoch = 1420070400000

func snowflakeAt(t time.Time) string {
	return strconv.FormatInt((t.UnixMilli()-discordEpoch)<<22, 10)
}
