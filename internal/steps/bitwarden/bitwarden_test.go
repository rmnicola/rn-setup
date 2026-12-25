package bitwarden

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
)

func fakeEnv(interactive bool) *engine.Env {
	return &engine.Env{Home: "/home/test", Interactive: interactive}
}

// stepWith wires a Step to in-memory fakes: lookup reports `found` (and
// flips to true after a successful store), prompt returns `promptErr` or
// "s3cr3t-test-value", tty is open.
func stepWith(t *testing.T, found *bool, promptErr error) *Step {
	s := New()
	s.lookupFn = func(context.Context, *engine.Env) bool { return *found }
	s.promptFn = func() (string, error) {
		if promptErr != nil {
			return "", promptErr
		}
		return "s3cr3t-test-value", nil
	}
	s.storeFn = func(_ context.Context, secret string) error {
		if secret != "s3cr3t-test-value" {
			t.Fatalf("storeFn received unexpected secret")
		}
		*found = true
		return nil
	}
	s.ttyOpenFn = func() bool { return true }
	return s
}

func TestPlanPendingThenSatisfied(t *testing.T) {
	found := false
	s := stepWith(t, &found, nil)
	env := fakeEnv(false)

	plan, err := s.Plan(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != engine.StatePending || len(plan.Changes) != 1 {
		t.Fatalf("plan = %+v, want pending with 1 change", plan)
	}
	if strings.Contains(plan.Summary+plan.Changes[0].Description, "s3cr3t") {
		t.Fatal("plan leaked secret material")
	}

	found = true
	plan, err = s.Plan(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 {
		t.Fatalf("plan = %+v, want satisfied with no changes", plan)
	}
}

func TestApplyNonInteractiveReturnsManualRequired(t *testing.T) {
	found := false
	s := stepWith(t, &found, nil)
	env := fakeEnv(false) // agent / piped / TUI: never prompts

	_, err := s.Apply(context.Background(), env, engine.Plan{})
	var manual *engine.ManualRequiredError
	if !errors.As(err, &manual) {
		t.Fatalf("err = %v, want *ManualRequiredError", err)
	}
	if manual.StepID != ID {
		t.Errorf("StepID = %q, want %q", manual.StepID, ID)
	}
	if got := manual.Command(); got != "rn-setup apply --only bitwarden --yes" {
		t.Errorf("Command() = %q", got)
	}
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Error("error leaked secret material")
	}
	if found {
		t.Error("storeFn must not run in non-interactive mode")
	}
}

func TestApplyInteractiveStoresAndVerifies(t *testing.T) {
	found := false
	s := stepWith(t, &found, nil)
	env := fakeEnv(true)

	outcome, err := s.Apply(context.Background(), env, engine.Plan{})
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("storeFn did not run")
	}
	if len(outcome.Applied) != 1 || outcome.Applied[0].Kind != "secret_store" {
		t.Errorf("outcome = %+v, want one secret_store action", outcome)
	}
	if strings.Contains(outcome.Message, "s3cr3t") {
		t.Error("outcome message leaked secret material")
	}

	res, err := s.Verify(context.Background(), env)
	if err != nil || !res.OK {
		t.Errorf("Verify after apply = %+v, %v; want OK", res, err)
	}
}

func TestApplyPromptErrorStoresNothing(t *testing.T) {
	found := false
	s := stepWith(t, &found, errors.New("passwords do not match; nothing stored"))
	env := fakeEnv(true)

	_, err := s.Apply(context.Background(), env, engine.Plan{})
	if err == nil {
		t.Fatal("want prompt error")
	}
	if found {
		t.Error("storeFn must not run after a prompt error")
	}
}

func TestApplyAlreadySatisfiedIsNoOp(t *testing.T) {
	found := true
	s := stepWith(t, &found, nil)
	env := fakeEnv(false)

	outcome, err := s.Apply(context.Background(), env, engine.Plan{})
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.Applied) != 0 {
		t.Errorf("outcome = %+v, want no applied actions", outcome)
	}
}

func TestVerifyMissingPointsAtManualCommand(t *testing.T) {
	found := false
	s := stepWith(t, &found, nil)

	res, err := s.Verify(context.Background(), fakeEnv(false))
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || len(res.Problems) != 1 {
		t.Fatalf("Verify = %+v, want one problem", res)
	}
	if !strings.Contains(res.Problems[0], "rn-setup apply --only bitwarden --yes") {
		t.Errorf("problem = %q, want manual command", res.Problems[0])
	}
	if strings.Contains(res.Problems[0], "s3cr3t") {
		t.Error("problem leaked secret material")
	}
}

// lookupDefault exercises the production lookup path against a fake Runner:
// the secret value in Stdout must be treated as present-but-never-exposed.
type fakeRunner struct{ stdout string }

func (f fakeRunner) Run(_ context.Context, name string, _ ...string) (engine.CmdResult, error) {
	if name != "secret-tool" {
		return engine.CmdResult{ExitCode: 1}, nil
	}
	if f.stdout == "" {
		return engine.CmdResult{ExitCode: 1, Stderr: "no such item"}, nil
	}
	return engine.CmdResult{ExitCode: 0, Stdout: f.stdout}, nil
}

func TestLookupDefaultViaRunner(t *testing.T) {
	s := New()
	env := &engine.Env{Home: "/home/test", Runner: fakeRunner{stdout: "lookup-value\n"}}
	if !s.lookup(context.Background(), env) {
		t.Error("lookup = false, want true when secret-tool returns a value")
	}
	env.Runner = fakeRunner{}
	if s.lookup(context.Background(), env) {
		t.Error("lookup = true, want false when the item is missing")
	}
}
