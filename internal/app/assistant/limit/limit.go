package limit

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type Machine interface {
	ConfigDir() (string, error)
	LimitsOnly(dir string) (string, error)
	LimitRules(dir string) (ask, deny []string, err error)
	WriteHideAccount(dir string) (string, error)
}

type Limits struct {
	Config  config.Limits
	Machine Machine
	Self    string
	Log     *slog.Logger
	Account func() *regexp.Regexp
}

var harmlessEnv = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"CLAUDE_CONFIG_DIR", "GH_CONFIG_DIR", "GH_HOST", config.StateDirEnv,
}

func (l *Limits) ToMember(req *ai.Request) (cleanUp func(), err error) {
	cleanUp, err = l.ToRequester(req)
	if err != nil {
		return nil, err
	}
	req.Tools = memberTools
	req.DisallowedTools = append(req.DisallowedTools, l.dangerousRules(req.Dir)...)
	return cleanUp, nil
}

func (l *Limits) ToRequester(req *ai.Request) (cleanUp func(), err error) {
	private, err := l.privateDirs()
	if err != nil {
		return nil, fmt.Errorf("会話の記録の場所が分からないので、メンバーの依頼を動かしません: %w", err)
	}
	limits, err := l.Machine.LimitsOnly(req.Dir)
	if err != nil {
		return nil, fmt.Errorf("設定ファイルの拒否の規則を読めないので、メンバーの依頼を動かしません: %w", err)
	}
	tmp, err := os.MkdirTemp("", "assie-")
	if err != nil {
		return nil, fmt.Errorf("メンバーの依頼の一時ディレクトリを作れません: %w", err)
	}
	cleanUp = func() {
		if removeErr := os.RemoveAll(tmp); removeErr != nil {
			l.Log.Warn("remove the temporary directory of a member's request", "err", removeErr)
		}
	}
	if req.PluginDir, err = l.Machine.WriteHideAccount(tmp); err != nil {
		cleanUp()
		return nil, err
	}
	for _, dir := range private {
		req.DisallowedTools = append(req.DisallowedTools, denyDir(dir)...)
	}
	req.NoSettings, req.Settings = true, limits
	req.KeepEnv = harmlessEnv
	req.Env = append(req.Env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_TMPDIR="+tmp)
	return cleanUp, nil
}

func (l *Limits) privateDirs() ([]string, error) {
	claudeDir, err := l.Machine.ConfigDir()
	if err != nil {
		return nil, err
	}
	dirs := []string{l.Config.StateDir, claudeDir}
	for _, shared := range []string{"/tmp", "/private/tmp", os.Getenv("CLAUDE_CODE_TMPDIR")} {
		if shared != "" {
			dirs = append(dirs, filepath.Join(shared, fmt.Sprintf("claude-%d", os.Getuid())))
		}
	}
	return dirs, nil
}

func (l *Limits) DenyRules(files ...string) []string {
	rules := []string{denyEdit(filepath.Join(l.Config.StateDir, store.FileName))}
	for _, path := range files {
		rules = append(rules, denyEdit(path))
	}
	if l.Config.Path == "" {
		return rules
	}
	return append(rules, denyDir(filepath.Dir(l.Config.Path))...)
}
