package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gopherconjp/assie/internal/pkg/schedule"
)

type Config struct {
	Discord         Discord          `yaml:"discord"`
	Claude          Claude           `yaml:"claude"`
	Reflect         Reflect          `yaml:"reflect"`
	Board           Board            `yaml:"board"`
	Purpose         string           `yaml:"purpose"`
	ContextCommands []ContextCommand `yaml:"context_commands"`
	Routines        []Routine        `yaml:"routines"`
	Watch           Watch            `yaml:"watch"`
	Paths           `yaml:",inline"`
	Path            string `yaml:"-"`
}

type Paths struct {
	StateDir string `yaml:"state_dir"`
}

type Discord struct {
	TokenEnv       string   `yaml:"token_env"`
	GuildID        string   `yaml:"guild_id"`
	OwnerID        string   `yaml:"owner_id"`
	MemberIDs      []string `yaml:"member_ids"`
	Channels       []string `yaml:"channels"`
	IgnoreChannels []string `yaml:"ignore_channels"`
	IgnoreAuthors  []string `yaml:"ignore_authors"`
	BackfillHours  int      `yaml:"backfill_hours"`
	Guests         Guests   `yaml:"guests"`
}

type Guests struct {
	Answer    *bool `yaml:"answer"`
	PerPerson int   `yaml:"per_person"`
	Total     int   `yaml:"total"`
}

func (g Guests) Answered() bool {
	return g.Answer == nil || *g.Answer
}

type Claude struct {
	Bin            string        `yaml:"bin"`
	ReaderModel    string        `yaml:"reader_model"`
	ReflectorModel string        `yaml:"reflector_model"`
	AgentModel     string        `yaml:"agent_model"`
	Workdir        string        `yaml:"workdir"`
	AllowedTools   []string      `yaml:"allowed_tools"`
	PermissionMode string        `yaml:"permission_mode"`
	Timeout        time.Duration `yaml:"timeout"`
	AskPermission  *bool         `yaml:"ask_permission"`
	RotateAt       float64       `yaml:"rotate_at"`
	Parallel       int           `yaml:"parallel"`
}

type Reflect struct {
	Quiet   time.Duration `yaml:"quiet"`
	MaxWait time.Duration `yaml:"max_wait"`
}

type Board struct {
	ExpireAfter time.Duration `yaml:"expire_after"`
}

type Watch struct {
	URL   string `yaml:"url"`
	Label string `yaml:"label"`
	Plist string `yaml:"plist"`
}

type ContextCommand struct {
	Name string   `yaml:"name"`
	Run  []string `yaml:"run"`
}

type Routine struct {
	Name     string        `yaml:"name"`
	Every    time.Duration `yaml:"every"`
	AfterGap time.Duration `yaml:"after_gap"`
	At       string        `yaml:"at"`
	Days     []int         `yaml:"days"`
	Prompt   string        `yaml:"prompt"`
	broken   string
}

var (
	lineRE   = regexp.MustCompile(`^line \d+: `)
	userIDRE = regexp.MustCompile(`^\d+$`)
)

func (r *Routine) UnmarshalYAML(n *yaml.Node) error {
	type routine Routine
	var decoded routine
	if err := n.Decode(&decoded); err != nil {
		decoded.broken = err.Error()
		if te, ok := errors.AsType[*yaml.TypeError](err); ok {
			reasons := make([]string, len(te.Errors))
			for i, reason := range te.Errors {
				reasons[i] = lineRE.ReplaceAllString(reason, "")
			}
			decoded.broken = strings.Join(reasons, "; ")
		}
	}
	*r = Routine(decoded)
	return nil
}

func IsUserID(id string) bool { return userIDRE.MatchString(id) }

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.ApplyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	if abs, err := filepath.Abs(path); err == nil {
		c.Path = abs
	}
	return &c, nil
}

