// Package cli implements the non-interactive agent CLI and dispatches to the
// human TUI. It never prompts for input or passwords in non-interactive mode
// and never invokes sudo/pkexec automatically.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps"
	"github.com/rmnicola/rn-setup/internal/system"
)

// Exit codes are stable and documented in README.md.
const (
	ExitOK              = 0
	ExitFailure         = 1
	ExitUsage           = 2
	ExitRootRequired    = 3
	ExitConfirmRequired = 4
	ExitManualRequired  = 5
)

const programName = "rn-setup"

// App holds CLI dependencies so commands can be tested without touching the
// real system or TTY.
type App struct {
	Version string
	Stdout  io.Writer
	Stderr  io.Writer
	// NewEngine builds the engine. Defaults to the real system environment.
	NewEngine func() (*engine.Engine, error)
	// IsTTY reports whether stdin/stdout are an interactive terminal.
	IsTTY func() bool
	// RunTUI launches the interactive TUI. Injected by main/tests.
	RunTUI func(*engine.Engine) error
}

// NewApp returns an App wired to the real system. runTUI may be nil, in which
// case the tui command reports that the TUI is unavailable.
func NewApp(version string, runTUI func(*engine.Engine) error) *App {
	return &App{
		Version: version,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		IsTTY:   defaultIsTTY,
		RunTUI:  runTUI,
		NewEngine: func() (*engine.Engine, error) {
			env, err := system.NewEnv()
			if err != nil {
				return nil, err
			}
			return engine.New(env, steps.All()...), nil
		},
	}
}

func defaultIsTTY() bool {
	return system.IsTerminal(os.Stdin) && system.IsTerminal(os.Stdout)
}

type flags struct {
	json   bool
	only   []string
	dryRun bool
	yes    bool
	help   bool
}

type usageError struct {
	msg string
}

func (e *usageError) Error() string { return e.msg }

// Run executes the CLI with args (excluding argv[0]) and returns an exit code.
func (a *App) Run(args []string) int {
	jsonRequested := hasJSONFlag(args)

	cmd := ""
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		rest = args[1:]
	} else if len(args) > 0 {
		// Root-level flags such as --help are handled as empty command.
		cmd = ""
	}

	switch cmd {
	case "":
		if len(args) == 0 {
			if a.IsTTY != nil && a.IsTTY() {
				return a.runTUI(jsonRequested)
			}
			fmt.Fprint(a.Stdout, helpText())
			return ExitOK
		}
		f, err := parseFlags(rest)
		if err != nil {
			return a.fail(err, jsonRequested, "invalid_usage", ExitUsage, nil)
		}
		if f.help {
			fmt.Fprint(a.Stdout, helpText())
			return ExitOK
		}
		return a.fail(&usageError{msg: "missing command (expected list, plan, apply, verify, status, tui, version or help)"}, jsonRequested, "invalid_usage", ExitUsage, nil)
	case "help", "--help", "-h":
		fmt.Fprint(a.Stdout, helpText())
		return ExitOK
	case "version":
		return a.cmdVersion(rest)
	case "tui":
		return a.cmdTUI(rest)
	case "list", "plan", "apply", "verify", "status":
		return a.cmdSetup(cmd, rest)
	default:
		return a.fail(&usageError{msg: fmt.Sprintf("unknown command %q", cmd)}, jsonRequested, "invalid_usage", ExitUsage, nil)
	}
}

// errEmptyOnly keeps `--only "$unset"` from selecting every step.
var errEmptyOnly = &usageError{msg: "--only needs at least one step id"}

func parseFlags(args []string) (flags, error) {
	var f flags
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			f.json = true
		case arg == "--json=true":
			f.json = true
		case arg == "--json=false":
			f.json = false
		case arg == "--dry-run":
			f.dryRun = true
		case arg == "--yes" || arg == "-y":
			f.yes = true
		case arg == "--help" || arg == "-h":
			f.help = true
		case arg == "--only":
			if i+1 >= len(args) {
				return f, &usageError{msg: "--only requires a step id (comma-separated)"}
			}
			i++
			ids := splitOnly(args[i])
			if len(ids) == 0 {
				return f, errEmptyOnly
			}
			f.only = append(f.only, ids...)
		case strings.HasPrefix(arg, "--only="):
			ids := splitOnly(strings.TrimPrefix(arg, "--only="))
			if len(ids) == 0 {
				return f, errEmptyOnly
			}
			f.only = append(f.only, ids...)
		case strings.HasPrefix(arg, "-"):
			return f, &usageError{msg: fmt.Sprintf("unknown flag %q", arg)}
		default:
			return f, &usageError{msg: fmt.Sprintf("unexpected argument %q", arg)}
		}
	}
	return f, nil
}

func hasJSONFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--json" || arg == "--json=true" {
			return true
		}
	}
	return false
}

func splitOnly(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) engine() (*engine.Engine, error) {
	if a.NewEngine == nil {
		return nil, errors.New("engine factory not configured")
	}
	return a.NewEngine()
}

func (a *App) selectSteps(eng *engine.Engine, only []string) ([]engine.Step, error) {
	return eng.Select(only)
}

func (a *App) cmdVersion(args []string) int {
	f, err := parseFlags(args)
	if err != nil {
		return a.fail(err, hasJSONFlag(args), "invalid_usage", ExitUsage, nil)
	}
	if f.help {
		fmt.Fprint(a.Stdout, helpText())
		return ExitOK
	}
	if f.json {
		return a.respondJSON(map[string]any{"ok": true, "name": programName, "version": a.Version})
	}
	fmt.Fprintf(a.Stdout, "%s %s\n", programName, a.Version)
	return ExitOK
}

func (a *App) cmdTUI(args []string) int {
	f, err := parseFlags(args)
	if err != nil {
		return a.fail(err, hasJSONFlag(args), "invalid_usage", ExitUsage, nil)
	}
	if f.help {
		fmt.Fprint(a.Stdout, helpText())
		return ExitOK
	}
	if f.json {
		return a.fail(&usageError{msg: "tui does not support --json; use the agent subcommands (list, plan, apply, verify, status)"}, true, "invalid_usage", ExitUsage, nil)
	}
	if a.IsTTY == nil || !a.IsTTY() {
		return a.fail(&usageError{msg: "tui requires an interactive terminal (stdin and stdout must be a TTY)"}, false, "tui_requires_terminal", ExitUsage, nil)
	}
	return a.runTUI(false)
}

func (a *App) runTUI(jsonMode bool) int {
	if jsonMode {
		return a.fail(&usageError{msg: "tui does not support --json"}, true, "invalid_usage", ExitUsage, nil)
	}
	if a.RunTUI == nil {
		return a.fail(&usageError{msg: "interactive TUI is unavailable in this build"}, false, "tui_unavailable", ExitFailure, nil)
	}
	eng, err := a.engine()
	if err != nil {
		return a.fail(err, false, "internal_error", ExitFailure, nil)
	}
	if err := a.RunTUI(eng); err != nil {
		return a.fail(err, false, "tui_failed", ExitFailure, nil)
	}
	return ExitOK
}

