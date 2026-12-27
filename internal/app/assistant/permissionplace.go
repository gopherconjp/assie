package assistant

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

var ownerOnlyWords = []string{
	store.FileName, "notes.md", "routines.yaml", "principles.md",
	".claude", ".ssh", ".gnupg", ".aws", ".netrc", ".env", ".mcp.json", "credential", "_token", "auth token", "keychain", "printenv",
	"launchctl", "osascript", "crontab", "sudo",
	"pr merge", "release create", "release edit", "release upload", "--admin", "--force", "gh api",
}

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
	text := strings.ToLower(strings.Join(texts(decoded), "\n"))
	words := append(slices.Clone(ownerOnlyWords), strings.ToLower(a.cfg.StateDir))
	if a.cfg.Path != "" {
		words = append(words, strings.ToLower(filepath.Dir(a.cfg.Path)))
	}
	return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(text, word) })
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
