package calendar

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
)

type fakeRunner struct {
	t     *testing.T
	env   *engine.Env
	add   bool
	head  string
	calls []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if strings.Contains(call, "rev-parse HEAD") {
		if f.head == "" {
			return engine.CmdResult{ExitCode: 128, Stderr: "no repo"}, nil
		}
		return engine.CmdResult{Stdout: f.head + "\n"}, nil
	}
	if strings.Contains(call, "checkout --detach "+PluginCommit) {
		f.head = PluginCommit
		return engine.CmdResult{}, nil
	}
	if strings.Contains(call, "plugin add") {
		if !f.add {
			return engine.CmdResult{ExitCode: 1, Stderr: "failed to clone"}, nil
		}
		if err := os.MkdirAll(pluginDir(f.env), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir(f.env), "BarWidget.qml"), nil, 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	return engine.CmdResult{}, nil
}

func setup(t *testing.T, add bool) (*engine.Env, *fakeRunner) {
	t.Setenv("XDG_CONFIG_HOME", "")
	env := &engine.Env{Home: t.TempDir()}
	runner := &fakeRunner{t: t, env: env, add: add}
	env.Runner = runner
	return env, runner
}

func TestApplyAddsPluginOnce(t *testing.T) {
	env, runner := setup(t, true)
	s, ctx := New(), context.Background()
	if v, _ := s.Verify(ctx, env); v.OK {
		t.Fatal("verify passed without the plugin")
	}
	plan, err := s.Plan(ctx, env)
	if err != nil || plan.Status != engine.StatePending {
		t.Fatalf("plan = %+v, %v; want pending", plan, err)
	}
	if out, err := s.Apply(ctx, env, plan); err != nil || len(out.Applied) != 2 {
		t.Fatalf("apply = %+v, %v; want add + pin actions", out, err)
	}
	want := "omarchy plugin add " + PluginURL + " --yes" +
		"|git -C " + pluginDir(env) + " checkout --detach " + PluginCommit +
		"|git -C " + pluginDir(env) + " rev-parse HEAD" +
		"|omarchy restart shell"
	if got := strings.Join(runner.calls, "|"); got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
	before := len(runner.calls)
	if _, err := s.Apply(ctx, env, plan); err != nil || len(runner.calls) != before+1 {
		t.Fatalf("second apply must be a no-op beyond one rev-parse: %v, %v", runner.calls, err)
	}
	if v, _ := s.Verify(ctx, env); !v.OK {
		t.Fatalf("verify = %+v", v)
	}
}

func TestPinDriftIsPlannedCheckedAndApplied(t *testing.T) {
	env, runner := setup(t, true)
	s, ctx := New(), context.Background()
	if _, err := s.Apply(ctx, env, engine.Plan{}); err != nil {
		t.Fatalf("initial apply: %v", err)
	}
	// Drift past the pin (e.g. a manual `omarchy plugin update`).
	runner.head = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	if v, _ := s.Verify(ctx, env); v.OK || !strings.Contains(strings.Join(v.Problems, " "), "want the pinned") {
		t.Fatalf("verify on drift = %+v, want pin problem", v)
	}
	plan, err := s.Plan(ctx, env)
	if err != nil || plan.Status != engine.StatePending || len(plan.Changes) != 1 || plan.Changes[0].Kind != "plugin_pin" {
		t.Fatalf("plan on drift = %+v, %v", plan, err)
	}
	out, err := s.Apply(ctx, env, plan)
	if err != nil || len(out.Applied) != 1 || out.Applied[0].Kind != "plugin_pin" {
		t.Fatalf("pin apply = %+v, %v", out, err)
	}
	if runner.head != PluginCommit {
		t.Fatalf("head = %s, want pinned %s", runner.head, PluginCommit)
	}
	if v, _ := s.Verify(ctx, env); !v.OK {
		t.Fatalf("verify after pin = %+v", v)
	}
}

func TestApplyReportsFailedAdd(t *testing.T) {
	env, _ := setup(t, false)
	if _, err := New().Apply(context.Background(), env, engine.Plan{}); err == nil || !strings.Contains(err.Error(), "failed to clone") {
		t.Fatalf("err = %v, want the reason", err)
	}
}
