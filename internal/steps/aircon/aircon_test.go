package aircon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// fakeRunner stands in for the helper: a capture call saves the token.
type fakeRunner struct {
	t      *testing.T
	env    *engine.Env
	result engine.CmdResult
	save   bool
	calls  []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	f.calls = append(f.calls, filepath.Base(name)+" "+strings.Join(args, " "))
	if f.save {
		write(f.t, tokenPath(f.env), 0o600)
	}
	return f.result, nil
}

func write(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("secret-value"), mode); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T, interactive bool) (*engine.Env, *fakeRunner) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	env := &engine.Env{Home: t.TempDir(), Interactive: interactive}
	runner := &fakeRunner{t: t, env: env}
	env.Runner = runner
	write(t, helperPath(env), 0o755)
	return env, runner
}

func TestApplySavesTokenOnce(t *testing.T) {
	env, runner := setup(t, true)
	runner.save = true
	s := New()

	plan, err := s.Plan(context.Background(), env)
	if err != nil || plan.Status != engine.StatePending || len(plan.Changes) != 1 {
		t.Fatalf("plan = %+v, %v; want one pending change", plan, err)
	}
	outcome, err := s.Apply(context.Background(), env, plan)
	if err != nil || len(outcome.Applied) != 1 {
		t.Fatalf("apply = %+v, %v", outcome, err)
	}
	if len(runner.calls) != 1 || runner.calls[0] != "rn-aircon-token --timeout 600" {
		t.Fatalf("calls = %v, want one capture", runner.calls)
	}
	plan, _ = s.Plan(context.Background(), env)
	if plan.Status != engine.StateSatisfied {
		t.Fatalf("plan after apply = %+v, want satisfied", plan)
	}
	if _, err := s.Apply(context.Background(), env, plan); err != nil || len(runner.calls) != 1 {
		t.Fatalf("second apply must be a no-op: %v, %v", runner.calls, err)
	}
}

func TestApplyFixesTokenPermissionsWithoutTTY(t *testing.T) {
	env, runner := setup(t, false)
	write(t, tokenPath(env), 0o644)
	s := New()

	plan, err := s.Plan(context.Background(), env)
	if err != nil || plan.Status != engine.StatePending || len(plan.Changes) != 1 || plan.Changes[0].Kind != "token_chmod" {
		t.Fatalf("plan = %+v, %v; want one pending chmod", plan, err)
	}
	outcome, err := s.Apply(context.Background(), env, plan)
	if err != nil || len(outcome.Applied) != 1 || outcome.Applied[0].Kind != "token_chmod" {
		t.Fatalf("apply = %+v, %v", outcome, err)
	}
	info, err := os.Stat(tokenPath(env))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token mode = %v, %v; want 0600", info.Mode().Perm(), err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("chmod fix must not run the helper or open the browser: %v", runner.calls)
	}
	if plan, _ = s.Plan(context.Background(), env); plan.Status != engine.StateSatisfied {
		t.Fatalf("plan after chmod = %+v, want satisfied", plan)
	}
	if outcome, err = s.Apply(context.Background(), env, plan); err != nil || len(outcome.Applied) != 0 {
		t.Fatalf("second apply = %+v, %v; want no-op", outcome, err)
	}
}

func TestApplyNonInteractiveNeverOpensTheBrowser(t *testing.T) {
	env, runner := setup(t, false)
	_, err := New().Apply(context.Background(), env, engine.Plan{})
	var manual *engine.ManualRequiredError
	if !errors.As(err, &manual) || manual.Command() != "rn-setup apply --only aircon --yes" {
		t.Fatalf("err = %v, want manual_required with the command", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("helpers ran: %v", runner.calls)
	}
}

func TestApplyReportsWhyCaptureFailed(t *testing.T) {
	env, runner := setup(t, true)
	runner.result = engine.CmdResult{ExitCode: 1, Stderr: "Open this page\nerror: timed out waiting for the PAT"}
	_, err := New().Apply(context.Background(), env, engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyWithoutHelpersPointsAtLinks(t *testing.T) {
	env, _ := setup(t, true)
	if err := os.Remove(helperPath(env)); err != nil {
		t.Fatal(err)
	}
	_, err := New().Apply(context.Background(), env, engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "--only links") {
		t.Fatalf("err = %v", err)
	}
}

func TestVerify(t *testing.T) {
	env, runner := setup(t, false)
	s := New()
	res, err := s.Verify(context.Background(), env)
	if err != nil || res.OK || len(res.Problems) != 1 {
		t.Fatalf("missing: %+v, %v", res, err)
	}
	write(t, tokenPath(env), 0o600)
	if res, _ = s.Verify(context.Background(), env); !res.OK {
		t.Fatalf("valid: %+v", res)
	}
	runner.result = engine.CmdResult{ExitCode: 1, Stderr: "warning: saved token invalid (network: timed out)"}
	if res, _ = s.Verify(context.Background(), env); !res.OK {
		t.Fatalf("offline must not fail: %+v", res)
	}
	runner.result = engine.CmdResult{ExitCode: 1, Stderr: "rejected"}
	if res, _ = s.Verify(context.Background(), env); res.OK {
		t.Fatal("a rejected token must fail")
	}
	runner.result = engine.CmdResult{}
	if err := os.Chmod(tokenPath(env), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, _ = s.Verify(context.Background(), env); res.OK || !strings.Contains(res.Problems[0], "0644") {
		t.Fatalf("loose mode: %+v", res)
	}
	if strings.Contains(strings.Join(res.Problems, " "), "secret-value") {
		t.Fatal("problem leaked a secret")
	}
}