func (a *App) cmdSetup(cmd string, args []string) int {
	f, err := parseFlags(args)
	if err != nil {
		return a.fail(err, hasJSONFlag(args), "invalid_usage", ExitUsage, nil)
	}
	if f.help {
		fmt.Fprint(a.Stdout, helpText())
		return ExitOK
	}
	eng, err := a.engine()
	if err != nil {
		return a.fail(err, f.json, "internal_error", ExitFailure, nil)
	}
	selected, err := a.selectSteps(eng, f.only)
	if err != nil {
		return a.fail(err, f.json, classifyCode(err, "invalid_usage"), exitForError(err), nil)
	}

	ctx := context.Background()
	// Only a human CLI run on a TTY may prompt (e.g. hidden passwords);
	// --json/agent mode and piped runs stay strictly non-interactive.
	eng.Env().Interactive = !f.json && a.IsTTY != nil && a.IsTTY()
	if f.json {
		eng.Env().Logf = nil
	} else {
		eng.Env().Logf = func(format string, args ...any) {
			fmt.Fprintf(a.Stderr, "==> "+format+"\n", args...)
		}
	}

	switch cmd {
	case "list":
		infos := eng.List(ctx, selected)
		if f.json {
			return a.respondJSON(map[string]any{"ok": true, "steps": infos})
		}
		a.printList(infos)
		return ExitOK

	case "plan":
		plans, err := eng.Plan(ctx, selected)
		if err != nil {
			return a.fail(err, f.json, classifyCode(err, "inspect_failed"), exitForError(err), nil)
		}
		if f.json {
			return a.respondJSON(map[string]any{"ok": true, "steps": plans, "summary": planSummary(plans)})
		}
		a.printPlans(plans)
		return ExitOK

	case "status":
		statuses := eng.Status(ctx, selected)
		verified := true
		for _, st := range statuses {
			if !st.VerifyOK {
				verified = false
				break
			}
		}
		if f.json {
			return a.respondJSON(map[string]any{"ok": true, "verified": verified, "steps": statuses})
		}
		a.printStatus(statuses)
		return ExitOK

	case "verify":
		results, err := eng.Verify(ctx, selected)
		if err != nil {
			return a.fail(err, f.json, classifyCode(err, "inspect_failed"), exitForError(err), nil)
		}
		ok := true
		for _, r := range results {
			if !r.OK {
				ok = false
				break
			}
		}
		if f.json {
			if err := a.writeJSON(map[string]any{"ok": ok, "results": results}); err != nil {
				return ExitFailure
			}
		} else {
			a.printVerify(results)
		}
		if !ok {
			return ExitFailure
		}
		return ExitOK

	case "apply":
		if !f.dryRun && !f.yes && engine.HasDestructive(selected) {
			ids := make([]string, len(selected))
			for i, s := range selected {
				ids[i] = s.ID()
			}
			cmdline := engine.ShellJoin(eng.Env().ApplyArgv(strings.Join(ids, ",")))
			if f.json {
				cmdline += " --json"
			}
			return a.fail(&confirmationError{ids: ids, command: cmdline}, f.json, "confirmation_required", ExitConfirmRequired, nil)
		}
		results, err := eng.Apply(ctx, selected, engine.ApplyOptions{DryRun: f.dryRun})
		if err != nil {
			return a.fail(err, f.json, classifyCode(err, "apply_failed"), exitForError(err), &partial{results: results})
		}
		if f.json {
			return a.respondJSON(map[string]any{"ok": true, "dry_run": f.dryRun, "results": results})
		}
		a.printApply(results, f.dryRun)
		return ExitOK
	}
	return ExitUsage
}

type partial struct {
	results []engine.ApplyResult
}

type confirmationError struct {
	ids     []string
	command string
}

func (e *confirmationError) Error() string {
	return fmt.Sprintf("step(s) %s are destructive; re-run with --yes to confirm (command: %s) or use --dry-run to preview", strings.Join(e.ids, ", "), e.command)
}

type errorBody struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	Step      string   `json:"step,omitempty"`
	Command   string   `json:"command,omitempty"`
	Argv      []string `json:"argv,omitempty"`
	Available []string `json:"available,omitempty"`
}

type errorResponse struct {
	OK      bool                 `json:"ok"`
	Error   errorBody            `json:"error"`
	Results []engine.ApplyResult `json:"results,omitempty"`
}

func classifyCode(err error, fallback string) string {
	var unknown *engine.UnknownStepError
	if errors.As(err, &unknown) {
		return "unknown_step"
	}
	var root *engine.RootRequiredError
	if errors.As(err, &root) {
		return "root_required"
	}
	var manual *engine.ManualRequiredError
	if errors.As(err, &manual) {
		return "manual_required"
	}
	var verify *engine.VerifyFailedError
	if errors.As(err, &verify) {
		return "verify_failed"
	}
	var confirm *confirmationError
	if errors.As(err, &confirm) {
		return "confirmation_required"
	}
	return fallback
}

func exitForError(err error) int {
	var unknown *engine.UnknownStepError
	if errors.As(err, &unknown) {
		return ExitUsage
	}
	var root *engine.RootRequiredError
	if errors.As(err, &root) {
		return ExitRootRequired
	}
	var manual *engine.ManualRequiredError
	if errors.As(err, &manual) {
		return ExitManualRequired
	}
	var confirm *confirmationError
	if errors.As(err, &confirm) {
		return ExitConfirmRequired
	}
	return ExitFailure
}

