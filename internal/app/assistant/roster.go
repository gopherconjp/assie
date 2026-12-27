package assistant

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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

	used bool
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
		if c.Key == key && !c.used {
			c.used = true
			p.latest[id] = c
			apply(c)
			return true
		}
	}
	return false
}

func (a *Assistant) IsMember(userID string) bool {
	var member, changed bool
	a.st.View(func(s store.State) { member, changed = s.MemberChanges[userID] })
	if changed {
		return member
	}
	return a.configured(userID)
}

func (a *Assistant) configured(userID string) bool {
	return slices.Contains(a.cfg.Discord.MemberIDs, userID)
}

func (a *Assistant) saveMember(userID string, member bool) error {
	var old map[string]bool
	err := a.st.Update(func(s *store.State) bool {
		old = maps.Clone(s.MemberChanges)
		if member == a.configured(userID) {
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
		_ = a.st.Update(func(s *store.State) bool {
			s.MemberChanges = old
			return true
		})
		return fmt.Errorf("保存できませんでした: %w", err)
	}
	return nil
}

func (a *Assistant) proposeAdding(ctx context.Context, t *turn, args query.MemberArgs) (string, error) {
	return a.propose(ctx, t, args.UserID, false)
}

func (a *Assistant) proposeRemoving(ctx context.Context, t *turn, args query.MemberArgs) (string, error) {
	return a.propose(ctx, t, args.UserID, true)
}

func (a *Assistant) propose(ctx context.Context, t *turn, userID string, remove bool) (string, error) {
	if talking, _ := t.now(); talking != inDM {
		return "", errors.New("運営メンバーを変える提案を出せるのは、オーナーとの DM の会話中だけです")
	}
	if !config.IsUserID(userID) {
		return "", fmt.Errorf("user ID ではありません: %q", userID)
	}
	if userID == a.cfg.Discord.OwnerID {
		return "", errors.New("オーナー自身は、運営メンバーに足すことも外すこともできません")
	}
	if a.IsMember(userID) != remove {
		if remove {
			return "", errors.New("運営メンバーではないので、外せません")
		}
		return "", errors.New("もう運営メンバーです")
	}
	person, err := a.chat.LookUpPerson(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("提案を出しませんでした: %w", err)
	}
	if person.Bot {
		return "", errors.New("bot は運営メンバーにできません")
	}
	p := Proposal{Key: rand.Text(), Person: person, Remove: remove, Effect: a.effectOf(remove)}
	a.proposals.offering.Lock()
	defer a.proposals.offering.Unlock()
	a.proposals.open(p)
	if err := a.chat.PostProposal(ctx, p); err != nil {
		return "", fmt.Errorf("提案を出せませんでした: %w", err)
	}
	return "オーナーの DM に、ボタン付きで提案を出しました。まだ変わっていません。オーナーがボタンを押したときだけ変わります。押されたかどうかは、この会話には届きません。返事に user ID や設定ファイルの直し方を書かないでください。", nil
}

func (a *Assistant) effectOf(remove bool) string {
	switch {
	case !remove:
		return "足すと、チャンネルでメンションされたときに、作業ディレクトリのファイルや gh も読んで答えます。読み取りのほかは、あなたに許可を尋ねます。"
	case a.cfg.Discord.Guests.Answered():
		return "外すと、チャンネルでメンションされても、発言の読み取りと検索だけで答えます。"
	}
	return "外すと、チャンネルでメンションされても、返事をしません。"
}

func (a *Assistant) DecideMember(untilStop context.Context, messageID, key string, accept bool) error {
	ctx := context.WithoutCancel(untilStop)
	var decided Proposal
	if !a.proposals.settle(key, func(p Proposal) {
		p.Result = a.applyProposal(p, accept)
		decided = p
	}) {
		return ErrProposalClosed
	}
	a.Go(func() {
		if err := a.chat.UpdateProposal(ctx, messageID, decided); err != nil {
			a.log.Error("update proposal", "err", err)
			a.send(ctx, talk.OwnerDM, "", fmt.Sprintf("<@%[1]s>（%[1]s）: %[2]s", decided.Person.ID, decided.Result))
		}
	})
	return nil
}

func (a *Assistant) applyProposal(p Proposal, accept bool) string {
	if !accept {
		return "変えませんでした。"
	}
	if err := a.saveMember(p.Person.ID, !p.Remove); err != nil {
		a.log.Error("change members", "user", p.Person.ID, "remove", p.Remove, "err", err)
		return "変えませんでした。元のままです。\n" + err.Error()
	}
	a.log.Info("change members", "user", p.Person.ID, "remove", p.Remove)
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

var errMembersInChannel = errors.New("チャンネルの会話では運営メンバーを見られません（返事をほかの人も読むため）")

func (a *Assistant) listMembers(ctx context.Context, t *turn, _ struct{}) (string, error) {
	if t.readByOthers() {
		return "", errMembersInChannel
	}
	var changes map[string]bool
	a.st.View(func(s store.State) { changes = s.MemberChanges })
	list := memberList{Members: []memberView{}}
	for _, id := range a.cfg.Discord.MemberIDs {
		if member, changed := changes[id]; changed && !member {
			list.Removed = append(list.Removed, a.viewMember(ctx, id, fromDM))
			continue
		}
		list.Members = append(list.Members, a.viewMember(ctx, id, fromConfig))
	}
	for _, id := range slices.Sorted(maps.Keys(changes)) {
		if changes[id] && !a.configured(id) {
			list.Members = append(list.Members, a.viewMember(ctx, id, fromDM))
		}
	}
	return prompt.WrapExternal(list), nil
}

func (a *Assistant) viewMember(ctx context.Context, userID, source string) memberView {
	v := memberView{UserID: userID, Source: source}
	person, err := a.chat.LookUpPerson(ctx, userID)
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

func (a *Assistant) findPeople(ctx context.Context, t *turn, args query.FindArgs) (string, error) {
	if t.readByOthers() {
		return "", errMembersInChannel
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return "", errors.New("探す名前がありません")
	}
	people, err := a.chat.FindPeople(ctx, name)
	if err != nil {
		return "", err
	}
	if len(people) == 0 {
		return "見つかりません。名前の始まりを変えて探すか、その人の発言を fetch で読み、author_id を使ってください。", nil
	}
	views := make([]personView, len(people))
	for i, p := range people {
		views[i] = personView{UserID: p.ID, Name: p.Name, Username: p.Username, Bot: p.Bot, Member: a.IsMember(p.ID)}
	}
	return prompt.WrapExternal(views), nil
}
