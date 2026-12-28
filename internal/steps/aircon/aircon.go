// Package aircon implements the manual sign-in step of the air conditioner
// bar plugin (rnicola.aircon): the personal access token of LG's official
// ThinQ Connect API.
//
// The plugin and its rn-aircon-token helper come from Dotfiles through
// the links step. The helper opens the browser, checks the token with LG and
// keeps it in $XDG_CONFIG_HOME/omarchy/aircon/token (0600). rn-setup never
// sees it.
package aircon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "aircon"

const (
	checkTimeout   = 40 * time.Second
	captureTimeout = 11 * time.Minute
)

// Step signs the air conditioner plugin in to LG.
type Step struct{}

// New returns the aircon step.
func New() *Step { return &Step{} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Air conditioner sign-in (LG ThinQ)" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Sign the air conditioner bar plugin in to LG: the ThinQ access token, kept in $XDG_CONFIG_HOME/omarchy/aircon/token and never printed. Manual step: opens the browser from a terminal; agent/TUI runs return the exact command instead."
}

func tokenPath(env *engine.Env) string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(env.Home, ".config")
	}
	return filepath.Join(base, "omarchy", "aircon", "token")
}

func helperPath(env *engine.Env) string {
	return filepath.Join(env.Home, ".local", "bin", "rn-aircon-token")
}

func tokenSaved(env *engine.Env) bool {
	info, err := os.Stat(tokenPath(env))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func tokenPerm(env *engine.Env) (os.FileMode, bool) {
	info, err := os.Stat(tokenPath(env))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return 0, false
	}
	return info.Mode().Perm(), true
}

func chmodAction(env *engine.Env, perm os.FileMode) engine.Action {
	return engine.Action{
		Kind:   "token_chmod",
		Target: tokenPath(env),
		Description: fmt.Sprintf("restrict the LG ThinQ access token in %s to mode 0600 (currently %#o); the token itself is unchanged",
			tokenPath(env), perm),
	}
}

func saveAction(env *engine.Env) engine.Action {
	return engine.Action{
		Kind:        "secret_store",
		Target:      tokenPath(env),
		Description: "create the LG ThinQ access token in the browser and save it; it is never printed, logged or versioned",
	}
}

func linksCommand(env *engine.Env) string {
	return engine.ShellJoin(env.ApplyArgv("links"))
}

// Plan looks only at the saved file, so it works offline. A saved token
// with the wrong permissions is pending work (a chmod), not satisfied.
func (s *Step) Plan(_ context.Context, env *engine.Env) (engine.Plan, error) {
	if perm, saved := tokenPerm(env); saved {
		if perm != 0o600 {
			return engine.Plan{
				Status:  engine.StatePending,
				Summary: fmt.Sprintf("restrict the LG ThinQ access token in %s to mode 0600 (currently %#o)", tokenPath(env), perm),
				Changes: []engine.Action{chmodAction(env, perm)},
			}, nil
		}
		return engine.Plan{
			Status:  engine.StateSatisfied,
			Summary: "LG ThinQ access token present (" + tokenPath(env) + ")",
			Changes: []engine.Action{},
		}, nil
	}
	return engine.Plan{
		Status:  engine.StatePending,
		Summary: "save the LG ThinQ access token — manual step; run in a terminal",
		Changes: []engine.Action{saveAction(env)},
	}, nil
}

// Apply fixes the token permissions when they drifted, and otherwise opens
// the token capture, on human runs only.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	if perm, saved := tokenPerm(env); saved {
		if perm != 0o600 {
			if err := os.Chmod(tokenPath(env), 0o600); err != nil {
				return engine.ApplyOutcome{}, fmt.Errorf("restrict the LG ThinQ access token permissions: %w", err)
			}
			return engine.ApplyOutcome{
				Applied: []engine.Action{chmodAction(env, perm)},
				Message: fmt.Sprintf("restricted the LG ThinQ access token in %s from mode %#o to 0600; the token itself is unchanged", tokenPath(env), perm),
			}, nil
		}
		return engine.ApplyOutcome{Message: "LG ThinQ access token already present"}, nil
	}
	if !env.Interactive {
		return engine.ApplyOutcome{}, &engine.ManualRequiredError{
			StepID: ID,
			Reason: "creating the LG token needs a human in the browser; agent, piped and TUI runs never open it",
			Argv:   env.ApplyArgv(ID),
		}
	}
	if _, err := os.Stat(helperPath(env)); err != nil {
		return engine.ApplyOutcome{}, fmt.Errorf("helper %s not found; run first: %s", helperPath(env), linksCommand(env))
	}
	env.Log("opening the LG ThinQ token page in the browser")
	ctx, cancel := context.WithTimeout(ctx, captureTimeout)
	defer cancel()
	res, err := engine.RunInteractive(ctx, env, helperPath(env), "--timeout", "600")
	if err != nil {
		return engine.ApplyOutcome{}, fmt.Errorf("rn-aircon-token: %w", err)
	}
	if res.ExitCode != 0 || !tokenSaved(env) {
		return engine.ApplyOutcome{}, fmt.Errorf("the LG token was not saved: %s", reason(res))
	}
	return engine.ApplyOutcome{
		Applied: []engine.Action{saveAction(env)},
		Message: "saved the LG ThinQ access token; it survives reboots",
	}, nil
}

// Verify checks permissions and asks LG whether the token still works. Being
// offline is not a problem of the setup.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	var problems []string
	retry := engine.ShellJoin(env.ApplyArgv(ID))
	info, err := os.Stat(tokenPath(env))
	if err != nil {
		problems = append(problems, "LG ThinQ access token missing; run in a terminal: "+retry)
		return engine.VerifyResult{StepID: ID, Problems: problems}, nil
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		problems = append(problems, fmt.Sprintf("%s has mode %#o, want 0600", tokenPath(env), perm))
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	res, err := env.Runner.Run(ctx, helperPath(env), "--check-only")
	if err != nil {
		problems = append(problems, "rn-aircon-token could not run; run: "+linksCommand(env))
	} else if res.ExitCode != 0 && !strings.Contains(res.Stderr, "(network:") {
		problems = append(problems, fmt.Sprintf("LG no longer accepts the token; delete %s and run in a terminal: %s", tokenPath(env), retry))
	}
	return engine.VerifyResult{StepID: ID, OK: len(problems) == 0, Problems: problems}, nil
}

// reason extracts the helper's failure message; it never prints the token.
func reason(res engine.CmdResult) string {
	lines := strings.Split(strings.TrimSpace(res.Stderr), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last
	}
	return fmt.Sprintf("helper exited with code %d", res.ExitCode)
}