// fail prints a structured error (JSON mode: to stdout as JSON; human mode:
// to stderr) and returns exitCode.
func (a *App) fail(err error, jsonMode bool, code string, exitCode int, p *partial) int {
	body := errorBody{Code: code, Message: err.Error()}
	var root *engine.RootRequiredError
	if errors.As(err, &root) {
		body.Code = "root_required"
		body.Step = root.StepID
		body.Command = root.Command()
		body.Argv = root.Argv
		if root.Reason != "" {
			body.Message = fmt.Sprintf("root privileges required for step %s: %s", root.StepID, root.Reason)
		}
	}
	var manual *engine.ManualRequiredError
	if errors.As(err, &manual) {
		body.Code = "manual_required"
		body.Step = manual.StepID
		body.Command = manual.Command()
		body.Argv = manual.Argv
		if manual.Reason != "" {
			body.Message = fmt.Sprintf("step %s must be run manually in a terminal: %s", manual.StepID, manual.Reason)
		}
	}
	var unknown *engine.UnknownStepError
	if errors.As(err, &unknown) {
		body.Code = "unknown_step"
		body.Available = unknown.Available
	}
	var verify *engine.VerifyFailedError
	if errors.As(err, &verify) {
		body.Code = "verify_failed"
		body.Step = verify.StepID
	}
	var confirm *confirmationError
	if errors.As(err, &confirm) {
		body.Code = "confirmation_required"
		body.Command = confirm.command
	}
	if body.Code == "" {
		body.Code = code
	}
	if jsonMode {
		resp := errorResponse{OK: false, Error: body}
		if p != nil {
			resp.Results = p.results
		}
		if werr := a.writeJSON(resp); werr != nil {
			return ExitFailure
		}
		return exitCode
	}
	fmt.Fprintf(a.Stderr, "error [%s]: %s\n", body.Code, body.Message)
	if body.Command != "" {
		fmt.Fprintf(a.Stderr, "command: %s\n", body.Command)
	}
	if body.Available != nil {
		fmt.Fprintf(a.Stderr, "available steps: %s\n", strings.Join(body.Available, ", "))
	}
	if p != nil && (len(p.results) > 1 || len(p.results) == 1 && p.results[0].Command == "") {
		a.printApply(p.results, false)
	}
	return exitCode
}

func (a *App) respondJSON(v any) int {
	if err := a.writeJSON(v); err != nil {
		fmt.Fprintf(a.Stderr, "error writing JSON: %v\n", err)
		return ExitFailure
	}
	return ExitOK
}

func (a *App) writeJSON(v any) error {
	enc := json.NewEncoder(a.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func planSummary(plans []engine.Plan) map[string]any {
	changes := 0
	pending := 0
	requiresRoot := false
	destructive := false
	for _, p := range plans {
		changes += len(p.Changes)
		if len(p.Changes) > 0 {
			pending++
		}
		if p.RequiresRoot {
			requiresRoot = true
		}
		if p.Destructive && len(p.Changes) > 0 {
			destructive = true
		}
	}
	return map[string]any{
		"steps":           len(plans),
		"pending_steps":   pending,
		"pending_changes": changes,
		"requires_root":   requiresRoot,
		"destructive":     destructive,
	}
}

func helpText() string {
	return `rn-setup — Omarchy post-install setup with a human TUI and an agent CLI

Usage:
  rn-setup                          Open the interactive TUI (when on a TTY)
  rn-setup tui                      Open the interactive TUI
  rn-setup list [flags]             List setup steps and current state (read-only)
  rn-setup plan [flags]             Show exactly what would change (read-only)
  rn-setup apply [flags]            Apply selected steps (idempotent)
  rn-setup verify [flags]           Check postconditions (read-only)
  rn-setup status [flags]           Show pending changes and verification (read-only)
  rn-setup version [--json]         Print version
  rn-setup help                     Show this help

Flags:
  --json                 Emit a single JSON document on stdout
  --only <step[,step]>   Restrict to specific step IDs (repeatable)
  --dry-run              Preview apply without changing anything
  --yes, -y              Confirm destructive apply in non-interactive mode
  -h, --help             Show help

Environment:
  HOME                            Bounded user home directory
  OMARCHY_SETUP_APPLICATIONS_DIR  Override ~/.local/share/applications
  DOTFILES_DIR                    Override ~/Documents/Dotfiles (links step)

Exit codes:
  0  success (plan/status/apply dry-run ok; verify passed)
  1  operational failure (apply failed, verify failed, internal error)
  2  invalid usage, unknown step/flag, TUI unavailable/non-TTY
  3  root privileges required (structured root_required; no sudo/pkexec was run)
  4  confirmation required (destructive apply without --yes)
  5  manual step required (structured manual_required; run the command in a terminal)

Safety:
  Agent subcommands never open a TUI, never prompt, and never invoke sudo or
  pkexec automatically. Root-requiring work returns a structured error with
  the exact command to run. Steps that need a human typing on a terminal
  (e.g. the bitwarden secret) likewise return manual_required outside a
  human TTY run instead of prompting.
`
}
