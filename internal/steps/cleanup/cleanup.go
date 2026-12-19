// Package cleanup implements the cleanup step: remove selected Omarchy
// preinstalled packages and desktop launchers, leaving everything else alone.
//
// Decisions mirror setup/modules/cleanup.sh in rmnicola/Dotfiles
// (decided 2026-12-19; see the rn-setup skill for rationale).
package cleanup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "cleanup"

// Packages are the preinstalled packages to remove if present.
var Packages = []string{
	"cliamp",
	"libreoffice-fresh",
	"flowtunes",
}

// Launchers are the desktop files to remove from the applications directory.
// Kept on purpose: aether, pinta, obsidian, omacut, monologue, omacalc,
// omawrite, hype, signed, fantasi, Activity Monitor (btop), Herdr, agents.
var Launchers = []string{
	"Basecamp.desktop",
	"ChatGPT.desktop",
	"Discord.desktop",
	"Google Contacts.desktop",
	"Google Maps.desktop",
	"Google Messages.desktop",
	"Google Photos.desktop",
	"HEY.desktop",
	"Netflix.desktop",
	"Spotify.desktop",
	"WhatsApp.desktop",
	"X.desktop",
	"YouTube.desktop",
	"Zoom.desktop",
	"Game Vibes.desktop",
}

// Step is the cleanup setup step.
type Step struct{}

// New returns a cleanup step.
func New() *Step { return &Step{} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Cleanup Omarchy preinstalls" }
func (s *Step) Destructive() bool { return true }
func (s *Step) Description() string {
	return "Remove selected Omarchy preinstalled packages (cliamp, libreoffice-fresh, flowtunes) and desktop launchers; keep all other apps and agents untouched."
}

func inspectPackages(ctx context.Context, env *engine.Env) ([]string, error) {
	installed := make([]string, 0, len(Packages))
	for _, pkg := range Packages {
		ok, err := packageInstalled(ctx, env, pkg)
		if err != nil {
			return nil, err
		}
		if ok {
			installed = append(installed, pkg)
		}
	}
	return installed, nil
}

func packageInstalled(ctx context.Context, env *engine.Env, pkg string) (bool, error) {
	res, err := env.Runner.Run(ctx, "pacman", "-Q", "--", pkg)
	if err != nil {
		return false, fmt.Errorf("checking package %s with pacman: %w", pkg, err)
	}
	return res.ExitCode == 0, nil
}

func launcherExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("stat %s: %w", path, err)
}

func inspectLaunchers(env *engine.Env) ([]string, error) {
	dir := env.LaunchersDir()
	existing := make([]string, 0, len(Launchers))
	for _, file := range Launchers {
		ok, err := launcherExists(filepath.Join(dir, file))
		if err != nil {
			return nil, err
		}
		if ok {
			existing = append(existing, file)
		}
	}
	return existing, nil
}

func packageActions(installed []string) []engine.Action {
	actions := make([]engine.Action, 0, len(installed))
	for _, pkg := range installed {
		actions = append(actions, engine.Action{
			Kind:        "package_remove",
			Target:      pkg,
			Description: "remove package " + pkg,
		})
	}
	return actions
}

func launcherActions(env *engine.Env, existing []string) []engine.Action {
	dir := env.LaunchersDir()
	actions := make([]engine.Action, 0, len(existing))
	for _, file := range existing {
		actions = append(actions, engine.Action{
			Kind:        "launcher_remove",
			Target:      filepath.Join(dir, file),
			Description: "remove launcher " + file,
		})
	}
	return actions
}

func summarize(pkgCount, launcherCount int) string {
	if pkgCount == 0 && launcherCount == 0 {
		return "no packages or launchers need removal"
	}
	parts := make([]string, 0, 2)
	if pkgCount > 0 {
		parts = append(parts, fmt.Sprintf("%d package(s)", pkgCount))
	}
	if launcherCount > 0 {
		parts = append(parts, fmt.Sprintf("%d launcher(s)", launcherCount))
	}
	return "remove " + strings.Join(parts, " and ")
}

