// Package links implements the dotfiles symlink step: every entry of
// <dotfiles>/links.manifest becomes $HOME/<target> -> <dotfiles>/config/<source>,
// moving anything already at the target into a timestamped backup directory.
//
// Behavior mirrors setup/modules/links.sh in rmnicola/Dotfiles.
package links

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "links"

const (
	// DotfilesEnv overrides the default Dotfiles checkout location.
	DotfilesEnv = "DOTFILES_DIR"
	// DefaultDotfilesRelative is the default checkout, relative to $HOME.
	DefaultDotfilesRelative = "Documents/Dotfiles"
	// ManifestName is the manifest file at the root of the checkout.
	ManifestName = "links.manifest"
	// BackupsRelative is the backup root, relative to $HOME.
	BackupsRelative = ".local/state/dotfiles/backups"

	timestampLayout = "20060102-150405"
)

// Config contains injectable paths and clock for tests/machines.
type Config struct {
	DotfilesDir string           // default $DOTFILES_DIR or ~/Documents/Dotfiles
	Now         func() time.Time // default time.Now
}

func (c Config) dotfilesDir(env *engine.Env) (string, error) {
	dir := c.DotfilesDir
	if dir == "" {
		dir = os.Getenv(DotfilesEnv)
	}
	if dir == "" {
		dir = filepath.Join(env.Home, filepath.FromSlash(DefaultDotfilesRelative))
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve Dotfiles checkout %s: %w", dir, err)
	}
	// setup.sh links to the physical checkout path, so resolve it the same way.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("Dotfiles checkout not found (set %s to override): %w", DotfilesEnv, err)
	}
	return resolved, nil
}

// DotfilesDir finds the default Dotfiles checkout for other steps.
func DotfilesDir(env *engine.Env) (string, error) { return Config{}.dotfilesDir(env) }

func (c Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Step is the dotfiles symlink step.
type Step struct {
	cfg Config
}

// New returns a links step using the default Dotfiles checkout.
func New() *Step { return &Step{} }

// NewWithConfig returns a links step with injectable paths and clock.
func NewWithConfig(cfg Config) *Step { return &Step{cfg: cfg} }

func (s *Step) ID() string    { return ID }
func (s *Step) Title() string { return "Link dotfiles" }

// Destructive is false because replaced targets are moved to a backup.
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Symlink every links.manifest entry of the Dotfiles checkout into $HOME, moving existing files to ~/" + BackupsRelative + "/<timestamp>/ first."
}

// Entry is one parsed manifest line.
type Entry struct {
	Source string // relative to <dotfiles>/config
	Target string // relative to $HOME
}

func parseManifest(content string) ([]Entry, error) {
	entries := make([]Entry, 0)
	for i, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("invalid manifest line %d: expected <source> <target>, got %q", i+1, strings.TrimSpace(line))
		}
		for _, field := range fields {
			if clean := filepath.Clean(field); clean == "." || !filepath.IsLocal(clean) {
				return nil, fmt.Errorf("invalid manifest line %d: path %q must be relative and must not escape its root", i+1, field)
			}
		}
		entry := Entry{Source: filepath.Clean(fields[0]), Target: filepath.Clean(fields[1])}
		for _, prev := range entries {
			if overlaps(prev.Target, entry.Target) {
				return nil, fmt.Errorf("invalid manifest line %d: target %q overlaps target %q", i+1, entry.Target, prev.Target)
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func overlaps(a, b string) bool { return within(a, b) || within(b, a) }

type linkState int

const (
	linkOK linkState = iota
	linkMissing
	linkCollision
)

type link struct {
	Entry
	source string
	target string
	state  linkState
}

func (s *Step) inspect(env *engine.Env) ([]link, error) {
	dotfiles, err := s.cfg.dotfilesDir(env)
	if err != nil {
		return nil, err
	}
	manifest := filepath.Join(dotfiles, ManifestName)
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, fmt.Errorf("read links manifest: %w", err)
	}
	entries, err := parseManifest(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifest, err)
	}

	links := make([]link, 0, len(entries))
	for _, entry := range entries {
		l := link{
			Entry:  entry,
			source: filepath.Join(dotfiles, "config", entry.Source),
			target: filepath.Join(env.Home, entry.Target),
		}
		if _, err := os.Lstat(l.source); err != nil {
			return nil, fmt.Errorf("manifest source unavailable: %w", err)
		}
		if err := checkParent(l.target, dotfiles); err != nil {
			return nil, err
		}
		if l.state, err = inspectTarget(l.source, l.target); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	return links, nil
}

// checkParent rejects targets whose parent directory already resolves into the
// checkout: backing up such a target would move the versioned file itself.
func checkParent(target, dotfiles string) error {
	parent, err := filepath.EvalSymlinks(filepath.Dir(target))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve parent of %s: %w", target, err)
	}
	if within(parent, dotfiles) {
		return fmt.Errorf("parent directory of %s is a link into the Dotfiles checkout (%s); remove that directory link first", target, parent)
	}
	return nil
}

