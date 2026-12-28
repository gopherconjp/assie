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
	"claude.md", "claude.local.md", "agents.md", ".mcp.json", ".claude", "launchagents", "hooks/", "git/config", "core.hookspath", ".zshrc", ".zprofile", ".zshenv", ".bashrc", ".bash_profile", ".profile", ".gitconfig", ".env",
	"credential", "_token", "auth token", "keychain", "printenv", "security find", "security dump",
	"launchctl", "osascript", "crontab", "sudo", "pkill", "killall",
	"--admin", "--force",
	"gh_config_dir", "xdg_config_home", "claude_config_dir", "claude_code_tmpdir", strings.ToLower(config.StateDirEnv),
}

var ownerOnlyCommands = []string{
	"gh api", "gh pr merge", "gh pr review", "gh workflow run", "gh release create", "gh release edit", "gh release upload", "kill", "git config",
	"git push * main", "git push *:main", "git push * master", "git push *:master",
	"git push *refs/*", "git push *--tags*", "git push *--follow-tags*", "git push *--all*",
}

func versionPushes() []string {
	var pushes []string
	for _, digit := range "0123456789" {
		pushes = append(pushes, "git push * v"+string(digit)+"*")
	}
	return pushes
}

func (a *Assistant) PermissionPlace(turnKey, tool string, input []byte) (to talk.Place, requestID string) {
	t, ok := a.talks.turns.find(turnKey)
	if !ok || t.request.Place.Guest() || t.request.ID == "" || !a.IsMember(t.member()) || a.onlyOwnerAllows(tool, input) {
		return talk.OwnerDM, ""
	}
	return t.request.Place, t.request.ID
}

func (a *Assistant) onlyOwnerAllows(tool string, input []byte) bool {
	if !slices.Contains(memberTools, tool) {
		return true
	}
	var decoded any
	if err := json.Unmarshal(input, &decoded); err != nil {
		return true
	}
	g, err := a.newGuard()
	if err != nil {
		a.log.Warn("what only the owner may allow is unknown, so the owner is asked", "err", err)
		return true
	}
	raw := strings.Join(texts(decoded), "\n")
	return slices.ContainsFunc(slices.Compact([]string{raw, unquote.Replace(raw)}), func(written string) bool {
		in := g.read(tool, spaces.ReplaceAllString(written, " "))
		return a.showsAccount(written) || g.touchesOwnerOnly(in) || g.runsOwnerOnly(in) || g.ownerLimits(in)
	})
}

var unquote = strings.NewReplacer("\\\n", " ", `"`, "", "'", "", `\`, "")

func (a *Assistant) showsAccount(text string) bool {
	return a.talks.accountHider(talk.Place{})(text) != text
}

var spaces = regexp.MustCompile(`(?:\\\n|\s)+`)

type guard struct {
	home, dir string
	private   []string
	commands  []string
	ask, deny []string
	resolved  map[string]string
}

func (a *Assistant) newGuard() (*guard, error) {
	g := &guard{
		dir:      a.cfg.Claude.Workdir,
		commands: slices.Concat(ownerOnlyCommands, versionPushes(), a.deniedCommands()),
		resolved: map[string]string{},
	}
	var err error
	if g.home, err = os.UserHomeDir(); err != nil {
		return nil, err
	}
	if g.private, err = a.privatePlaces(g.home); err != nil {
		return nil, err
	}
	g.ask, g.deny, err = claude.LimitRules(g.dir)
	return g, err
}

func (g *guard) touchesOwnerOnly(in input) bool {
	return slices.ContainsFunc(ownerOnlyWords, func(word string) bool { return strings.Contains(in.lower, word) }) ||
		in.tool == "Bash" && climbsElsewhere(in.text) || slices.ContainsFunc(g.private, in.touches)
}

var (
	changesDirectory = regexp.MustCompile(`(?:^|[\s;&|()])(?:cd|pushd) `)
	climbs           = regexp.MustCompile(`(?:^|[\s/"'=])\.\.(?:$|[\s/"';&|)])`)
)

func climbsElsewhere(text string) bool {
	return changesDirectory.MatchString(text) && climbs.MatchString(text)
}

func (a *Assistant) privatePlaces(home string) ([]string, error) {
	places, err := a.privateDirs()
	if err != nil {
		return nil, err
	}
	if a.cfg.Path != "" {
		places = append(places, filepath.Dir(a.cfg.Path))
	}
	for _, rule := range slices.Concat(secretFiles, movedSecretFiles()) {
		if place := placeOf(rule, home); place != "" {
			places = append(places, place)
		}
	}
	for _, place := range slices.Clone(places) {
		places = append(places, linkedFrom(place)...)
	}
	return places, nil
}

func linkedFrom(place string) []string {
	targets := []string{resolve(place)}
	entries, err := os.ReadDir(place)
	if err != nil {
		return targets
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			targets = append(targets, resolve(filepath.Join(place, entry.Name())))
		}
	}
	return targets
}

func resolve(path string) string {
	for parent := path; ; parent = filepath.Dir(parent) {
		if actual, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.Join(actual, strings.TrimPrefix(path, parent))
		}
		if parent == filepath.Dir(parent) {
			return path
		}
	}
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

type input struct {
	tool, text, lower, home string
	paths                   []string
}

func (g *guard) read(tool, text string) input {
	in := input{tool: tool, text: text, lower: strings.ReplaceAll(strings.ToLower(text), "ſ", "s"), home: strings.ToLower(g.home)}
	found := paths(text, g.home, g.dir)
	slices.Sort(found)
	for _, path := range slices.Compact(found) {
		actual, ok := g.resolved[path]
		if !ok {
			actual = resolve(path)
			g.resolved[path] = actual
		}
		in.paths = append(in.paths, strings.ToLower(path))
		if actual != path {
			in.paths = append(in.paths, strings.ToLower(actual))
		}
	}
	return in
}

func (in input) touches(place string) bool {
	place = strings.ToLower(place)
	word := place
	if rest, ok := strings.CutPrefix(place, in.home+"/"); ok {
		word = "/" + rest
		if strings.HasPrefix(rest, ".") {
			word = rest
		}
	}
	return strings.Contains(in.lower, word) || slices.ContainsFunc(in.paths, func(path string) bool {
		return contains(place, path) || slices.Contains(readingTools, in.tool) && contains(path, place)
	})
}

func contains(dir, path string) bool {
	return strings.HasPrefix(path+"/", strings.TrimSuffix(dir, "/")+"/")
}

var (
	homeVariable = regexp.MustCompile(`(?i)\$(?:home\b|\{home\})`)
	dirVariable  = regexp.MustCompile(`(?i)\$(?:pwd\b|\{pwd\})`)
)

func paths(text, home, dir string) []string {
	text = dirVariable.ReplaceAllLiteralString(homeVariable.ReplaceAllLiteralString(text, home), dir)
	var found []string
	for _, word := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune(" \t\n;&|()<>'\"`=,:{}", r)
	}) {
		if i := strings.IndexAny(word, "/~"); i > 0 && strings.ContainsRune("-@+", rune(word[0])) {
			word = word[i:]
		}
		if strings.Trim(word, "/") == "" && len(word) > 1 {
			continue
		}
		if user, rest, _ := strings.Cut(word, "/"); user == "~" || strings.EqualFold(user, "~"+filepath.Base(home)) {
			word = home + "/" + rest
		}
		if i := strings.IndexAny(word, "*?["); i >= 0 {
			word = word[:strings.LastIndex(word[:i], "/")+1]
		}
		if !strings.HasPrefix(word, "/") {
			word = dir + "/" + word
		}
		found = append(found, filepath.Clean(word))
	}
	return found
}

