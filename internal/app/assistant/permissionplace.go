package assistant

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

var ownerOnlyWords = []string{
	store.FileName, "notes.md", "routines.yaml", "principles.md",
	"claude.md", "claude.local.md", "agents.md", ".mcp.json", ".claude", "launchagents", "/hooks/", ".git/config", "core.hookspath", ".zshrc", ".zprofile", ".zshenv", ".bashrc", ".bash_profile", ".profile", ".gitconfig", ".env",
	"credential", "_token", "auth token", "keychain", "printenv", "security find", "security dump",
	"launchctl", "osascript", "crontab", "sudo", "pkill", "killall",
	"--admin", "--force",
	"gh_config_dir", "xdg_config_home", "claude_config_dir", "claude_code_tmpdir", strings.ToLower(config.StateDirEnv),
}

var ownerOnlyCommands = []string{"gh api", "gh pr merge", "gh release create", "gh release edit", "gh release upload", "kill"}

func (a *Assistant) PermissionPlace(turnKey, tool string, input []byte) (to talk.Place, requestID string) {
	t := a.talks.turns.of(turnKey)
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
	text := spaces.ReplaceAllString(raw, " ")
	return a.showsAccount(raw) || a.touchesOwnerOnly(tool, text) || tool == "Bash" && a.runsOwnerOnly(text) || a.ownerAsksFirst(tool, text)
}

func (a *Assistant) showsAccount(text string) bool {
	return a.talks.accountHider(talk.Place{})(text) != text
}

var spaces = regexp.MustCompile(`(?:\\\n|\s)+`)

func (a *Assistant) touchesOwnerOnly(tool, text string) bool {
	private, err := a.privatePlaces()
	if err != nil {
		a.log.Warn("the owner's private places are unknown, so the owner is asked", "err", err)
		return true
	}
	lower := strings.ToLower(text)
	return slices.ContainsFunc(ownerOnlyWords, func(word string) bool { return strings.Contains(lower, word) }) ||
		slices.ContainsFunc(private, func(place string) bool { return touches(tool, lower, place) })
}

func (a *Assistant) privatePlaces() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	claudeDir, err := claude.ConfigDir()
	if err != nil {
		return nil, err
	}
	places := append([]string{a.cfg.StateDir, claudeDir}, sharedTemp()...)
	if a.cfg.Path != "" {
		places = append(places, filepath.Dir(a.cfg.Path))
	}
	for _, rule := range slices.Concat(secretFiles, movedSecretFiles()) {
		if place := placeOf(rule, home); place != "" {
			places = append(places, place)
		}
	}
	return places, nil
}

func placeOf(rule, home string) string {
	place, _, _ := strings.Cut(rule, "*")
	if rest, ok := strings.CutPrefix(place, "~"); ok {
		place = home + rest
	}
	if strings.HasPrefix(place, "//") {
		place = place[1:]
	}
	return strings.TrimSuffix(place, "/")
}

var readingTools = []string{"Read", "Grep", "Glob", "Bash"}

func touches(tool, lower, place string) bool {
	home, _ := os.UserHomeDir()
	home, place = strings.ToLower(home), strings.ToLower(place)
	word := place
	if rest, ok := strings.CutPrefix(place, home+"/"); ok && home != "" {
		word = "/" + rest
		if strings.HasPrefix(rest, ".") {
			word = rest
		}
	}
	return strings.Contains(lower, word) || slices.Contains(readingTools, tool) && slices.ContainsFunc(paths(lower, home), func(path string) bool {
		return strings.HasPrefix(place+"/", strings.TrimSuffix(path, "/")+"/")
	})
}

func paths(lower, home string) []string {
	var found []string
	for _, word := range strings.FieldsFunc(strings.NewReplacer("${home}", home, "$home", home).Replace(lower), func(r rune) bool {
		return strings.ContainsRune(" \t\n;&|()<>'\"`=,:{}", r)
	}) {
		if rest, ok := strings.CutPrefix(word, "~"); ok && (rest == "" || rest[0] == '/') {
			word = home + rest
		}
		if word = strings.TrimRight(word, "*"); strings.HasPrefix(word, "/") && !strings.HasPrefix(word, "//") {
			found = append(found, filepath.Clean(word))
		}
	}
	return found
}

func (a *Assistant) runsOwnerOnly(text string) bool {
	return slices.ContainsFunc(slices.Concat(ownerOnlyCommands, a.deniedCommands()), func(command string) bool {
		return commandPattern(command).MatchString(text)
	})
}

const (
	commandStart   = "(?:^|[\\s;&|()/'\"`{=])"
	commandEnd     = "(?:$|[\\s;&|()<>'\"`}])"
	commandOptions = `(?: --?\S+(?: [^\s-]\S*)?)*`
)

func commandPattern(command string) *regexp.Regexp {
	end := commandEnd
	if prefix, ok := strings.CutSuffix(command, "*"); ok && !strings.HasSuffix(prefix, " ") && !strings.HasSuffix(prefix, ":") {
		end = ""
	}
	name, args, _ := strings.Cut(strings.TrimRight(command, ":* "), " ")
	words := strings.Fields(strings.ReplaceAll(regexp.QuoteMeta(args), `\*`, `.*`))
	between := " "
	name = name[strings.LastIndex(name, "/")+1:]
	if name == "gh" || name == "git" {
		between = commandOptions + " "
	}
	fold := "i"
	if name == "claude" {
		fold = ""
	}
	return regexp.MustCompile("(?s" + fold + ")" + commandStart + strings.Join(append([]string{strings.ReplaceAll(regexp.QuoteMeta(name), `\*`, `.*`)}, words...), between) + end)
}

var sameRights = map[string][]string{"Read": {"Grep", "Glob"}, "Edit": {"Write"}, "Task": {"Agent"}}

func (a *Assistant) ownerAsksFirst(tool, text string) bool {
	rules, err := claude.AskRules(a.cfg.Claude.Workdir)
	if err != nil {
		a.log.Warn("the owner's ask rules are unknown, so the owner is asked", "err", err)
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	return slices.ContainsFunc(rules, func(rule string) bool {
		name, pattern, limited := strings.Cut(strings.TrimSuffix(rule, ")"), "(")
		switch {
		case name == "Bash" && tool == "Bash" && limited:
			return commandPattern(pattern).MatchString(text)
		case name == tool || slices.Contains(sameRights[name], tool):
			return true
		case tool == "Bash" && limited && slices.Contains([]string{"Read", "Edit"}, name):
			return touches(tool, strings.ToLower(text), strings.TrimPrefix(placeOf(pattern, home), "./"))
		}
		return false
	})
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
		return texts(slices.Collect(maps.Values(v)))
	}
	return nil
}