func inspectTarget(source, target string) (linkState, error) {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return linkMissing, nil
	}
	if err != nil {
		return 0, fmt.Errorf("inspect link target: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		dest, err := os.Readlink(target)
		if err != nil {
			return 0, fmt.Errorf("read link target: %w", err)
		}
		if dest == source {
			return linkOK, nil
		}
	}
	return linkCollision, nil
}

func backupAction(l link, dest string) engine.Action {
	return engine.Action{
		Kind:        "backup",
		Target:      l.target,
		Description: fmt.Sprintf("move existing ~/%s to %s", l.Target, dest),
	}
}

func linkAction(l link) engine.Action {
	return engine.Action{
		Kind:        "link",
		Target:      l.target,
		Description: fmt.Sprintf("link ~/%s -> %s", l.Target, l.source),
	}
}

func count(links []link) (pending, collisions int) {
	for _, l := range links {
		if l.state != linkOK {
			pending++
		}
		if l.state == linkCollision {
			collisions++
		}
	}
	return pending, collisions
}

// Plan compares every manifest entry with $HOME without mutating.
func (s *Step) Plan(_ context.Context, env *engine.Env) (engine.Plan, error) {
	links, err := s.inspect(env)
	if err != nil {
		return engine.Plan{}, err
	}
	pending, collisions := count(links)
	if pending == 0 {
		return engine.Plan{
			Status:  engine.StateSatisfied,
			Summary: fmt.Sprintf("all %d dotfiles link(s) already in place", len(links)),
			Changes: []engine.Action{},
		}, nil
	}
	changes := make([]engine.Action, 0, pending+collisions)
	for _, l := range links {
		if l.state == linkCollision {
			changes = append(changes, backupAction(l, "~/"+BackupsRelative+"/<timestamp>/"+l.Target))
		}
		if l.state != linkOK {
			changes = append(changes, linkAction(l))
		}
	}
	summary := fmt.Sprintf("create %d link(s)", pending)
	if collisions > 0 {
		summary += fmt.Sprintf(", backing up %d existing target(s)", collisions)
	}
	return engine.Plan{
		Status:  engine.StatePending,
		Summary: summary,
		Changes: changes,
	}, nil
}

// newBackupDir picks an unused run directory without creating it.
func (s *Step) newBackupDir(env *engine.Env) (string, error) {
	base := filepath.Join(env.Home, filepath.FromSlash(BackupsRelative), s.cfg.now().Format(timestampLayout))
	dir := base
	for n := 1; ; n++ {
		_, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return dir, nil
		}
		if err != nil {
			return "", fmt.Errorf("inspect backup directory: %w", err)
		}
		dir = fmt.Sprintf("%s-%d", base, n)
	}
}

// Apply re-inspects the machine, then backs up collisions and creates links.
func (s *Step) Apply(_ context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	links, err := s.inspect(env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	pending, collisions := count(links)
	if pending == 0 {
		return engine.ApplyOutcome{Message: "already satisfied; nothing to do"}, nil
	}
	if env.IsRoot {
		return engine.ApplyOutcome{}, errors.New("links must be applied as your normal user, not root")
	}
	backupDir, err := s.newBackupDir(env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}

	outcome := engine.ApplyOutcome{}
	for _, l := range links {
		if l.state == linkOK {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(l.target), 0o755); err != nil {
			return outcome, fmt.Errorf("create parent directory: %w", err)
		}
		backup := ""
		if l.state == linkCollision {
			backup = filepath.Join(backupDir, l.Target)
			if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
				return outcome, fmt.Errorf("create backup directory: %w", err)
			}
			if err := os.Rename(l.target, backup); err != nil {
				return outcome, fmt.Errorf("back up existing target: %w", err)
			}
			env.Log("backed up ~/%s to %s", l.Target, backup)
			outcome.Applied = append(outcome.Applied, backupAction(l, backup))
		}
		if err := os.Symlink(l.source, l.target); err != nil {
			err = fmt.Errorf("create link: %w", err)
			if backup != "" {
				if restoreErr := os.Rename(backup, l.target); restoreErr != nil {
					err = errors.Join(err, fmt.Errorf("restore backup: %w", restoreErr))
				}
			}
			return outcome, err
		}
		env.Log("linked ~/%s -> %s", l.Target, l.source)
		outcome.Applied = append(outcome.Applied, linkAction(l))
	}
	outcome.Message = fmt.Sprintf("created %d link(s)", pending)
	if collisions > 0 {
		outcome.Message += fmt.Sprintf("; backed up %d existing target(s) to %s", collisions, backupDir)
	}
	return outcome, nil
}

// Verify reports every missing or wrong link.
func (s *Step) Verify(_ context.Context, env *engine.Env) (engine.VerifyResult, error) {
	links, err := s.inspect(env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	problems := make([]string, 0)
	for _, l := range links {
		switch l.state {
		case linkMissing:
			problems = append(problems, fmt.Sprintf("link missing: ~/%s (expected -> %s)", l.Target, l.source))
		case linkCollision:
			problems = append(problems, fmt.Sprintf("link wrong: ~/%s (expected -> %s)", l.Target, l.source))
		}
	}
	return engine.VerifyResult{StepID: ID, OK: len(problems) == 0, Problems: problems}, nil
}