func (g *guard) runsOwnerOnly(in input) bool {
	return in.tool == "Bash" && slices.ContainsFunc(g.commands, in.runs)
}

func (in input) runs(command string) bool {
	name, args, _ := strings.Cut(strings.TrimRight(command, ":* "), " ")
	literals := strings.FieldsFunc(name[strings.LastIndex(name, "/")+1:]+" "+args, func(r rune) bool { return r == ' ' || r == '*' })
	missing := slices.ContainsFunc(literals, func(literal string) bool { return !strings.Contains(in.lower, strings.ToLower(literal)) })
	return !missing && commandPattern(command).MatchString(in.text)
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
	quoted := strings.ReplaceAll(regexp.QuoteMeta(strings.TrimRight(command, ":* ")), `\*`, `.*`)
	name, args, _ := strings.Cut(quoted, " ")
	between := " "
	name = name[strings.LastIndex(name, "/")+1:]
	if name == "gh" || name == "git" {
		between = commandOptions + " "
	}
	fold := "i"
	if name == "claude" {
		fold = ""
	}
	return regexp.MustCompile("(?s" + fold + ")" + commandStart + strings.Join(append([]string{name}, strings.Fields(args)...), between) + end)
}

var sameRights = map[string][]string{"Read": {"Grep", "Glob"}, "Edit": {"Write"}, "Task": {"Agent"}}

func (g *guard) ownerLimits(in input) bool {
	named := func(rule string) bool {
		name, _, limited := strings.Cut(rule, "(")
		return (name == in.tool || slices.Contains(sameRights[name], in.tool)) && (name != "Bash" || !limited)
	}
	return slices.ContainsFunc(g.ask, named) ||
		in.tool == "Bash" && slices.ContainsFunc(slices.Concat(g.ask, g.deny), func(rule string) bool { return g.coveredBy(rule, in) })
}

func (g *guard) coveredBy(rule string, in input) bool {
	name, pattern, limited := strings.Cut(strings.TrimSuffix(rule, ")"), "(")
	switch {
	case !limited:
		return false
	case name == "Bash":
		return in.runs(pattern)
	case name != "Read" && name != "Edit":
		return false
	}
	place := strings.TrimPrefix(placeOf(pattern, g.home), "./")
	if place == "" {
		return strings.Contains(in.lower, strings.ToLower(longestLiteral(pattern)))
	}
	return in.touches(place) || filepath.IsAbs(place) && slices.ContainsFunc(linkedFrom(place), in.touches)
}

func longestLiteral(pattern string) string {
	literals := strings.FieldsFunc(pattern, func(r rune) bool { return strings.ContainsRune("*?[]{}/", r) })
	if len(literals) == 0 {
		return ""
	}
	return slices.MaxFunc(literals, func(a, b string) int { return len(a) - len(b) })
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
