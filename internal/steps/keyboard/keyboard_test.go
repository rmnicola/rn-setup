package keyboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
)

type call struct {
	name string
	args []string
}

type fakeRunner struct {
	mu       sync.Mutex
	calls    []call
	failArgs string
	failCode int
	failErr  error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{name: name, args: append([]string(nil), args...)})
	if name != "udevadm" {
		return engine.CmdResult{}, fmt.Errorf("unexpected command: %s %s", name, strings.Join(args, " "))
	}
	joined := strings.Join(args, " ")
	if f.failErr != nil && (f.failArgs == "" || f.failArgs == joined) {
		return engine.CmdResult{}, f.failErr
	}
	if f.failArgs == joined && f.failCode != 0 {
		return engine.CmdResult{ExitCode: f.failCode, Stderr: "udevadm failed"}, nil
	}
	return engine.CmdResult{ExitCode: 0}, nil
}

func (f *fakeRunner) allCalls() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

type fixture struct {
	t      *testing.T
	cfg    Config
	runner *fakeRunner
}

func newFixture(t *testing.T) *fixture {
	return &fixture{
		t:      t,
		cfg:    Config{EtcDir: t.TempDir(), SelfExe: "/usr/local/bin/rn-setup"},
		runner: &fakeRunner{},
	}
}

func (f *fixture) env(root bool) *engine.Env {
	return &engine.Env{Home: f.t.TempDir(), Runner: f.runner, IsRoot: root}
}

func (f *fixture) rulePath() string { return f.cfg.rulePath() }

func (f *fixture) writeRule(content string) {
	f.t.Helper()
	path := f.rulePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func TestRuleContentExact(t *testing.T) {
	want := "# CIDOO QK61 wired — VIA/QMK raw HID (usage page 0xFF60)\n" +
		"KERNEL==\"hidraw*\", SUBSYSTEM==\"hidraw\", ATTRS{idVendor}==\"36b0\", ATTRS{idProduct}==\"3035\", TAG+=\"uaccess\"\n"
	if RuleContent != want {
		t.Fatalf("RuleContent = %q, want %q", RuleContent, want)
	}
	if ID != "keyboard" {
		t.Errorf("ID = %q, want keyboard", ID)
	}
}

func TestPlanMissingAndDifferentMinimalContent(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		f := newFixture(t)
		step := NewWithConfig(f.cfg)
		eng := engine.New(f.env(false), step)
		plan, err := eng.PlanStep(context.Background(), step)
		if err != nil {
			t.Fatalf("PlanStep: %v", err)
		}
		if plan.Status != engine.StatePending || !plan.RequiresRoot {
			t.Fatalf("plan = %+v, want pending/root", plan)
		}
		wantArgv := []string{"/usr/local/bin/rn-setup", "apply", "--only", "keyboard", "--yes"}
		if !reflect.DeepEqual(plan.RootArgv, wantArgv) {
			t.Errorf("RootArgv = %v, want %v", plan.RootArgv, wantArgv)
		}
		if plan.RootCommand != "sudo /usr/local/bin/rn-setup apply --only keyboard --yes" {
			t.Errorf("RootCommand = %q", plan.RootCommand)
		}
		if len(plan.Changes) != 2 || plan.Changes[0].Kind != "udev_rule" || plan.Changes[0].Target != f.rulePath() {
			t.Errorf("changes = %+v", plan.Changes)
		}
		if len(f.runner.allCalls()) != 0 {
			t.Errorf("Plan ran commands: %+v", f.runner.allCalls())
		}
		if _, err := os.Stat(f.rulePath()); !os.IsNotExist(err) {
			t.Errorf("Plan wrote rule: %v", err)
		}
	})

	t.Run("matching without trailing newline is satisfied", func(t *testing.T) {
		f := newFixture(t)
		f.writeRule(strings.TrimRight(RuleContent, "\n"))
		step := NewWithConfig(f.cfg)
		plan, err := step.Plan(context.Background(), f.env(false))
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || plan.RequiresRoot || plan.RootArgv != nil {
			t.Errorf("plan = %+v, want satisfied", plan)
		}
		verify, err := step.Verify(context.Background(), f.env(false))
		if err != nil || !verify.OK {
			t.Errorf("verify = %+v, err=%v", verify, err)
		}
	})

	t.Run("different content pending", func(t *testing.T) {
		f := newFixture(t)
		f.writeRule("# old rule\nKERNEL==\"hidraw*\"\n")
		step := NewWithConfig(f.cfg)
		plan, err := step.Plan(context.Background(), f.env(false))
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if plan.Status != engine.StatePending || !plan.RequiresRoot || len(plan.Changes) != 2 {
			t.Errorf("plan = %+v, want pending root update", plan)
		}
	})
}

