// Package engine contains the shared step model and execution engine used by
// both the human TUI and the non-interactive agent CLI.
package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// State describes whether a step still needs changes on this machine.
type State string

const (
	StatePending   State = "pending"
	StateSatisfied State = "satisfied"
)

// Action is one concrete, reviewable change a step plans to make.
type Action struct {
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Description string `json:"description"`
}

// Plan is the read-only result of inspecting the machine for one step.
// It must never mutate anything.
type Plan struct {
	StepID       string   `json:"step_id"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Destructive  bool     `json:"destructive"`
	Status       State    `json:"status"`
	Summary      string   `json:"summary"`
	Changes      []Action `json:"changes"`
	RequiresRoot bool     `json:"requires_root"`
	RootArgv     []string `json:"root_argv,omitempty"`
	RootCommand  string   `json:"root_command,omitempty"`
}

// VerifyResult is the read-only postcondition check for one step.
type VerifyResult struct {
	StepID   string   `json:"step_id"`
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
}

// ApplyOutcome is returned by Step.Apply after performing the planned changes.
type ApplyOutcome struct {
	Applied []Action `json:"applied,omitempty"`
	Message string   `json:"message,omitempty"`
}

// ApplyResult is the engine-level result of applying (or dry-running) a step.
type ApplyResult struct {
	StepID       string        `json:"step_id"`
	Title        string        `json:"title"`
	Status       string        `json:"status"` // applied | satisfied | dry_run | root_required | manual_required
	DryRun       bool          `json:"dry_run"`
	Destructive  bool          `json:"destructive"`
	RequiresRoot bool          `json:"requires_root"`
	RootCommand  string        `json:"root_command,omitempty"`
	Command      string        `json:"command,omitempty"` // what to run by hand when root_required or manual_required
	Changes      []Action      `json:"changes"`
	Applied      []Action      `json:"applied,omitempty"`
	Message      string        `json:"message,omitempty"`
	Verify       *VerifyResult `json:"verify,omitempty"`
}

// StepInfo is static metadata plus current status for list/status output.
type StepInfo struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Destructive    bool     `json:"destructive"`
	Status         State    `json:"status"`
	PendingChanges int      `json:"pending_changes"`
	RequiresRoot   bool     `json:"requires_root"`
	RootCommand    string   `json:"root_command,omitempty"`
	Changes        []Action `json:"changes"`
	Error          string   `json:"error,omitempty"`
}

// StepStatus adds verification details to StepInfo.
type StepStatus struct {
	StepInfo
	VerifyOK bool     `json:"verify_ok"`
	Problems []string `json:"problems,omitempty"`
}

// Step is the declarative contract every setup step implements.
//
// Implementations live under internal/steps/<id>. A step must be idempotent:
// Plan reports no changes once the step is satisfied, Apply is a no-op, and
// Verify passes. Plan and Verify must be strictly read-only.
type Step interface {
	ID() string
	Title() string
	Description() string
	// Destructive reports whether applying the step removes files, packages
	// or other user data.
	Destructive() bool
	// Plan inspects the machine and reports the exact changes needed.
	Plan(ctx context.Context, env *Env) (Plan, error)
	// Apply performs the changes. When env.IsRoot is false and privileged work
	// is required, it must return a *RootRequiredError before making any
	// non-root changes, so callers never escalate silently.
	Apply(ctx context.Context, env *Env, plan Plan) (ApplyOutcome, error)
	// Verify checks the postconditions without changing anything.
	Verify(ctx context.Context, env *Env) (VerifyResult, error)
}

// Env carries machine/user context and injectable dependencies into steps.
type Env struct {
	// Home is the bounded user home directory (normally $HOME).
	Home string
	// ApplicationsDir is the desktop launcher directory. When empty, steps use
	// $HOME/.local/share/applications.
	ApplicationsDir string
	// Runner executes external commands. Tests inject a fake implementation.
	Runner Runner
	// IsRoot reports whether the current process already has root privileges.
	IsRoot bool
	// Interactive reports that a human is present on a real terminal and
	// the step may prompt for input (e.g. a hidden password). It is set by
	// the human CLI only: never in --json/agent mode and never by the TUI,
	// so automated runs can never block on (or leak through) a prompt.
	Interactive bool
	// Profile is the machine profile from $RN_SETUP_PROFILE ("laptop"
	// selects the laptop profile; empty/other means the desktop default).
	// Steps use LaptopProfile to skip desktop-only work.
	Profile string
	// Exe is how to call this program from a shell; empty means "rn-setup".
	Exe string
	// Logf receives human-readable progress logs. It may be nil.
	Logf func(format string, args ...any)
}

// ApplyArgv is the command that applies one step by hand.
func (e *Env) ApplyArgv(stepID string) []string {
	exe := e.Exe
	if exe == "" {
		exe = "rn-setup"
	}
	return []string{exe, "apply", "--only", stepID, "--yes"}
}

// Log emits a progress log if a logger is configured.
func (e *Env) Log(format string, args ...any) {
	if e != nil && e.Logf != nil {
		e.Logf(format, args...)
	}
}

// ProfileEnvVar names the environment variable that selects the machine
// profile (see Env.Profile).
const ProfileEnvVar = "RN_SETUP_PROFILE"

// LaptopProfile reports whether this environment runs under the laptop
// profile, where desktop-only decisions do not apply (no TPM auto-unlock,
// the onboard Bluetooth stays enabled). Everything else, including the
// empty default, is the desktop profile.
func (e *Env) LaptopProfile() bool {
	return e != nil && strings.EqualFold(strings.TrimSpace(e.Profile), "laptop")
}

// LaunchersDir returns the applications directory for this environment.
func (e *Env) LaunchersDir() string {
	if e.ApplicationsDir != "" {
		return e.ApplicationsDir
	}
	return filepath.Join(e.Home, ".local", "share", "applications")
}

// CmdResult captures the outcome of an external command. A non-zero exit code
// is data, not a Go error; err is reserved for failures to start/run.
type CmdResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner abstracts external command execution so steps are testable.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (CmdResult, error)
}

// InteractiveRunner is a Runner that can hand the terminal to a command.
type InteractiveRunner interface {
	RunInteractive(ctx context.Context, name string, args ...string) (CmdResult, error)
}

// RunInteractive runs a command that talks to the user. Runner.Run captures the
// output, which would hide a question and look like a hang. Call it only when
// env.Interactive is set. The result carries no output.
func RunInteractive(ctx context.Context, env *Env, name string, args ...string) (CmdResult, error) {
	if r, ok := env.Runner.(InteractiveRunner); ok {
		return r.RunInteractive(ctx, name, args...)
	}
	return env.Runner.Run(ctx, name, args...)
}

// RootRequiredError is returned when a step needs root but the process is not
// running as root. Callers must not invoke sudo/pkexec automatically; they
// either show Argv to the user (TUI, after explicit confirmation) or surface
// the structured error (agent CLI).
type RootRequiredError struct {
	StepID string   `json:"step"`
	Reason string   `json:"reason"`
	Argv   []string `json:"argv"`
}

// Command returns the shell-ready command display for this error.
func (e *RootRequiredError) Command() string {
	return ShellJoin(e.Argv)
}

func (e *RootRequiredError) Error() string {
	if e.Command() != "" {
		return fmt.Sprintf("root privileges required for step %s: %s (run: %s)", e.StepID, e.Reason, e.Command())
	}
	return fmt.Sprintf("root privileges required for step %s: %s", e.StepID, e.Reason)
}

// ManualRequiredError is returned when a step needs a human on a terminal
// (e.g. typing a secret at a hidden prompt) but the current run cannot
// prompt: agent/--json mode, a non-TTY pipeline, or the TUI. Callers must
// surface Argv as the exact command to run by hand; nothing is prompted
// for or changed automatically.
type ManualRequiredError struct {
	StepID string   `json:"step"`
	Reason string   `json:"reason"`
	Argv   []string `json:"argv"`
}

// Command returns the shell-ready command display for this error.
func (e *ManualRequiredError) Command() string {
	return ShellJoin(e.Argv)
}

func (e *ManualRequiredError) Error() string {
	if e.Command() != "" {
		return fmt.Sprintf("step %s must be run manually in a terminal: %s (run: %s)", e.StepID, e.Reason, e.Command())
	}
	return fmt.Sprintf("step %s must be run manually in a terminal: %s", e.StepID, e.Reason)
}

// ShellJoin renders an argv as a copy-pasteable shell command.
func ShellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = shellQuote(arg)
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		switch r {
		case '_', '.', '/', ':', '@', '%', '+', '=', ',', '-':
			continue
		default:
			safe = false
		}
		if !safe {
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
