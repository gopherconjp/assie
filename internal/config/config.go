// Package config は設定ファイル（YAML）を読み込む。
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config は discord-agent の設定。
type Config struct {
	Discord         Discord          `yaml:"discord"`
	Claude          Claude           `yaml:"claude"`
	Reflect         Reflect          `yaml:"reflect"`
	Board           Board            `yaml:"board"`
	Purpose         string           `yaml:"purpose"`
	ContextCommands []ContextCommand `yaml:"context_commands"`
	Routines        []Routine        `yaml:"routines"`
	StateDir        string           `yaml:"state_dir"`
}

// Discord は Discord への接続と見張る範囲。
type Discord struct {
	// TokenEnv は bot トークンを入れた環境変数の名前。
	TokenEnv string `yaml:"token_env"`
	GuildID  string `yaml:"guild_id"`
	// OwnerID はボードを受け取り、ボタンで答える人の user ID。
	OwnerID string `yaml:"owner_id"`
	// Channels が空なら、bot が読めるテキストチャンネルをすべて見る。
	Channels       []string `yaml:"channels"`
	IgnoreChannels []string `yaml:"ignore_channels"`
	IgnoreAuthors  []string `yaml:"ignore_authors"`
	// BackfillHours は初回起動時に遡る時間。0 なら遡らず、起動後の発言から見る。
	BackfillHours int `yaml:"backfill_hours"`
}

// Claude は claude CLI の呼び方。
type Claude struct {
	Bin            string `yaml:"bin"`
	ReaderModel    string `yaml:"reader_model"`
	ReflectorModel string `yaml:"reflector_model"`
	AgentModel     string `yaml:"agent_model"`
	// Workdir は本体（会話・承認後の実行・ルーティン）を動かすディレクトリ。
	Workdir        string   `yaml:"workdir"`
	AllowedTools   []string `yaml:"allowed_tools"`
	PermissionMode string   `yaml:"permission_mode"`
	// Timeout は本体 1 回の実行の上限。
	Timeout time.Duration `yaml:"timeout"`
	// AskPermission が真なら、allowed_tools にない道具を使う前に DM のボタンでオーナーに尋ねる。既定は真。
	AskPermission *bool `yaml:"ask_permission"`
	// RotateAt は会話が context window をこの割合より多く使ったら、引き継ぎを書かせて新しい会話にする。既定は 0.5。
	RotateAt float64 `yaml:"rotate_at"`
}

// Reflect は通知を消化する間合い。
type Reflect struct {
	// Quiet は最後の通知からこの時間だけ新着がなければ消化する。
	Quiet time.Duration `yaml:"quiet"`
	// MaxWait は最初の通知からこの時間たったら、新着が続いていても消化する。
	MaxWait time.Duration `yaml:"max_wait"`
}

// Board は DM のボード。
type Board struct {
	// ExpireAfter は開いた項目に反応がないまま、この時間がたったら「反応なし」で閉じる。既定は 72h。
	ExpireAfter time.Duration `yaml:"expire_after"`
}

// ContextCommand は内省役に渡す読み取り専用の材料を作るコマンド。
type ContextCommand struct {
	Name string   `yaml:"name"`
	Run  []string `yaml:"run"`
}

// Routine は定時・定期に本体へ届ける指示。
type Routine struct {
	Name   string        `yaml:"name"`
	Every  time.Duration `yaml:"every"`
	At     string        `yaml:"at"`
	Days   []int         `yaml:"days"`
	Prompt string        `yaml:"prompt"`
}

// Load は path の YAML を読み、既定値を埋めて検証する。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Discord.TokenEnv == "" {
		c.Discord.TokenEnv = "DISCORD_TOKEN"
	}
	if c.Claude.Bin == "" {
		c.Claude.Bin = "claude"
	}
	if c.Claude.ReaderModel == "" {
		c.Claude.ReaderModel = "haiku"
	}
	if c.Claude.ReflectorModel == "" {
		c.Claude.ReflectorModel = "sonnet"
	}
	if c.Claude.AgentModel == "" {
		c.Claude.AgentModel = "opus"
	}
	if c.Claude.PermissionMode == "" {
		c.Claude.PermissionMode = "default"
	}
	if c.Claude.Timeout == 0 {
		c.Claude.Timeout = 20 * time.Minute
	}
	if c.Claude.AskPermission == nil {
		c.Claude.AskPermission = new(true)
	}
	if c.Claude.RotateAt == 0 {
		c.Claude.RotateAt = 0.5
	}
	if c.Board.ExpireAfter == 0 {
		c.Board.ExpireAfter = 72 * time.Hour
	}
	if c.Reflect.Quiet == 0 {
		c.Reflect.Quiet = 15 * time.Second
	}
	if c.Reflect.MaxWait == 0 {
		c.Reflect.MaxWait = 5 * time.Minute
	}
	if c.StateDir == "" {
		c.StateDir = "~/.local/state/discord-agent"
	}
	c.StateDir = expandHome(c.StateDir)
	c.Claude.Workdir = expandHome(c.Claude.Workdir)
}

func (c *Config) validate() error {
	var errs []error
	if c.Discord.GuildID == "" {
		errs = append(errs, errors.New("discord.guild_id is required"))
	}
	if c.Discord.OwnerID == "" {
		errs = append(errs, errors.New("discord.owner_id is required"))
	}
	if c.Claude.Workdir == "" {
		errs = append(errs, errors.New("claude.workdir is required"))
	}
	for _, r := range c.Routines {
		if err := r.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, cc := range c.ContextCommands {
		if cc.Name == "" || len(cc.Run) == 0 {
			errs = append(errs, fmt.Errorf("context command %q: name and run are required", cc.Name))
		}
	}
	return errors.Join(errs...)
}

// Validate はルーティン1つを確かめる。
func (r Routine) Validate() error {
	var errs []error
	if r.Name == "" || r.Prompt == "" {
		errs = append(errs, fmt.Errorf("routine %q: name and prompt are required", r.Name))
	}
	if (r.Every == 0) == (r.At == "") {
		errs = append(errs, fmt.Errorf("routine %q: set exactly one of every or at", r.Name))
	}
	if r.Every != 0 && r.Every < 5*time.Minute {
		errs = append(errs, fmt.Errorf("routine %q: every must be at least 5m", r.Name))
	}
	if r.At != "" {
		if _, err := time.Parse("15:04", r.At); err != nil {
			errs = append(errs, fmt.Errorf("routine %q: at must be HH:MM", r.Name))
		}
	}
	return errors.Join(errs...)
}

// RoutinesPath は、オーナーに頼まれて本体が書くルーティンのファイル。設定の routines に足して動く。
func (c *Config) RoutinesPath() string {
	return filepath.Join(c.StateDir, "routines.yaml")
}

// LoadRoutines は path のルーティン（YAML の配列）を読む。ファイルが無ければ空。
func LoadRoutines(path string) ([]Routine, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read routines: %w", err)
	}
	var rs []Routine
	if err := yaml.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return rs, nil
}

// PermissionSocket は権限の確認を受ける unix socket のパス。
func (c *Config) PermissionSocket() string {
	return filepath.Join(c.StateDir, "permission.sock")
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
