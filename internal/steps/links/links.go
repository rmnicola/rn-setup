// Package links implements the dotfiles symlink step: every entry of
// <dotfiles>/links.manifest becomes $HOME/<target> -> <dotfiles>/config/<source>,
// moving anything already at the target into a timestamped backup directory.
//
// A few files are copy-seeds instead of links (see Seed): they are copied
// only when the target is absent and never overwritten afterwards, because
// legitimate writers own the live file. Behavior mirrors
// setup/modules/links.sh in rmnicola/Dotfiles for the link entries.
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

// Seed is one copy-if-absent file: Source relative to <dotfiles>/config,
// Target relative to $HOME (both slash paths). Unlike a manifest link the
// target is a regular copy owned by its live writers: it is created from
// the versioned seed only when absent, and a divergent live file (edited
// by Gravity, the bar, the clock, ...) is left satisfied, never restored.
type Seed struct {
	Source string
	Target string
}

// defaultSeeds are the copy-seed files of the Dotfiles checkout.
func defaultSeeds() []Seed {
	return []Seed{
		{Source: "omarchy/shell.json", Target: ".config/omarchy/shell.json"},
		{Source: "omarchy-plume/settings.json", Target: ".local/state/omarchy-plume/settings.json"},
		{Source: "omarchy-plume/looks.json", Target: ".local/state/omarchy-plume/looks.json"},
		{Source: "omarchy-todoist/views.json", Target: ".config/omarchy-todoist/views.json"},
		{Source: "rn-pad-tv/config.json", Target: ".config/rn-pad-tv/config.json"},
	}
}

// Config contains injectable paths and clock for tests/machines.
type Config struct {
	DotfilesDir string           // default $DOTFILES_DIR or ~/Documents/Dotfiles
	Now         func() time.Time // default time.Now
	Seeds       []Seed           // default defaultSeeds()
}

func (c Config) seeds() []Seed {
	if c.Seeds != nil {
		return c.Seeds
	}
	return defaultSeeds()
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
	return "Symlink every links.manifest entry of the Dotfiles checkout into $HOME, moving existing files to ~/" + BackupsRelative + "/<timestamp>/ first; copy seed files (e.g. omarchy shell.json) only when the live target is absent, never overwriting it."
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

type seedState int

const (
	seedOK seedState = iota
	seedMissing
	// seedLegacyLink is a symlink to the seed source, left over from when
	// the file was a manifest link: it still works until a writer replaces
	// it atomically, so Apply converts it to a regular copy (backing the
	// link up) and Verify reports it.
	seedLegacyLink
	// seedWrong is anything else (a directory, a symlink elsewhere, a
	// non-regular file): Apply refuses to touch it so a human resolves it.
	seedWrong
)

type seedFile struct {
	Seed
	source string
	target string
	state  seedState
}

func inspectSeedTarget(source, target string) (seedState, error) {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return seedMissing, nil
	}
	if err != nil {
		return 0, fmt.Errorf("inspect seed target: %w", err)
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		dest, err := os.Readlink(target)
		if err != nil {
			return 0, fmt.Errorf("read seed target link: %w", err)
		}
		if dest == source {
			return seedLegacyLink, nil
		}
		return seedWrong, nil
	case info.Mode().IsRegular():
		// Content is deliberately not compared: the live file belongs to
		// its writers and legitimately diverges from the seed.
		return seedOK, nil
	default:
		return seedWrong, nil
	}
}

func (s *Step) inspect(env *engine.Env) ([]link, []seedFile, error) {
	dotfiles, err := s.cfg.dotfilesDir(env)
	if err != nil {
		return nil, nil, err
	}
	manifest := filepath.Join(dotfiles, ManifestName)
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, nil, fmt.Errorf("read links manifest: %w", err)
	}
	entries, err := parseManifest(string(data))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", manifest, err)
	}

	links := make([]link, 0, len(entries))
	for _, entry := range entries {
		l := link{
			Entry:  entry,
			source: filepath.Join(dotfiles, "config", entry.Source),
			target: filepath.Join(env.Home, entry.Target),
		}
		if _, err := os.Lstat(l.source); err != nil {
			return nil, nil, fmt.Errorf("manifest source unavailable: %w", err)
		}
		if err := checkParent(l.target, dotfiles); err != nil {
			return nil, nil, err
		}
		if l.state, err = inspectTarget(l.source, l.target); err != nil {
			return nil, nil, err
		}
		links = append(links, l)
	}

	seeds := make([]seedFile, 0)
	for _, entry := range s.cfg.seeds() {
		sd := seedFile{
			Seed:   entry,
			source: filepath.Join(dotfiles, "config", filepath.FromSlash(entry.Source)),
			target: filepath.Join(env.Home, filepath.FromSlash(entry.Target)),
		}
		if _, err := os.Lstat(sd.source); err != nil {
			return nil, nil, fmt.Errorf("seed source unavailable: %w", err)
		}
		if err := checkParent(sd.target, dotfiles); err != nil {
			return nil, nil, err
		}
		if sd.state, err = inspectSeedTarget(sd.source, sd.target); err != nil {
			return nil, nil, err
		}
		seeds = append(seeds, sd)
	}
	return links, seeds, nil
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

