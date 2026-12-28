package hardware

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps/links"
)

type fakeRunner struct {
	installed, running bool
	calls              []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	call := name + " " + strings.Join(args, " ")
	ok := true
	switch {
	case strings.HasPrefix(call, "pacman -Q"):
		ok = f.installed
	case strings.HasPrefix(call, "systemctl is-"):
		ok = f.running
	default:
		f.calls = append(f.calls, call)
		f.installed = f.installed || strings.HasPrefix(call, "pacman -S")
		f.running = f.running || strings.HasPrefix(call, "systemctl restart")
	}
	if ok {
		return engine.CmdResult{}, nil
	}
	return engine.CmdResult{ExitCode: 1}, nil
}

func setup(t *testing.T) (*Step, *engine.Env, *fakeRunner, string) {
	t.Helper()
	dotfiles, root := t.TempDir(), t.TempDir()
	for _, f := range files {
		if err := writeFile(filepath.Join(dotfiles, "config", f.source), []byte(f.source)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(links.DotfilesEnv, dotfiles)
	runner := &fakeRunner{}
	return NewWithConfig(Config{Root: root, SelfExe: "/bin/rn-setup"}), &engine.Env{Home: t.TempDir(), Runner: runner}, runner, root
}

func TestNeedsRootAndNamesTheCheckout(t *testing.T) {
	step, env, runner, _ := setup(t)
	plan, err := step.Plan(context.Background(), env)
	if err != nil || plan.Status != engine.StatePending || !plan.RequiresRoot || len(plan.Changes) != len(files)+3 {
		t.Fatalf("plan: %+v, %v", plan, err)
	}
	_, err = step.Apply(context.Background(), env, plan)
	var root *engine.RootRequiredError
	if !errors.As(err, &root) || !strings.HasPrefix(root.Command(), "sudo env DOTFILES_DIR=/") {
		t.Fatalf("want root error naming the checkout, got %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("changed the system without root: %v", runner.calls)
	}
}

func TestApplyInstallsBacksUpAndSettles(t *testing.T) {
	step, env, runner, root := setup(t)
	env.IsRoot = true
	conf := filepath.Join(root, "etc/keyd/default.conf")
	if err := writeFile(conf, []byte("mine")); err != nil {
		t.Fatal(err)
	}
	if _, err := step.Apply(context.Background(), env, engine.Plan{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(conf); string(got) != "keyd/default.conf" {
		t.Fatalf("keyd config: %q", got)
	}
	if got, _ := os.ReadFile(conf + ".rn-setup.bak"); string(got) != "mine" {
		t.Fatalf("backup: %q", got)
	}
	res, err := step.Verify(context.Background(), env)
	if err != nil || !res.OK {
		t.Fatalf("verify: %+v, %v", res, err)
	}
	before := len(runner.calls)
	if _, err := step.Apply(context.Background(), env, engine.Plan{}); err != nil || len(runner.calls) != before {
		t.Fatalf("second apply was not a no-op: %v, %v", err, runner.calls[before:])
	}
}

func TestLaptopProfileSkipsOnboardBluetoothRule(t *testing.T) {
	step, env, _, root := setup(t)
	env.Profile = "laptop"
	plan, err := step.Plan(context.Background(), env)
	if err != nil || plan.Status != engine.StatePending || len(plan.Changes) != len(files)+2 {
		t.Fatalf("laptop plan: %+v, %v", plan, err)
	}
	for _, a := range plan.Changes {
		if strings.Contains(a.Target, "60-disable-onboard-bluetooth") {
			t.Fatalf("laptop plan must skip the onboard Bluetooth rule: %+v", a)
		}
	}
	if !strings.Contains(strings.Join(plan.RootArgv, " "), "RN_SETUP_PROFILE=laptop") {
		t.Fatalf("root argv must carry the profile: %v", plan.RootArgv)
	}

	env.IsRoot = true
	if _, err := step.Apply(context.Background(), env, engine.Plan{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "etc/udev/rules.d/60-disable-onboard-bluetooth.rules")); !os.IsNotExist(err) {
		t.Errorf("laptop apply installed the onboard Bluetooth rule: %v", err)
	}
	// The skipped rule does not fail verify on the laptop profile.
	if res, err := step.Verify(context.Background(), env); err != nil || !res.OK {
		t.Fatalf("laptop verify: %+v, %v", res, err)
	}
}

func TestVerifyReportsDrift(t *testing.T) {
	step, env, runner, _ := setup(t)
	runner.installed = true
	res, err := step.Verify(context.Background(), env)
	if err != nil || res.OK || len(res.Problems) != len(files)+1 {
		t.Fatalf("verify: %+v, %v", res, err)
	}
}