func TestNonRootApplyReturnsRootRequiredNoTouch(t *testing.T) {
	f := newFixture(t)
	step := NewWithConfig(f.cfg)
	_, err := step.Apply(context.Background(), f.env(false), engine.Plan{})
	if err == nil {
		t.Fatal("expected RootRequiredError")
	}
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) {
		t.Fatalf("error = %T, want *RootRequiredError", err)
	}
	if rootErr.StepID != ID {
		t.Errorf("StepID = %q", rootErr.StepID)
	}
	want := "sudo /usr/local/bin/rn-setup apply --only keyboard --yes"
	if rootErr.Command() != want {
		t.Errorf("Command() = %q, want %q", rootErr.Command(), want)
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("non-root Apply ran commands: %+v", f.runner.allCalls())
	}
	if _, err := os.Stat(f.rulePath()); !os.IsNotExist(err) {
		t.Errorf("non-root Apply wrote rule: %v", err)
	}
}

func TestRootApplyWritesRuleReloadsUdevAndIsIdempotent(t *testing.T) {
	f := newFixture(t)
	step := NewWithConfig(f.cfg)
	env := f.env(true)
	eng := engine.New(env, step)

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	res := results[0]
	if res.Status != "applied" || !res.RequiresRoot {
		t.Errorf("result = %+v", res)
	}
	if len(res.Applied) != 2 || res.Applied[0].Kind != "udev_rule" || res.Applied[1].Kind != "udev_reload" {
		t.Errorf("applied = %+v", res.Applied)
	}
	if res.Verify == nil || !res.Verify.OK {
		t.Errorf("verify = %+v", res.Verify)
	}
	data, err := os.ReadFile(f.rulePath())
	if err != nil {
		t.Fatalf("rule not written: %v", err)
	}
	if string(data) != RuleContent {
		t.Errorf("rule content = %q, want %q", data, RuleContent)
	}
	info, err := os.Stat(f.rulePath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("rule mode = %v, want 0644", info.Mode().Perm())
	}
	if _, err := os.Stat(f.rulePath() + ".rn-setup.bak"); !os.IsNotExist(err) {
		t.Errorf("unexpected backup when rule did not exist: %v", err)
	}

	calls := f.runner.allCalls()
	wantCalls := []call{
		{name: "udevadm", args: []string{"control", "--reload-rules"}},
		{name: "udevadm", args: []string{"trigger", "--action=change", "--subsystem-match=hidraw"}},
		{name: "udevadm", args: []string{"settle"}},
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("calls = %+v, want %+v", calls, wantCalls)
	}
	for i := range wantCalls {
		if calls[i].name != wantCalls[i].name || !reflect.DeepEqual(calls[i].args, wantCalls[i].args) {
			t.Errorf("call[%d] = %+v, want %+v", i, calls[i], wantCalls[i])
		}
	}

	// Second run is idempotent and does not re-run udevadm.
	results, err = eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if results[0].Status != "satisfied" || len(results[0].Changes) != 0 {
		t.Errorf("second result = %+v", results[0])
	}
	if len(f.runner.allCalls()) != 3 {
		t.Errorf("second apply ran extra commands: %+v", f.runner.allCalls())
	}
	plan, err := step.Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || plan.RequiresRoot {
		t.Errorf("plan after apply = %+v, want satisfied", plan)
	}
}