func (c *Config) ApplyDefaults() {
	if c.Discord.TokenEnv == "" {
		c.Discord.TokenEnv = "DISCORD_TOKEN"
	}
	if c.Discord.Guests.PerPerson == 0 {
		c.Discord.Guests.PerPerson = 10
	}
	if c.Discord.Guests.Total == 0 {
		c.Discord.Guests.Total = 30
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
	if c.Claude.RotateAt == 0 {
		c.Claude.RotateAt = 0.5
	}
	if c.Claude.Parallel == 0 {
		c.Claude.Parallel = 3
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
		c.StateDir = defaultStateDir
	}
	if c.Watch.Label == "" {
		c.Watch.Label = "jp.gophercon.assie"
	}
	if c.Watch.Plist == "" {
		c.Watch.Plist = "~/Library/LaunchAgents/" + c.Watch.Label + ".plist"
	}
	c.Watch.Plist = absolute(c.Watch.Plist)
	c.StateDir = absolute(c.StateDir)
	c.Claude.Workdir = expandHome(c.Claude.Workdir)
}

func (c Claude) AsksPermission() bool {
	return c.AskPermission == nil || *c.AskPermission
}

type Agent struct {
	Paths
	Workdir        string
	Timeout        time.Duration
	AsksPermission bool
}

func (c *Config) Agent() Agent {
	return Agent{
		Paths:          c.Paths,
		Workdir:        c.Claude.Workdir,
		Timeout:        c.Claude.Timeout,
		AsksPermission: c.Claude.AsksPermission(),
	}
}

type Limits struct {
	Paths
	Path    string
	Bin     string
	Workdir string
}

func (c *Config) Limits() Limits {
	return Limits{Paths: c.Paths, Path: c.Path, Bin: c.Claude.Bin, Workdir: c.Claude.Workdir}
}

type Talks struct {
	GuildID  string
	Timeout  time.Duration
	RotateAt float64
}

func (c *Config) Talks() Talks {
	return Talks{GuildID: c.Discord.GuildID, Timeout: c.Claude.Timeout, RotateAt: c.Claude.RotateAt}
}

type Settings struct {
	StateDir   string
	AgentModel string

	Path           string
	AllowedTools   []string
	PermissionMode string
}

func (c *Config) Settings() Settings {
	return Settings{
		StateDir:   c.StateDir,
		AgentModel: c.Claude.AgentModel,

		Path:           c.Path,
		AllowedTools:   c.Claude.AllowedTools,
		PermissionMode: c.Claude.PermissionMode,
	}
}

type Roster struct {
	OwnerID        string
	MemberIDs      []string
	GuestsAnswered bool
}

func (c *Config) Roster() Roster {
	return Roster{OwnerID: c.Discord.OwnerID, MemberIDs: c.Discord.MemberIDs, GuestsAnswered: c.Discord.Guests.Answered()}
}

type Digest struct {
	Reflect
	StateDir       string
	ReaderModel    string
	ReflectorModel string
	Purpose        string

	ContextCommands []ContextCommand
	Workdir         string
}

func (c *Config) Digest() Digest {
	return Digest{
		Reflect:        c.Reflect,
		StateDir:       c.StateDir,
		ReaderModel:    c.Claude.ReaderModel,
		ReflectorModel: c.Claude.ReflectorModel,
		Purpose:        c.Purpose,

		ContextCommands: c.ContextCommands,
		Workdir:         c.Claude.Workdir,
	}
}

func (c *Config) validate() error {
	var errs []error
	if c.Discord.GuildID == "" {
		errs = append(errs, errors.New("discord.guild_id is required"))
	}
	if c.Discord.OwnerID == "" {
		errs = append(errs, errors.New("discord.owner_id is required"))
	}
	for _, id := range c.Discord.MemberIDs {
		if !IsUserID(id) {
			errs = append(errs, fmt.Errorf("discord.member_ids: %q is not a user ID", id))
		}
	}
	if g := c.Discord.Guests; g.PerPerson < 0 || g.Total < 0 {
		errs = append(errs, errors.New("discord.guests: per_person and total must be positive (set answer: false to stop answering)"))
	}
	if c.Claude.Workdir == "" {
		errs = append(errs, errors.New("claude.workdir is required"))
	}
	if c.Claude.Parallel < 0 {
		errs = append(errs, errors.New("claude.parallel must be at least 1"))
	}
	if u := c.Watch.URL; u != "" && !strings.HasPrefix(u, "https://") {
		errs = append(errs, fmt.Errorf("watch.url: %q must start with https://", u))
	}
	for _, cc := range c.ContextCommands {
		if cc.Name == "" || len(cc.Run) == 0 {
			errs = append(errs, fmt.Errorf("context command %q: name and run are required", cc.Name))
		}
	}
	return errors.Join(errs...)
}

func (r Routine) Schedule() (schedule.Spec, error) {
	if r.broken != "" {
		return schedule.Spec{}, fmt.Errorf("routine %q: %s", r.Name, r.broken)
	}
	spec := schedule.Spec{Every: r.Every, AfterGap: r.AfterGap}
	var errs []error
	if r.Name == "" || r.Prompt == "" {
		errs = append(errs, fmt.Errorf("routine %q: name and prompt are required", r.Name))
	}
	given := 0
	for _, set := range []bool{r.Every != 0, r.At != "", r.AfterGap != 0} {
		if set {
			given++
		}
	}
	if given != 1 {
		errs = append(errs, fmt.Errorf("routine %q: set exactly one of every, at or after_gap", r.Name))
	}
	if r.Every != 0 && r.Every < 5*time.Minute {
		errs = append(errs, fmt.Errorf("routine %q: every must be at least 5m", r.Name))
	}
	if r.AfterGap != 0 && r.AfterGap < 5*time.Minute {
		errs = append(errs, fmt.Errorf("routine %q: after_gap must be at least 5m", r.Name))
	}
	if r.At != "" {
		at, err := time.Parse("15:04", r.At)
		if err != nil {
			errs = append(errs, fmt.Errorf("routine %q: at must be HH:MM", r.Name))
		}
		spec.Hour, spec.Minute = at.Hour(), at.Minute()
	}
	if len(r.Days) > 0 && r.At == "" {
		errs = append(errs, fmt.Errorf("routine %q: days needs at", r.Name))
	}
	for _, d := range r.Days {
		if d < 0 || d > 6 {
			errs = append(errs, fmt.Errorf("routine %q: days must be 0 (Sunday) to 6 (Saturday), got %d", r.Name, d))
		}
		spec.Days = append(spec.Days, time.Weekday(d))
	}
	return spec, errors.Join(errs...)
}

func (p Paths) RoutinesPath() string {
	return filepath.Join(p.StateDir, "routines.yaml")
}

func LoadRoutines(path string) ([]Routine, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read routines: %w", err)
	}
	rs, err := ParseRoutines(b)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return rs, nil
}

const (
	WatchClientIDEnv     = "ASSIE_WATCH_CLIENT_ID"
	WatchClientSecretEnv = "ASSIE_WATCH_CLIENT_SECRET" //nolint:gosec
)

const (
	StateDirEnv     = "ASSIE_STATE_DIR"
	defaultStateDir = "~/.local/state/assie"
)

func ForClient() Paths {
	dir := os.Getenv(StateDirEnv)
	if dir == "" {
		dir = defaultStateDir
	}
	return Paths{StateDir: absolute(dir)}
}

func (p Paths) FetchSocket() string {
	return filepath.Join(p.StateDir, "fetch.sock")
}

func (p Paths) QuerySocket() string {
	return filepath.Join(p.StateDir, "query.sock")
}

func (p Paths) PermissionSocket() string {
	return filepath.Join(p.StateDir, "permission.sock")
}

func absolute(p string) string {
	p = expandHome(p)
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
