package assistant

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type Person struct {
	ID       string
	Name     string
	Username string
	Bot      bool
}

var ErrNotInServer = errors.New("サーバーにいません")

type Proposal struct {
	Key    string
	Person Person
	Remove bool
	Effect string
	Result string
}

var ErrProposalClosed = errors.New("この提案は、もう答えたか、古くなっています。変えるなら、もう一度頼んでください。")

type proposals struct {
	offering sync.Mutex

	mu     sync.Mutex
	latest map[string]Proposal
}

func (p *proposals) open(n Proposal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.latest == nil {
		p.latest = map[string]Proposal{}
	}
	p.latest[n.Person.ID] = n
}

func (p *proposals) settle(key string, apply func(Proposal)) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, c := range p.latest {
		if c.Key == key {
			delete(p.latest, id)
			apply(c)
			return true
		}
	}
	return false
}

type roster struct {
	cfg   config.Roster
	st    *store.Store
	chat  Chat
	log   *slog.Logger
	start func(fn func())
	send  func(ctx context.Context, to talk.Place, replyTo, text string)

	proposals proposals
}

func (r *roster) isMember(userID string) bool {
	var member, changed bool
	r.st.View(func(s store.State) { member, changed = s.MemberChanges[userID] })
	if changed {
		return member
	}
	return r.configured(userID)
}

func (r *roster) configured(userID string) bool {
	return slices.Contains(r.cfg.MemberIDs, userID)
}

func (r *roster) save(userID string, member bool) error {
	var old map[string]bool
	err := r.st.Update(func(s *store.State) bool {
		old = maps.Clone(s.MemberChanges)
		if member == r.configured(userID) {
			delete(s.MemberChanges, userID)
			return true
		}
		if s.MemberChanges == nil {
			s.MemberChanges = map[string]bool{}
		}
		s.MemberChanges[userID] = member
		return true
	})
	if err != nil {
		_ = r.st.Update(func(s *store.State) bool {
			s.MemberChanges = old
			return true
		})
		return fmt.Errorf("保存できませんでした: %w", err)
	}
	return nil
}

func (a *Assistant) IsMember(userID string) bool { return a.settings.roster.isMember(userID) }

func (r *roster) proposeAdding(ctx context.Context, t *turn, args query.MemberArgs) (string, error) {
	return r.propose(ctx, t, args.UserID, false)
}

func (r *roster) proposeRemoving(ctx context.Context, t *turn, args query.MemberArgs) (string, error) {
	return r.propose(ctx, t, args.UserID, true)
}

func (r *roster) propose(ctx context.Context, t *turn, userID string, remove bool) (string, error) {
	if talking, _ := t.now(); talking != inDM {
		return "", errors.New("運営メンバーを変える提案を出せるのは、オーナーとの DM の会話中だけです")
	}
	if !config.IsUserID(userID) {
		return "", fmt.Errorf("user ID ではありません: %q", userID)
	}
	if userID == r.cfg.OwnerID {
		return "", errors.New("オーナー自身は、運営メンバーに足すことも外すこともできません")
	}
	if r.isMember(userID) != remove {
		if remove {
			return "", errors.New("運営メンバーではないので、外せません")
		}
		return "", errors.New("もう運営メンバーです")
	}
	person, err := r.chat.LookUpPerson(ctx, userID)
	if remove && errors.Is(err, ErrNotInServer) {
		person, err = Person{ID: userID, Name: "サーバーにいない人", Username: "（分かりません）"}, nil
	}
	if err != nil {
		return "", fmt.Errorf("提案を出しませんでした: %w", err)
	}
	if person.Bot && !remove {
		return "", errors.New("bot は運営メンバーにできません")
	}
	p := Proposal{Key: rand.Text(), Person: person, Remove: remove, Effect: r.effectOf(remove)}
	r.proposals.offering.Lock()
	defer r.proposals.offering.Unlock()
	r.proposals.open(p)
	if err := r.chat.PostProposal(ctx, p); err != nil {
		return "", fmt.Errorf("提案を出せませんでした: %w", err)
	}
	return "オーナーの DM に、ボタン付きで提案を出しました。まだ変わっていません。オーナーがボタンを押したときだけ変わります。押されたかどうかは、この会話には届きません。返事に user ID や設定ファイルの直し方を書かないでください。", nil
}