func TestRootApplyBacksUpDifferentRule(t *testing.T) {
	f := newFixture(t)
	old := "# old cidoo rule\n"
	f.writeRule(old)
	step := NewWithConfig(f.cfg)
	outcome, err := step.Apply(context.Background(), f.env(true), engine.Plan{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(outcome.Applied) != 2 {
		t.Errorf("applied = %+v", outcome.Applied)
	}
	backup, err := os.ReadFile(f.rulePath() + ".rn-setup.bak")
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	if string(backup) != old {
		t.Errorf("backup = %q, want %q", backup, old)
	}
	data, err := os.ReadFile(f.rulePath())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != RuleContent {
		t.Errorf("rule content = %q", data)
	}
	if len(f.runner.allCalls()) != 3 {
		t.Errorf("udevadm calls = %d, want 3", len(f.runner.allCalls()))
	}
}

func TestVerifiedFailureMissingAndDifferent(t *testing.T) {
	f := newFixture(t)
	step := NewWithConfig(f.cfg)
	verify, err := step.Verify(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verify.OK || !strings.Contains(strings.Join(verify.Problems, "\n"), "missing udev rule") {
		t.Errorf("verify = %+v", verify)
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("Verify ran commands")
	}
	f.writeRule("KERNEL==\"hidraw*\", TAG+=\"uaccess\"\n")
	verify, err = step.Verify(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verify.OK || !strings.Contains(strings.Join(verify.Problems, "\n"), "differs") {
		t.Errorf("verify = %+v", verify)
	}
}

func TestUdevadmFailuresReported(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{"reload", "control --reload-rules"},
		{"trigger", "trigger --action=change --subsystem-match=hidraw"},
		{"settle", "settle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.runner.failArgs = tc.args
			f.runner.failCode = 1
			step := NewWithConfig(f.cfg)
			_, err := step.Apply(context.Background(), f.env(true), engine.Plan{})
			if err == nil || !strings.Contains(err.Error(), "udevadm "+tc.args) || !strings.Contains(err.Error(), "udevadm failed") {
				t.Fatalf("error = %v", err)
			}
			// Rule file was written before the failing udevadm command.
			if data, statErr := os.ReadFile(f.rulePath()); statErr != nil || string(data) != RuleContent {
				t.Errorf("rule file = %q, err=%v", data, statErr)
			}
		})
	}
	t.Run("start error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.failArgs = "settle"
		f.runner.failErr = errors.New("exec: udevadm: not found")
		step := NewWithConfig(f.cfg)
		_, err := step.Apply(context.Background(), f.env(true), engine.Plan{})
		if err == nil || !strings.Contains(err.Error(), "udevadm settle") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestDryRunIsReadOnly(t *testing.T) {
	f := newFixture(t)
	eng := engine.New(f.env(false), NewWithConfig(f.cfg))
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	res := results[0]
	if res.Status != "dry_run" || !res.RequiresRoot {
		t.Errorf("result = %+v", res)
	}
	if res.RootCommand != "sudo /usr/local/bin/rn-setup apply --only keyboard --yes" {
		t.Errorf("RootCommand = %q", res.RootCommand)
	}
	if len(res.Changes) != 2 {
		t.Errorf("changes = %+v", res.Changes)
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("dry-run ran commands")
	}
	if _, err := os.Stat(f.rulePath()); !os.IsNotExist(err) {
		t.Errorf("dry-run wrote rule")
	}
}

func TestEngineRootFlowNoLoop(t *testing.T) {
	f := newFixture(t)
	step := NewWithConfig(f.cfg)

	nonRootEng := engine.New(f.env(false), step)
	_, err := nonRootEng.Apply(context.Background(), nonRootEng.Steps(), engine.ApplyOptions{})
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) {
		t.Fatalf("error = %v, want RootRequiredError", err)
	}
	if rootErr.Command() != "sudo /usr/local/bin/rn-setup apply --only keyboard --yes" {
		t.Errorf("root command = %q", rootErr.Command())
	}

	rootEng := engine.New(f.env(true), step)
	rootResults, err := rootEng.Apply(context.Background(), rootEng.Steps(), engine.ApplyOptions{})
	if err != nil || rootResults[0].Status != "applied" || !rootResults[0].Verify.OK {
		t.Fatalf("root apply = %+v, err=%v", rootResults, err)
	}

	nonRootEng = engine.New(f.env(false), step)
	results, err := nonRootEng.Apply(context.Background(), nonRootEng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("non-root re-run: %v", err)
	}
	if results[0].Status != "satisfied" || results[0].Verify == nil || !results[0].Verify.OK {
		t.Errorf("non-root re-run = %+v", results[0])
	}
}
