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
	calls []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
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
	if out, err := s.Apply(ctx, env, plan); err != nil || len(out.Applied) != 1 {
		t.Fatalf("apply = %+v, %v", out, err)
	}
	want := "omarchy plugin add " + PluginURL + " --yes|omarchy restart shell"
	if got := strings.Join(runner.calls, "|"); got != want {
		t.Fatalf("calls = %s, want %s", got, want)
	}
	if _, err := s.Apply(ctx, env, plan); err != nil || len(runner.calls) != 2 {
		t.Fatalf("second apply must be a no-op: %v, %v", runner.calls, err)
	}
	if v, _ := s.Verify(ctx, env); !v.OK {
		t.Fatalf("verify = %+v", v)
	}
}

func TestApplyReportsFailedAdd(t *testing.T) {
	env, _ := setup(t, false)
	if _, err := New().Apply(context.Background(), env, engine.Plan{}); err == nil || !strings.Contains(err.Error(), "failed to clone") {
		t.Fatalf("err = %v, want the reason", err)
	}
}
