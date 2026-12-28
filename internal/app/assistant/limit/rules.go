package limit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var (
	memberTools = []string{"Read", "Grep", "Glob", "Bash", "Edit", "Write", "WebFetch", "WebSearch", "Agent"}

	personalServers = []string{"claude_ai_*", "claude-artifacts*", "claude-code-remote*", "claude-in-chrome*", "computer-use*", "thunderbird*", "*chrome-devtools*", "*discord*"}

	secretFiles = []string{"~/.ssh/**", "~/.gnupg/**", "~/.aws/**", "~/.config/gh/**", "~/.config/gcloud/**", "~/.config/git/credentials", "~/.docker/config.json", "~/.kube/**", "~/.npmrc", "~/.netrc", "~/.git-credentials", "~/.claude/**", "~/.claude.json*", "~/Library/**", "//**/.env*"}

	dangerousCommands = []string{
		"gh auth *", "gh config *", "gh ssh-key *", "gh gpg-key *", "gh repo deploy-key *",
		"gh repo delete *", "gh repo archive *", "gh repo edit *", "gh repo rename *", "gh repo autolink delete *", "gh repo sync *--force*",
		"gh gist delete *", "gh codespace delete *",
		"gh project delete *", "gh project field-delete *", "gh project item-delete *", "gh project edit *--visibility*",
		"gh issue comment *--delete-last*", "gh pr comment *--delete-last*", "gh discussion comment *--delete*",
		"gh alias *", "gh extension *",
		"gh api *--method*", "gh api *--field*", "gh api *--raw-field*", "gh api *--input*",
		"gh api -X*", "gh api * -X*", "gh api -iX*", "gh api * -iX*", "gh api -f*", "gh api * -f*", "gh api -F*", "gh api * -F*",
		"gh api -if*", "gh api * -if*", "gh api -iF*", "gh api * -iF*",
		"git credential*", "security *", "launchctl *", "printenv*", "env",
		"claude", "claude *", "osascript", "osascript *",
	}

	dangerousInRepo = []string{
		"gh secret", "gh variable",
		"gh issue delete", "gh issue artifact delete", "gh release delete", "gh release delete-asset", "gh label delete", "gh run delete", "gh cache delete",
	}

	dangerousPushes = []string{"*--force*", "*--delete*", "*--mirror*", "*--prune*", "-f*", "* -f*", "-uf*", "* -uf*", "-d *", "* -d *", "* +*"}
)

const branchInitials = "$_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func denyEdit(path string) string {
	return "Edit(/" + filepath.ToSlash(path) + "*)"
}

func inside(dir string) string {
	return "/" + filepath.ToSlash(dir) + "/**"
}

func denyDir(dir string) []string {
	path := inside(dir)
	return []string{"Read(" + path + ")", "Edit(" + path + ")"}
}

func (l *Limits) dangerousRules(dir string) []string {
	var rules []string
	for _, file := range []string{".claude/settings", ".mcp.json"} {
		rules = append(rules, denyEdit(filepath.Join(dir, file)))
	}
	for _, server := range personalServers {
		rules = append(rules, "mcp__"+server)
	}
	for _, path := range slices.Concat(secretFiles, movedSecretFiles()) {
		rules = append(rules, "Read("+path+")", "Edit("+path+")")
	}
	for _, command := range l.deniedCommands() {
		rules = append(rules, "Bash("+command+")")
	}
	return rules
}

func (l *Limits) deniedCommands() []string {
	denied := slices.Concat(dangerousCommands, optionsFirst())
	if bin := l.Config.Bin; bin != "" {
		denied = append(denied, bin+" *")
	}
	if self := l.Self; self != "" {
		denied = append(denied, self+" deploy*", self+" daemon*", self+" watch*")
	}
	return denied
}

func movedSecretFiles() []string {
	var paths []string
	if dir := os.Getenv("GH_CONFIG_DIR"); dir != "" {
		paths = append(paths, inside(dir))
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		paths = append(paths, inside(filepath.Join(dir, "gh")), "/"+filepath.ToSlash(dir)+"/git/credentials")
	}
	return paths
}

func optionsFirst() []string {
	var rules []string
	for _, command := range dangerousInRepo {
		rules = append(rules, command+" *")
		words := strings.Fields(command)
		for i := 1; i < len(words); i++ {
			rules = append(rules, strings.Join(slices.Insert(slices.Clone(words), i, "-*"), " ")+" *")
		}
	}
	pushes := slices.Clone(dangerousPushes)
	for _, initial := range branchInitials {
		pushes = append(pushes, "* :"+string(initial)+"*")
	}
	for _, args := range pushes {
		rules = append(rules, "git push "+args, "git -* push "+args)
	}
	return rules
}
