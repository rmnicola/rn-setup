package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestShellJoinQuoting(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"sudo", "pacman", "-Rns", "--noconfirm", "--", "cliamp"}, "sudo pacman -Rns --noconfirm -- cliamp"},
		{[]string{"rm", "/tmp/Game Vibes.desktop"}, "rm '/tmp/Game Vibes.desktop'"},
		{[]string{"echo", "it's", ""}, `echo 'it'\''s' ''`},
	}
	for _, tc := range cases {
		if got := ShellJoin(tc.argv); got != tc.want {
			t.Errorf("ShellJoin(%v) = %q, want %q", tc.argv, got, tc.want)
		}
	}
}

func TestRootRequiredError(t *testing.T) {
	err := &RootRequiredError{
		StepID: "cleanup",
		Reason: "remove packages",
		Argv:   []string{"sudo", "pacman", "-Rns", "--noconfirm", "--", "cliamp"},
	}
	if err.Command() != "sudo pacman -Rns --noconfirm -- cliamp" {
		t.Errorf("Command() = %q", err.Command())
	}
	if !strings.Contains(err.Error(), "cleanup") || !strings.Contains(err.Error(), "sudo pacman") {
		t.Errorf("Error() = %q", err.Error())
	}
}

type stubStep struct {
	id          string
	destructive bool
	plan        Plan
	verify      VerifyResult
	applied     bool
	applyErr    error
}

func (s *stubStep) ID() string          { return s.id }
func (s *stubStep) Title() string       { return "Stub " + s.id }
func (s *stubStep) Description() string { return "stub step" }
func (s *stubStep) Destructive() bool   { return s.destructive }
func (s *stubStep) Plan(context.Context, *Env) (Plan, error) {
	return s.plan, nil
}
func (s *stubStep) Apply(context.Context, *Env, Plan) (ApplyOutcome, error) {
	if s.applyErr != nil {
		return ApplyOutcome{}, s.applyErr
	}
	s.applied = true
	s.plan.Changes = nil
	return ApplyOutcome{Applied: []Action{{Kind: "test", Target: "x", Description: "test action"}}}, nil
}
func (s *stubStep) Verify(context.Context, *Env) (VerifyResult, error) {
	return s.verify, nil
}

func TestEngineSelectAndApplyNormalization(t *testing.T) {
	a := &stubStep{id: "a", destructive: true, plan: Plan{
		Changes:      []Action{{Kind: "k", Target: "t", Description: "d"}},
		RequiresRoot: true,
		RootArgv:     []string{"pacman", "-Rns", "--noconfirm", "--", "pkg"},
	}}
	b := &stubStep{id: "b"}
	eng := New(&Env{Home: t.TempDir()}, a, b)

	selected, err := eng.Select([]string{"b", "a", "b"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if len(selected) != 2 || selected[0].ID() != "b" || selected[1].ID() != "a" {
		t.Fatalf("selected order = %v", selected)
	}
	if _, err := eng.Select([]string{"missing"}); err == nil {
		t.Fatal("expected unknown step error")
	}
	if !HasDestructive(eng.Steps()) {
		t.Error("HasDestructive should be true")
	}

	plan, err := eng.PlanStep(context.Background(), a)
	if err != nil {
		t.Fatalf("PlanStep: %v", err)
	}
	if plan.StepID != "a" || plan.Title != "Stub a" || plan.Status != StatePending || plan.Destructive != true {
		t.Errorf("plan metadata = %+v", plan)
	}
	if plan.RootCommand != "sudo pacman -Rns --noconfirm -- pkg" {
		t.Errorf("RootCommand = %q", plan.RootCommand)
	}
}

func TestEngineRootRequiredBeforeApply(t *testing.T) {
	a := &stubStep{id: "a", plan: Plan{
		Changes:      []Action{{Kind: "k", Target: "t", Description: "d"}},
		RequiresRoot: true,
		RootArgv:     []string{"true"},
	}}
	eng := New(&Env{Home: t.TempDir(), IsRoot: false}, a)
	_, err := eng.Apply(context.Background(), eng.Steps(), ApplyOptions{})
	if err == nil {
		t.Fatal("expected root error")
	}
	if _, ok := err.(*RootRequiredError); !ok {
		t.Fatalf("error = %T, want *RootRequiredError", err)
	}
	if a.applied {
		t.Error("Apply must not run before root check")
	}

	// Dry-run is allowed without root.
	results, err := eng.Apply(context.Background(), eng.Steps(), ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if results[0].Status != "dry_run" || a.applied {
		t.Errorf("dry-run result = %+v, applied=%v", results[0], a.applied)
	}
}

func TestEngineVerifyFailure(t *testing.T) {
	a := &stubStep{id: "a", verify: VerifyResult{OK: false, Problems: []string{"still broken"}}}
	eng := New(&Env{Home: t.TempDir()}, a)
	results, err := eng.Apply(context.Background(), eng.Steps(), ApplyOptions{})
	if err == nil {
		t.Fatal("expected verify failure")
	}
	if _, ok := err.(*VerifyFailedError); !ok {
		t.Fatalf("error = %T, want *VerifyFailedError", err)
	}
	if len(results) != 0 {
		t.Errorf("results = %+v, want none", results)
	}
}

func TestApplyGoesOnPastStepsThatWaitForAPerson(t *testing.T) {
	change := Plan{Changes: []Action{{Kind: "k"}}}
	rootPlan := change
	rootPlan.RequiresRoot, rootPlan.RootArgv = true, []string{"true"}
	ok := VerifyResult{OK: true}
	root := &stubStep{id: "root", plan: rootPlan}
	manual := &stubStep{id: "manual", plan: change, applyErr: &ManualRequiredError{StepID: "manual", Argv: []string{"do", "it"}}}
	normal := &stubStep{id: "normal", plan: change, verify: ok}
	broken := &stubStep{id: "broken", plan: change, applyErr: errors.New("boom")}
	after := &stubStep{id: "after", plan: change, verify: ok}

	eng := New(&Env{Home: t.TempDir()}, root, manual, normal)
	results, err := eng.Apply(context.Background(), eng.Steps(), ApplyOptions{})
	var rootErr *RootRequiredError
	if !errors.As(err, &rootErr) || !normal.applied || len(results) != 3 {
		t.Fatalf("results = %+v, err = %v", results, err)
	}
	if results[0].Status != "root_required" || results[0].Command != "sudo true" ||
		results[1].Status != "manual_required" || results[1].Command != "do it" || results[2].Status != "applied" {
		t.Fatalf("results = %+v", results)
	}

	eng = New(&Env{Home: t.TempDir()}, root, broken, after)
	if _, err := eng.Apply(context.Background(), eng.Steps(), ApplyOptions{}); err == nil || err.Error() != "boom" || after.applied {
		t.Fatalf("a failure must stop the run: %v, after = %v", err, after.applied)
	}
}
