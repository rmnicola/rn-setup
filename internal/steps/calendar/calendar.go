// Package calendar installs the tmn73.calendar shell plugin, which the bar
// clock from Dotfiles (rnicola.clock) is built on. It is added but not
// enabled: the clock loads its files. The plugin is pinned to a specific
// upstream commit (the repo has no tags): `omarchy plugin add` clones HEAD,
// then the step checks out the pin, so a fresh machine reproduces the same
// code instead of whatever HEAD is that day. Updating the pin is explicit:
// bump PluginCommit after reviewing the new commit. Connecting a Google
// account stays a manual step of the plugin.
package calendar

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rmnicola/rn-setup/internal/engine"
)

const (
	// ID is the stable step identifier used with --only.
	ID = "calendar"
	// PluginID is the plugin's folder name.
	PluginID = "tmn73.calendar"
	// PluginURL is the plugin's repository.
	PluginURL = "https://github.com/tmn73/omarchy-calendar.git"
	// PluginCommit is the pinned upstream commit (manifest 0.10.2 there).
	// Bump it deliberately after reviewing the new upstream commit;
	// `omarchy plugin update` would move past the pin.
	PluginCommit = "318433495c6198ebb5e3d40e78826786a48b60c6"

	addTimeout = 3 * time.Minute
)

// Step installs the calendar plugin.
type Step struct{}

// New returns the calendar step.
func New() *Step { return &Step{} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Bar calendar (Google Calendar)" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Add the tmn73.calendar shell plugin that the Dotfiles bar clock is built on, check out its pinned commit " + PluginCommit[:7] + ", then reload the shell. Connecting the Google account is done by hand with rn-agenda-contas, from Dotfiles."
}

func pluginDir(env *engine.Env) string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(env.Home, ".config")
	}
	return filepath.Join(base, "omarchy", "plugins", PluginID)
}

func installed(env *engine.Env) bool {
	info, err := os.Stat(filepath.Join(pluginDir(env), "BarWidget.qml"))
	return err == nil && info.Mode().IsRegular()
}

func addAction(env *engine.Env) engine.Action {
	return engine.Action{
		Kind:        "plugin_add",
		Target:      pluginDir(env),
		Description: "add the calendar plugin from " + PluginURL,
	}
}

func pinAction(env *engine.Env) engine.Action {
	return engine.Action{
		Kind:        "plugin_pin",
		Target:      pluginDir(env),
		Description: "check out the pinned calendar commit " + PluginCommit,
	}
}

// gitHead returns the plugin clone's HEAD commit. ok is false when git
// cannot answer (no repo, no git): callers then fall back to the
// folder-presence check instead of failing an otherwise offline plan.
func gitHead(ctx context.Context, env *engine.Env) (head string, ok bool) {
	res, err := env.Runner.Run(ctx, "git", "-C", pluginDir(env), "rev-parse", "HEAD")
	if err != nil || res.ExitCode != 0 {
		return "", false
	}
	head = strings.TrimSpace(res.Stdout)
	return head, head != ""
}

func checkoutPin(ctx context.Context, env *engine.Env) error {
	res, err := env.Runner.Run(ctx, "git", "-C", pluginDir(env), "checkout", "--detach", PluginCommit)
	if err != nil {
		return fmt.Errorf("git checkout of the pinned calendar commit: %w", err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = fmt.Sprintf("exit status %d", res.ExitCode)
		}
		return fmt.Errorf("git checkout of the pinned calendar commit %s failed: %s", PluginCommit, detail)
	}
	if head, ok := gitHead(ctx, env); !ok || head != PluginCommit {
		return fmt.Errorf("calendar plugin is at %q after checkout, want the pinned %s", head, PluginCommit)
	}
	return nil
}

func restartShellNote(ctx context.Context, env *engine.Env) string {
	if res, err := env.Runner.Run(ctx, "omarchy", "restart", "shell"); err != nil || res.ExitCode != 0 {
		return "; the shell did not restart, run: omarchy restart shell"
	}
	return ""
}

// Plan looks only at the plugin folder (and its local git HEAD), so it
// works offline.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	if installed(env) {
		if head, ok := gitHead(ctx, env); ok && head != PluginCommit {
			return engine.Plan{Status: engine.StatePending, Summary: "pin " + PluginID + " to " + PluginCommit[:7] + " (currently " + head[:min(7, len(head))] + ")", Changes: []engine.Action{pinAction(env)}}, nil
		}
		return engine.Plan{Status: engine.StateSatisfied, Summary: PluginID + " present", Changes: []engine.Action{}}, nil
	}
	return engine.Plan{Status: engine.StatePending, Summary: "add " + PluginID, Changes: []engine.Action{addAction(env)}}, nil
}

// Apply adds the plugin when absent, checks out the pinned commit, and
// restarts the shell, which loaded the clock without it (or with the old
// pin). A plugin already at the pin — or whose git state cannot be read —
// is a no-op.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	if installed(env) {
		head, ok := gitHead(ctx, env)
		if !ok || head == PluginCommit {
			return engine.ApplyOutcome{Message: PluginID + " already present"}, nil
		}
		ctx, cancel := context.WithTimeout(ctx, addTimeout)
		defer cancel()
		if err := checkoutPin(ctx, env); err != nil {
			return engine.ApplyOutcome{}, err
		}
		message := "pinned " + PluginID + " to " + PluginCommit[:7]
		message += restartShellNote(ctx, env)
		return engine.ApplyOutcome{Applied: []engine.Action{pinAction(env)}, Message: message}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, addTimeout)
	defer cancel()
	res, err := env.Runner.Run(ctx, "omarchy", "plugin", "add", PluginURL, "--yes")
	if err != nil {
		return engine.ApplyOutcome{}, fmt.Errorf("omarchy plugin add: %w", err)
	}
	if res.ExitCode != 0 || !installed(env) {
		return engine.ApplyOutcome{}, fmt.Errorf("%s was not added (exit code %d): %s", PluginID, res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	applied := []engine.Action{addAction(env)}
	if err := checkoutPin(ctx, env); err != nil {
		return engine.ApplyOutcome{Applied: applied}, fmt.Errorf("%s was added but not pinned: %w", PluginID, err)
	}
	applied = append(applied, pinAction(env))
	message := "added " + PluginID + " at the pinned commit " + PluginCommit[:7] + "; connect Google in a terminal with rn-agenda-contas"
	message += restartShellNote(ctx, env)
	return engine.ApplyOutcome{Applied: applied, Message: message}, nil
}

// Verify checks that the clock can find the plugin, at the pinned commit
// when git can answer.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	if !installed(env) {
		return engine.VerifyResult{StepID: ID, Problems: []string{PluginID + " missing, so the bar has no clock; run: " + engine.ShellJoin(env.ApplyArgv(ID))}}, nil
	}
	if head, ok := gitHead(ctx, env); ok && head != PluginCommit {
		return engine.VerifyResult{StepID: ID, Problems: []string{fmt.Sprintf("%s at %s, want the pinned %s; run: %s", PluginID, head, PluginCommit, engine.ShellJoin(env.ApplyArgv(ID)))}}, nil
	}
	return engine.VerifyResult{StepID: ID, OK: true}, nil
}
