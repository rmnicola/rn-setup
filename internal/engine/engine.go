package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// StateError is used by list/status when inspection itself failed.
const StateError State = "error"

// ApplyOptions controls an apply run.
type ApplyOptions struct {
	DryRun bool
}

// UnknownStepError is returned when --only names a step that is not registered.
type UnknownStepError struct {
	ID        string
	Available []string
}

func (e *UnknownStepError) Error() string {
	return fmt.Sprintf("unknown step %q (available: %s)", e.ID, strings.Join(e.Available, ", "))
}

// VerifyFailedError is returned when a step's postconditions are not met.
type VerifyFailedError struct {
	StepID   string
	Problems []string
}

func (e *VerifyFailedError) Error() string {
	return fmt.Sprintf("verification failed for step %s: %s", e.StepID, strings.Join(e.Problems, "; "))
}

// Engine runs registered steps against an Env.
type Engine struct {
	env   *Env
	steps []Step
}

// New creates an engine with the given environment and steps (in order).
func New(env *Env, steps ...Step) *Engine {
	return &Engine{env: env, steps: steps}
}

// Env returns the engine's environment.
func (e *Engine) Env() *Env { return e.env }

// Steps returns all registered steps in execution order.
func (e *Engine) Steps() []Step { return e.steps }

// Select resolves --only IDs to steps. Empty ids selects every step.
func (e *Engine) Select(ids []string) ([]Step, error) {
	if len(ids) == 0 {
		return e.steps, nil
	}
	byID := make(map[string]Step, len(e.steps))
	available := make([]string, 0, len(e.steps))
	for _, s := range e.steps {
		byID[s.ID()] = s
		available = append(available, s.ID())
	}
	selected := make([]Step, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		step, ok := byID[id]
		if !ok {
			return nil, &UnknownStepError{ID: id, Available: available}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		selected = append(selected, step)
	}
	if len(selected) == 0 {
		return nil, &UnknownStepError{ID: "", Available: available}
	}
	return selected, nil
}

// PlanStep inspects one step and normalizes its plan metadata.
func (e *Engine) PlanStep(ctx context.Context, step Step) (Plan, error) {
	p, err := step.Plan(ctx, e.env)
	if err != nil {
		return Plan{}, fmt.Errorf("plan step %s: %w", step.ID(), err)
	}
	p.StepID = step.ID()
	p.Title = step.Title()
	p.Description = step.Description()
	p.Destructive = step.Destructive()
	if p.Changes == nil {
		p.Changes = []Action{}
	}
	if p.Status == "" {
		if len(p.Changes) == 0 {
			p.Status = StateSatisfied
		} else {
			p.Status = StatePending
		}
	}
	if len(p.RootArgv) > 0 {
		p.RootCommand = ShellJoin(append([]string{"sudo"}, p.RootArgv...))
	}
	return p, nil
}

// Plan inspects all selected steps without changing anything.
func (e *Engine) Plan(ctx context.Context, steps []Step) ([]Plan, error) {
	plans := make([]Plan, 0, len(steps))
	for _, s := range steps {
		p, err := e.PlanStep(ctx, s)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, nil
}

// ApplyStep dry-runs or applies one step, then verifies it.
func (e *Engine) ApplyStep(ctx context.Context, step Step, opts ApplyOptions) (ApplyResult, error) {
	plan, err := e.PlanStep(ctx, step)
	if err != nil {
		return ApplyResult{}, err
	}
	res := ApplyResult{
		StepID:       step.ID(),
		Title:        step.Title(),
		DryRun:       opts.DryRun,
		Destructive:  step.Destructive(),
		RequiresRoot: plan.RequiresRoot,
		RootCommand:  plan.RootCommand,
		Changes:      plan.Changes,
	}
	if opts.DryRun {
		res.Status = "dry_run"
		res.Message = plan.Summary
		return res, nil
	}
	if len(plan.Changes) == 0 {
		res.Status = "satisfied"
		res.Message = "already satisfied; nothing to do"
		verify, err := step.Verify(ctx, e.env)
		if err != nil {
			return res, fmt.Errorf("verify step %s: %w", step.ID(), err)
		}
		verify.StepID = step.ID()
		res.Verify = &verify
		if !verify.OK {
			return res, &VerifyFailedError{StepID: step.ID(), Problems: verify.Problems}
		}
		return res, nil
	}
	if plan.RequiresRoot && !e.env.IsRoot {
		var argv []string
		if len(plan.RootArgv) > 0 {
			argv = append([]string{"sudo"}, plan.RootArgv...)
		}
		return res, &RootRequiredError{
			StepID: step.ID(),
			Reason: plan.Summary,
			Argv:   argv,
		}
	}
	e.env.Log("applying step %s", step.ID())
	outcome, err := step.Apply(ctx, e.env, plan)
	if err != nil {
		return res, err
	}
	res.Status = "applied"
	res.Applied = outcome.Applied
	res.Message = outcome.Message
	verify, err := step.Verify(ctx, e.env)
	if err != nil {
		return res, fmt.Errorf("verify step %s: %w", step.ID(), err)
	}
	verify.StepID = step.ID()
	res.Verify = &verify
	if !verify.OK {
		return res, &VerifyFailedError{StepID: step.ID(), Problems: verify.Problems}
	}
	return res, nil
}

// blockedStatus tells a step that waits for a person (root or a manual command)
// from one that failed.
func blockedStatus(err error) (status, reason, command string) {
	var root *RootRequiredError
	if errors.As(err, &root) {
		return "root_required", root.Reason, root.Command()
	}
	var manual *ManualRequiredError
	if errors.As(err, &manual) {
		return "manual_required", manual.Reason, manual.Command()
	}
	return "", "", ""
}

// Apply runs ApplyStep for each selected step in order. A step that waits for a
// person does not hold back the others: it is reported in the results, and the
// first such error is returned at the end. A failure stops the run, with the
// results of the steps before it.
func (e *Engine) Apply(ctx context.Context, steps []Step, opts ApplyOptions) ([]ApplyResult, error) {
	results := make([]ApplyResult, 0, len(steps))
	var blocked error
	for _, s := range steps {
		res, err := e.ApplyStep(ctx, s, opts)
		if err != nil {
			status, reason, command := blockedStatus(err)
			if status == "" {
				return results, err
			}
			res.Status, res.Message, res.Command = status, reason, command
			if blocked == nil {
				blocked = err
			}
		}
		results = append(results, res)
	}
	return results, blocked
}

// Verify checks all selected steps read-only.
func (e *Engine) Verify(ctx context.Context, steps []Step) ([]VerifyResult, error) {
	results := make([]VerifyResult, 0, len(steps))
	for _, s := range steps {
		verify, err := s.Verify(ctx, e.env)
		if err != nil {
			return nil, fmt.Errorf("verify step %s: %w", s.ID(), err)
		}
		verify.StepID = s.ID()
		if verify.Problems == nil {
			verify.Problems = []string{}
		}
		results = append(results, verify)
	}
	return results, nil
}

// List returns static metadata plus current pending state for each step.
// It is read-only and degrades a failing step into Status=error.
func (e *Engine) List(ctx context.Context, steps []Step) []StepInfo {
	infos := make([]StepInfo, 0, len(steps))
	for _, s := range steps {
		info := StepInfo{
			ID:          s.ID(),
			Title:       s.Title(),
			Description: s.Description(),
			Destructive: s.Destructive(),
			Changes:     []Action{},
		}
		plan, err := e.PlanStep(ctx, s)
		if err != nil {
			info.Status = StateError
			info.Error = err.Error()
		} else {
			info.Status = plan.Status
			info.PendingChanges = len(plan.Changes)
			info.RequiresRoot = plan.RequiresRoot
			info.RootCommand = plan.RootCommand
			info.Changes = plan.Changes
		}
		infos = append(infos, info)
	}
	return infos
}

// Status returns plan and verify information for each step, read-only.
func (e *Engine) Status(ctx context.Context, steps []Step) []StepStatus {
	out := make([]StepStatus, 0, len(steps))
	for _, s := range steps {
		st := StepStatus{
			StepInfo: StepInfo{
				ID:          s.ID(),
				Title:       s.Title(),
				Description: s.Description(),
				Destructive: s.Destructive(),
				Changes:     []Action{},
			},
		}
		plan, err := e.PlanStep(ctx, s)
		if err != nil {
			st.Status = StateError
			st.Error = err.Error()
		} else {
			st.Status = plan.Status
			st.PendingChanges = len(plan.Changes)
			st.RequiresRoot = plan.RequiresRoot
			st.RootCommand = plan.RootCommand
			st.Changes = plan.Changes
		}
		verify, err := s.Verify(ctx, e.env)
		if err != nil {
			st.VerifyOK = false
			st.Problems = append(st.Problems, fmt.Sprintf("verify error: %v", err))
		} else {
			st.VerifyOK = verify.OK
			st.Problems = append(st.Problems, verify.Problems...)
		}
		if st.Problems == nil {
			st.Problems = []string{}
		}
		out = append(out, st)
	}
	return out
}

// HasDestructive reports whether any selected step is destructive.
func HasDestructive(steps []Step) bool {
	for _, s := range steps {
		if s.Destructive() {
			return true
		}
	}
	return false
}