func (r *roster) effectOf(remove bool) string {
	switch {
	case !remove:
		return "足すと、チャンネルでメンションされたときに、危険なものを除いて、あなたの依頼と同じ道具と権限モードで動きます。"
	case r.cfg.GuestsAnswered:
		return "外すと、チャンネルでメンションされても、発言の読み取りと検索だけで答えます。"
	}
	return "外すと、チャンネルでメンションされても、返事をしません。"
}

func (a *Assistant) DecideMember(untilStop context.Context, messageID, key string, accept bool) error {
	return a.settings.roster.decide(untilStop, messageID, key, accept)
}

func (r *roster) decide(untilStop context.Context, messageID, key string, accept bool) error {
	ctx := context.WithoutCancel(untilStop)
	var decided Proposal
	if !r.proposals.settle(key, func(p Proposal) {
		p.Result = r.apply(p, accept)
		decided = p
	}) {
		return ErrProposalClosed
	}
	r.start(func() {
		if err := r.chat.UpdateProposal(ctx, messageID, decided); err != nil {
			r.log.Error("update proposal", "err", err)
			r.send(ctx, talk.OwnerDM, "", fmt.Sprintf("<@%[1]s>（%[1]s）: %[2]s", decided.Person.ID, decided.Result))
		}
	})
	return nil
}

func (r *roster) apply(p Proposal, accept bool) string {
	if !accept {
		return "変えませんでした。"
	}
	if err := r.save(p.Person.ID, !p.Remove); err != nil {
		r.log.Error("change members", "user", p.Person.ID, "remove", p.Remove, "err", err)
		return "変えませんでした。元のままです。\n" + err.Error()
	}
	r.log.Info("change members", "user", p.Person.ID, "remove", p.Remove)
	if p.Remove {
		return "運営メンバーから外しました。次の依頼から効きます。"
	}
	return "運営メンバーに足しました。次の依頼から効きます。"
}

type memberView struct {
	UserID  string `json:"user_id"`
	Name    string `json:"name,omitempty"`
	Source  string `json:"source"`
	Problem string `json:"problem,omitempty"`
}

type memberList struct {
	Members []memberView `json:"members"`
	Removed []memberView `json:"removed,omitempty"`
}

const (
	fromConfig = "config.yaml"
	fromDM     = "DM のボタン"
)

const membersInChannel = "チャンネルの会話と、終わった作業からは、運営メンバーを見られません（返事をほかの人も読むため）"

func (r *roster) list(ctx context.Context, _ *turn, _ struct{}) (string, error) {
	var changes map[string]bool
	r.st.View(func(s store.State) { changes = s.MemberChanges })
	list := memberList{Members: []memberView{}}
	for _, id := range r.cfg.MemberIDs {
		member, changed := changes[id]
		switch {
		case !changed:
			list.Members = append(list.Members, r.view(ctx, id, fromConfig))
		case !member:
			list.Removed = append(list.Removed, r.view(ctx, id, fromDM))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(changes)) {
		if changes[id] {
			list.Members = append(list.Members, r.view(ctx, id, fromDM))
		}
	}
	return prompt.WrapExternal(list), nil
}

func (r *roster) view(ctx context.Context, userID, source string) memberView {
	v := memberView{UserID: userID, Source: source}
	person, err := r.chat.LookUpPerson(ctx, userID)
	if err != nil {
		v.Problem = err.Error()
	}
	v.Name = person.Name
	return v
}

type personView struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Bot      bool   `json:"bot,omitempty"`
	Member   bool   `json:"member"`
}

func (r *roster) findPeople(ctx context.Context, _ *turn, args query.FindArgs) (string, error) {
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return "", errors.New("探す名前がありません")
	}
	people, err := r.chat.FindPeople(ctx, name)
	if err != nil {
		return "", err
	}
	if len(people) == 0 {
		return "見つかりません。名前の始まりを変えて探すか、その人の発言を fetch で読み、author_id を使ってください。", nil
	}
	views := make([]personView, len(people))
	for i, p := range people {
		views[i] = personView{UserID: p.ID, Name: p.Name, Username: p.Username, Bot: p.Bot, Member: r.isMember(p.ID)}
	}
	return prompt.WrapExternal(views), nil
}
