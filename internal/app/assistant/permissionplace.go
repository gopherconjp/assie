package assistant

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

var ownerOnlyWords = []string{
	store.FileName, "notes.md", "routines.yaml", "principles.md",
	"claude.md", "agents.md", ".mcp.json", ".claude", "launchagents", "/hooks/", ".zshrc", ".zprofile", ".zshenv", ".bashrc", ".bash_profile", ".profile", ".gitconfig",
	"credential", "_token", "auth token", "keychain", "printenv", "security find", "security dump",
	"launchctl", "osascript", "crontab", "sudo", "pkill", "killall", "kill -",
	"--admin", "--force",
}

const ghOptions = `(?: --?\S+(?: [^\s-]\S*)?)*`

var ownerOnlyGH = regexp.MustCompile(`\bgh` + ghOptions + ` (?:api\b|pr` + ghOptions + ` merge\b|release` + ghOptions + ` (?:create|edit|upload|delete)\b)`)

func (a *Assistant) PermissionPlace(turnKey, tool string, input []byte) (to talk.Place, requestID string) {
	t := a.turns.of(turnKey)
	place := t.request.Place
	if t.key != turnKey || place.Guest() || t.request.ID == "" || !slices.Contains(a.cfg.Discord.MemberIDs, place.Member()) || a.onlyOwnerAllows(tool, input) {
		return talk.OwnerDM, ""
	}
	return place, t.request.ID
}

func (a *Assistant) onlyOwnerAllows(tool string, input []byte) bool {
	if !slices.Contains(memberTools, tool) {
		return true
	}
	var decoded any
	if err := json.Unmarshal(input, &decoded); err != nil {
		return true
	}
	raw := strings.Join(texts(decoded), "\n")
	return a.showsAccount(raw) || a.touchesOwnerOnly(raw) || a.ownerAsksFirst(tool, raw)
}

func (a *Assistant) showsAccount(text string) bool {
	return a.accountHider(talk.Place{})(text) != text
}

var spaces = regexp.MustCompile(`(?:\\\n|\s)+`)

func (a *Assistant) touchesOwnerOnly(raw string) bool {
	text := spaces.ReplaceAllString(strings.ToLower(raw), " ")
	words := append(slices.Clone(ownerOnlyWords), fromHome(a.cfg.StateDir))
	if a.cfg.Path != "" {
		words = append(words, fromHome(filepath.Dir(a.cfg.Path)))
	}
	for _, path := range slices.Concat(secretFiles, movedSecretFiles()) {
		words = append(words, secretWord(path))
	}
	return ownerOnlyGH.MatchString(text) || slices.ContainsFunc(words, func(word string) bool { return strings.Contains(text, strings.ToLower(word)) })
}

func secretWord(rule string) string {
	word := strings.TrimPrefix(strings.TrimPrefix(rule, "//**"), "~")
	word = strings.TrimSuffix(strings.TrimRight(word, "*"), "/")
	if strings.HasPrefix(word, "//") || strings.HasPrefix(word, "/.") {
		return word[1:]
	}
	return word
}

func fromHome(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return dir
	}
	if rel, ok := strings.CutPrefix(dir, home+string(filepath.Separator)); ok {
		return rel
	}
	return dir
}

func (a *Assistant) ownerAsksFirst(tool, text string) bool {
	rules, err := claude.AskRules(a.cfg.Claude.Workdir)
	if err != nil {
		a.log.Warn("the owner's ask rules are unknown, so the owner is asked", "err", err)
		return true
	}
	return slices.ContainsFunc(rules, func(rule string) bool {
		name, pattern, limited := strings.Cut(strings.TrimSuffix(rule, ")"), "(")
		if name != tool {
			return false
		}
		return !limited || tool != "Bash" || matchesInside(pattern, text)
	})
}

func matchesInside(pattern, text string) bool {
	pattern = strings.TrimRight(pattern, ":* ")
	quoted := strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, `.*`)
	return regexp.MustCompile(`(?s)` + quoted).MatchString(spaces.ReplaceAllString(text, " "))
}

func texts(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, texts(e)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, e := range v {
			out = append(out, texts(e)...)
		}
		return out
	}
	return nil
}
