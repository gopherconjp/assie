package claude

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed all:hideaccount
var hideAccount embed.FS

func (Machine) WriteHideAccount(dir string) (string, error) {
	files, err := fs.Sub(hideAccount, "hideaccount")
	if err != nil {
		return "", fmt.Errorf("open the plugin that hides the account: %w", err)
	}
	plugin := filepath.Join(dir, "hide-account")
	if err := os.CopyFS(plugin, files); err != nil {
		return "", fmt.Errorf("write the plugin that hides the account: %w", err)
	}
	return plugin, nil
}

func (Machine) AccountEmail() (string, error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = home
	}
	b, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil {
		return "", err
	}
	var saved struct {
		Account struct {
			Email string `json:"emailAddress"`
		} `json:"oauthAccount"`
	}
	if err := json.Unmarshal(b, &saved); err != nil {
		return "", fmt.Errorf("parse .claude.json: %w", err)
	}
	return saved.Account.Email, nil
}