// Plan inspects installed packages and existing launchers without mutating.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	installed, err := inspectPackages(ctx, env)
	if err != nil {
		return engine.Plan{}, err
	}
	existing, err := inspectLaunchers(env)
	if err != nil {
		return engine.Plan{}, err
	}

	changes := make([]engine.Action, 0, len(installed)+len(existing))
	changes = append(changes, packageActions(installed)...)
	changes = append(changes, launcherActions(env, existing)...)

	plan := engine.Plan{
		Status:       engine.StateSatisfied,
		Summary:      summarize(len(installed), len(existing)),
		Changes:      changes,
		RequiresRoot: len(installed) > 0,
	}
	if len(changes) > 0 {
		plan.Status = engine.StatePending
	}
	if len(installed) > 0 {
		argv := []string{"pacman", "-Rns", "--noconfirm", "--"}
		argv = append(argv, installed...)
		plan.RootArgv = argv
	}
	return plan, nil
}

// Apply removes packages first (requiring root only when packages are
// installed), then removes the selected launchers.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	installed, err := inspectPackages(ctx, env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	existing, err := inspectLaunchers(env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}

	outcome := engine.ApplyOutcome{}
	applied := make([]engine.Action, 0, len(installed)+len(existing))

	if len(installed) > 0 {
		argv := append([]string{"pacman", "-Rns", "--noconfirm", "--"}, installed...)
		if !env.IsRoot {
			return outcome, &engine.RootRequiredError{
				StepID: ID,
				Reason: "root privileges required to remove packages: " + strings.Join(installed, ", "),
				Argv:   append([]string{"sudo"}, argv...),
			}
		}
		env.Log("removing packages: %s", strings.Join(installed, " "))
		res, err := env.Runner.Run(ctx, argv[0], argv[1:]...)
		if err != nil {
			return outcome, fmt.Errorf("removing packages with pacman: %w", err)
		}
		if res.ExitCode != 0 {
			detail := strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
			return outcome, fmt.Errorf("pacman -Rns exited with status %d: %s", res.ExitCode, detail)
		}
		for _, pkg := range installed {
			still, err := packageInstalled(ctx, env, pkg)
			if err != nil {
				return outcome, err
			}
			if still {
				return outcome, fmt.Errorf("package still installed after cleanup: %s", pkg)
			}
		}
		applied = append(applied, packageActions(installed)...)
	} else {
		env.Log("cleanup packages already absent")
	}

	dir := env.LaunchersDir()
	for _, file := range existing {
		path := filepath.Join(dir, file)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return outcome, fmt.Errorf("remove launcher %s: %w", file, err)
		}
		env.Log("removed launcher %s", file)
	}
	if len(existing) > 0 {
		applied = append(applied, launcherActions(env, existing)...)
	} else {
		env.Log("cleanup launchers already absent")
	}

	outcome.Applied = applied
	switch {
	case len(applied) == 0:
		outcome.Message = "nothing to remove"
	case len(installed) > 0 && len(existing) > 0:
		outcome.Message = fmt.Sprintf("removed %d package(s) and %d launcher(s)", len(installed), len(existing))
	case len(installed) > 0:
		outcome.Message = fmt.Sprintf("removed %d package(s)", len(installed))
	default:
		outcome.Message = fmt.Sprintf("removed %d launcher(s)", len(existing))
	}
	return outcome, nil
}

// Verify checks that none of the selected packages or launchers remain.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	problems := make([]string, 0)
	for _, pkg := range Packages {
		installed, err := packageInstalled(ctx, env, pkg)
		if err != nil {
			return engine.VerifyResult{}, err
		}
		if installed {
			problems = append(problems, "package still installed: "+pkg)
		}
	}
	dir := env.LaunchersDir()
	for _, file := range Launchers {
		exists, err := launcherExists(filepath.Join(dir, file))
		if err != nil {
			return engine.VerifyResult{}, err
		}
		if exists {
			problems = append(problems, "launcher still present: "+file)
		}
	}
	return engine.VerifyResult{
		StepID:   ID,
		OK:       len(problems) == 0,
		Problems: problems,
	}, nil
}