func seedAction(sd seedFile) engine.Action {
	return engine.Action{
		Kind:        "seed_copy",
		Target:      sd.target,
		Description: fmt.Sprintf("copy seed ~/%s from %s (only because the live file is absent; later edits by its writers are kept)", sd.Target, sd.source),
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

func seedCount(seeds []seedFile) (pending, wrong int) {
	for _, sd := range seeds {
		switch sd.state {
		case seedMissing, seedLegacyLink:
			pending++
		case seedWrong:
			wrong++
		}
	}
	return pending, wrong
}

// Plan compares every manifest entry and seed file with $HOME without
// mutating. A seed target of the wrong type is reported as a pending
// seed_copy action; Apply refuses it instead of overwriting silently.
func (s *Step) Plan(_ context.Context, env *engine.Env) (engine.Plan, error) {
	links, seeds, err := s.inspect(env)
	if err != nil {
		return engine.Plan{}, err
	}
	pending, collisions := count(links)
	seedPending, seedWrongCount := seedCount(seeds)
	if pending == 0 && seedPending == 0 && seedWrongCount == 0 {
		return engine.Plan{
			Status:  engine.StateSatisfied,
			Summary: fmt.Sprintf("all %d dotfiles link(s) already in place", len(links)),
			Changes: []engine.Action{},
		}, nil
	}
	changes := make([]engine.Action, 0, pending+collisions+seedPending+seedWrongCount)
	for _, l := range links {
		if l.state == linkCollision {
			changes = append(changes, backupAction(l, "~/"+BackupsRelative+"/<timestamp>/"+l.Target))
		}
		if l.state != linkOK {
			changes = append(changes, linkAction(l))
		}
	}
	for _, sd := range seeds {
		if sd.state == seedMissing || sd.state == seedLegacyLink || sd.state == seedWrong {
			changes = append(changes, seedAction(sd))
		}
	}
	parts := make([]string, 0, 3)
	if pending > 0 {
		part := fmt.Sprintf("create %d link(s)", pending)
		if collisions > 0 {
			part += fmt.Sprintf(", backing up %d existing target(s)", collisions)
		}
		parts = append(parts, part)
	}
	if seedPending > 0 {
		parts = append(parts, fmt.Sprintf("copy %d seed file(s) that are absent", seedPending))
	}
	if seedWrongCount > 0 {
		parts = append(parts, fmt.Sprintf("%d seed target(s) need manual resolution", seedWrongCount))
	}
	return engine.Plan{
		Status:  engine.StatePending,
		Summary: strings.Join(parts, "; "),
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

func copySeed(source, target string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("read seed %s: %w", source, err)
	}
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".rn-setup-seed-*")
	if err != nil {
		return fmt.Errorf("create temp seed copy in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp seed copy: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp seed copy: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp seed copy: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp seed copy: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("install seed copy %s: %w", target, err)
	}
	return nil
}

// Apply re-inspects the machine, then backs up collisions and creates links,
// then copies any absent seed files. A seed target of the wrong type aborts
// before anything is changed.
func (s *Step) Apply(_ context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	links, seeds, err := s.inspect(env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	for _, sd := range seeds {
		if sd.state == seedWrong {
			return engine.ApplyOutcome{}, fmt.Errorf("seed target ~/%s exists but is not a regular file (directory or symlink elsewhere); resolve it by hand, the seed is never overwritten silently", sd.Target)
		}
	}
	pending, collisions := count(links)
	seedPending, _ := seedCount(seeds)
	if pending == 0 && seedPending == 0 {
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
	for _, sd := range seeds {
		if sd.state == seedOK {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(sd.target), 0o755); err != nil {
			return outcome, fmt.Errorf("create parent directory: %w", err)
		}
		if sd.state == seedLegacyLink {
			backup := filepath.Join(backupDir, filepath.FromSlash(sd.Target))
			if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
				return outcome, fmt.Errorf("create backup directory: %w", err)
			}
			if err := os.Rename(sd.target, backup); err != nil {
				return outcome, fmt.Errorf("back up legacy seed link: %w", err)
			}
			env.Log("backed up legacy seed link ~/%s to %s", sd.Target, backup)
			if err := copySeed(sd.source, sd.target); err != nil {
				if restoreErr := os.Rename(backup, sd.target); restoreErr != nil {
					return outcome, errors.Join(err, fmt.Errorf("restore legacy seed link: %w", restoreErr))
				}
				return outcome, err
			}
		} else if err := copySeed(sd.source, sd.target); err != nil {
			return outcome, err
		}
		env.Log("copied seed ~/%s from %s", sd.Target, sd.source)
		outcome.Applied = append(outcome.Applied, seedAction(sd))
	}
	outcome.Message = fmt.Sprintf("created %d link(s)", pending)
	if seedPending > 0 {
		outcome.Message += fmt.Sprintf("; copied %d seed file(s)", seedPending)
	}
	if collisions > 0 {
		outcome.Message += fmt.Sprintf("; backed up %d existing target(s) to %s", collisions, backupDir)
	}
	return outcome, nil
}

// Verify reports every missing or wrong link and every seed that is absent,
// still a legacy link, or of the wrong type. A regular seed file verifies
// regardless of content: divergence from the seed is the live writers' work.
func (s *Step) Verify(_ context.Context, env *engine.Env) (engine.VerifyResult, error) {
	links, seeds, err := s.inspect(env)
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
	for _, sd := range seeds {
		switch sd.state {
		case seedMissing:
			problems = append(problems, fmt.Sprintf("seed missing: ~/%s (expected a copy of %s, never a link)", sd.Target, sd.source))
		case seedLegacyLink:
			problems = append(problems, fmt.Sprintf("seed is a legacy link: ~/%s -> %s (re-run apply to convert it to a regular copy)", sd.Target, sd.source))
		case seedWrong:
			problems = append(problems, fmt.Sprintf("seed target wrong: ~/%s is not a regular file; resolve it by hand (the seed is never overwritten silently)", sd.Target))
		}
	}
	return engine.VerifyResult{StepID: ID, OK: len(problems) == 0, Problems: problems}, nil
}
