// Package calendar installs the tmn73.calendar shell plugin, which the bar
// clock from Dotfiles (rnicola.clock) is built on. It is added but not
// enabled: the clock loads its files, and `omarchy plugin update` keeps it
// current. Connecting a Google account stays a manual step of the plugin.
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
	return "Add the tmn73.calendar shell plugin that the Dotfiles bar clock is built on, then reload the shell. Connecting the Google account is done by hand with rn-agenda-contas, from Dotfiles."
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

// Plan looks only at the plugin folder, so it works offline.
func (s *Step) Plan(_ context.Context, env *engine.Env) (engine.Plan, error) {
	if installed(env) {
		return engine.Plan{Status: engine.StateSatisfied, Summary: PluginID + " present", Changes: []engine.Action{}}, nil
	}
	return engine.Plan{Status: engine.StatePending, Summary: "add " + PluginID, Changes: []engine.Action{addAction(env)}}, nil
}

// Apply adds the plugin and restarts the shell, which loaded the clock
// without it.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	if installed(env) {
		return engine.ApplyOutcome{Message: PluginID + " already present"}, nil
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
	message := "added " + PluginID + "; connect Google in a terminal with rn-agenda-contas"
	if res, err := env.Runner.Run(ctx, "omarchy", "restart", "shell"); err != nil || res.ExitCode != 0 {
		message += "; the shell did not restart, run: omarchy restart shell"
	}
	return engine.ApplyOutcome{Applied: []engine.Action{addAction(env)}, Message: message}, nil
}

// Verify checks that the clock can find the plugin.
func (s *Step) Verify(_ context.Context, env *engine.Env) (engine.VerifyResult, error) {
	if installed(env) {
		return engine.VerifyResult{StepID: ID, OK: true}, nil
	}
	return engine.VerifyResult{StepID: ID, Problems: []string{PluginID + " missing, so the bar has no clock; run: " + engine.ShellJoin(env.ApplyArgv(ID))}}, nil
}
