package cleanup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/testutil"
)

func setupHome(t *testing.T, launchers ...string) (string, string) {
	t.Helper()
	home := t.TempDir()
	apps := filepath.Join(home, ".local", "share", "applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range launchers {
		if err := os.WriteFile(filepath.Join(apps, f), []byte("[Desktop Entry]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return home, apps
}

func newTestEnv(home string, runner *testutil.FakeRunner, root bool) *engine.Env {
	return &engine.Env{
		Home:   home,
		Runner: runner,
		IsRoot: root,
	}
}

func TestExactLists(t *testing.T) {
	wantPackages := []string{"cliamp", "libreoffice-fresh", "flowtunes"}
	if !reflect.DeepEqual(Packages, wantPackages) {
		t.Fatalf("Packages = %v, want %v", Packages, wantPackages)
	}
	wantLaunchers := []string{
		"Basecamp.desktop",
		"ChatGPT.desktop",
		"Discord.desktop",
		"Google Contacts.desktop",
		"Google Maps.desktop",
		"Google Messages.desktop",
		"Google Photos.desktop",
		"HEY.desktop",
		"Netflix.desktop",
		"Spotify.desktop",
		"WhatsApp.desktop",
		"X.desktop",
		"YouTube.desktop",
		"Zoom.desktop",
		"Game Vibes.desktop",
	}
	if !reflect.DeepEqual(Launchers, wantLaunchers) {
		t.Fatalf("Launchers = %v, want %v", Launchers, wantLaunchers)
	}
	for _, kept := range []string{"aether", "pinta", "obsidian", "omacut", "monologue", "omacalc", "omawrite", "hype", "signed", "fantasi"} {
		for _, p := range Packages {
			if p == kept {
				t.Fatalf("kept package %s must not be in Packages", kept)
			}
		}
	}
	for _, kept := range []string{"Activity Monitor.desktop", "Herdr.desktop", "Obsidian.desktop"} {
		for _, l := range Launchers {
			if l == kept {
				t.Fatalf("kept launcher %s must not be in Launchers", kept)
			}
		}
	}
}

func TestPlanListsExactChangesWithoutMutating(t *testing.T) {
	home, apps := setupHome(t, "ChatGPT.desktop", "Game Vibes.desktop", "Obsidian.desktop", "Activity Monitor.desktop", "Herdr.desktop")
	runner := testutil.NewFakeRunner("cliamp", "flowtunes", "aether", "pinta")
	env := newTestEnv(home, runner, false)
	step := New()

	plan, err := step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StatePending {
		t.Errorf("status = %q, want pending", plan.Status)
	}
	if !plan.RequiresRoot {
		t.Error("RequiresRoot should be true when packages are installed")
	}
	wantRootArgv := []string{"pacman", "-Rns", "--noconfirm", "--", "cliamp", "flowtunes"}
	if !reflect.DeepEqual(plan.RootArgv, wantRootArgv) {
		t.Errorf("RootArgv = %v, want %v", plan.RootArgv, wantRootArgv)
	}
	if len(plan.Changes) != 4 {
		t.Fatalf("changes = %d (%+v), want 4", len(plan.Changes), plan.Changes)
	}
	wantKinds := []string{"package_remove", "package_remove", "launcher_remove", "launcher_remove"}
	for i, want := range wantKinds {
		if plan.Changes[i].Kind != want {
			t.Errorf("change[%d].Kind = %q, want %q", i, plan.Changes[i].Kind, want)
		}
	}
	if plan.Changes[0].Target != "cliamp" || plan.Changes[1].Target != "flowtunes" {
		t.Errorf("unexpected package change targets: %+v", plan.Changes[:2])
	}
	if plan.Changes[2].Target != filepath.Join(apps, "ChatGPT.desktop") {
		t.Errorf("launcher target = %q", plan.Changes[2].Target)
	}
	if plan.Changes[3].Target != filepath.Join(apps, "Game Vibes.desktop") {
		t.Errorf("launcher target = %q", plan.Changes[3].Target)
	}
	if len(runner.RnsCalls()) != 0 {
		t.Fatalf("Plan must not run pacman -Rns: %v", runner.RnsCalls())
	}
	for _, f := range []string{"ChatGPT.desktop", "Game Vibes.desktop", "Obsidian.desktop", "Activity Monitor.desktop", "Herdr.desktop"} {
		if _, err := os.Lstat(filepath.Join(apps, f)); err != nil {
			t.Errorf("Plan modified launcher %s: %v", f, err)
		}
	}
	if !runner.Installed["cliamp"] || !runner.Installed["flowtunes"] {
		t.Error("Plan modified installed packages")
	}
}

func TestEngineDryRunDoesNotModify(t *testing.T) {
	home, apps := setupHome(t, "ChatGPT.desktop", "Netflix.desktop", "Obsidian.desktop")
	runner := testutil.NewFakeRunner("libreoffice-fresh")
	env := newTestEnv(home, runner, false)
	eng := engine.New(env, New())

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run apply: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1", len(results))
	}
	res := results[0]
	if res.Status != "dry_run" || !res.DryRun {
		t.Errorf("status = %q dryRun = %v, want dry_run/true", res.Status, res.DryRun)
	}
	if !res.RequiresRoot {
		t.Error("dry-run should report RequiresRoot")
	}
	if res.RootCommand != "sudo pacman -Rns --noconfirm -- libreoffice-fresh" {
		t.Errorf("RootCommand = %q", res.RootCommand)
	}
	if len(res.Changes) != 3 || len(res.Applied) != 0 {
		t.Errorf("changes/applied = %d/%d, want 3/0", len(res.Changes), len(res.Applied))
	}
	if len(runner.RnsCalls()) != 0 {
		t.Fatalf("dry-run ran pacman -Rns: %v", runner.RnsCalls())
	}
	for _, f := range []string{"ChatGPT.desktop", "Netflix.desktop", "Obsidian.desktop"} {
		if _, err := os.Lstat(filepath.Join(apps, f)); err != nil {
			t.Errorf("dry-run removed %s: %v", f, err)
		}
	}
	if !runner.Installed["libreoffice-fresh"] {
		t.Error("dry-run removed package from fake state")
	}
}

func TestApplyAsRootRemovesPackagesAndLaunchers(t *testing.T) {
	home, apps := setupHome(t,
		"Discord.desktop",
		"Game Vibes.desktop",
		"Obsidian.desktop",
		"Activity Monitor.desktop",
		"Herdr.desktop",
		"aether.desktop",
	)
	runner := testutil.NewFakeRunner("cliamp", "libreoffice-fresh", "flowtunes", "aether", "pinta")
	env := newTestEnv(home, runner, true)
	var logs []string
	env.Logf = func(format string, args ...any) {
		logs = append(logs, format)
	}
	step := New()

	outcome, err := step.Apply(context.Background(), env, engine.Plan{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(outcome.Applied) != 5 {
		t.Fatalf("applied = %d (%+v), want 5", len(outcome.Applied), outcome.Applied)
	}
	if !strings.Contains(outcome.Message, "3 package(s)") || !strings.Contains(outcome.Message, "2 launcher(s)") {
		t.Errorf("message = %q", outcome.Message)
	}

	rns := runner.RnsCalls()
	if len(rns) != 1 {
		t.Fatalf("pacman -Rns calls = %d, want 1", len(rns))
	}
	wantArgs := []string{"-Rns", "--noconfirm", "--", "cliamp", "libreoffice-fresh", "flowtunes"}
	if !reflect.DeepEqual(rns[0], wantArgs) {
		t.Errorf("pacman args = %v, want %v", rns[0], wantArgs)
	}

	for _, removed := range []string{"Discord.desktop", "Game Vibes.desktop"} {
		if _, err := os.Lstat(filepath.Join(apps, removed)); !os.IsNotExist(err) {
			t.Errorf("%s still present (err=%v)", removed, err)
		}
	}
	for _, kept := range []string{"Obsidian.desktop", "Activity Monitor.desktop", "Herdr.desktop", "aether.desktop"} {
		if _, err := os.Lstat(filepath.Join(apps, kept)); err != nil {
			t.Errorf("kept launcher %s was removed: %v", kept, err)
		}
	}
	for _, kept := range []string{"aether", "pinta"} {
		if !runner.Installed[kept] {
			t.Errorf("kept package %s was removed", kept)
		}
	}

	verify, err := step.Verify(context.Background(), env)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !verify.OK || len(verify.Problems) != 0 {
		t.Errorf("verify = %+v, want OK", verify)
	}
	if len(logs) == 0 {
		t.Error("expected progress logs")
	}
}

func TestApplyLaunchersOnlyNeedsNoRoot(t *testing.T) {
	home, apps := setupHome(t, "X.desktop", "YouTube.desktop", "Obsidian.desktop")
	runner := testutil.NewFakeRunner() // no packages installed
	env := newTestEnv(home, runner, false)
	step := New()

	plan, err := step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.RequiresRoot {
		t.Error("launchers-only plan must not require root")
	}
	if plan.RootArgv != nil || plan.RootCommand != "" {
		t.Errorf("launchers-only plan has root command: %v / %q", plan.RootArgv, plan.RootCommand)
	}
	if len(plan.Changes) != 2 {
		t.Fatalf("changes = %d, want 2", len(plan.Changes))
	}

	eng := engine.New(env, step)
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply without root: %v", err)
	}
	if results[0].Status != "applied" || results[0].RequiresRoot {
		t.Errorf("result = %+v", results[0])
	}
	if len(runner.RnsCalls()) != 0 {
		t.Errorf("no pacman -Rns expected, got %v", runner.RnsCalls())
	}
	for _, f := range []string{"X.desktop", "YouTube.desktop"} {
		if _, err := os.Lstat(filepath.Join(apps, f)); !os.IsNotExist(err) {
			t.Errorf("%s still present", f)
		}
	}
	if _, err := os.Lstat(filepath.Join(apps, "Obsidian.desktop")); err != nil {
		t.Errorf("kept launcher removed: %v", err)
	}
}

func TestApplyRootRequiredReturnsStructuredErrorAndKeepsLaunchers(t *testing.T) {
	home, apps := setupHome(t, "ChatGPT.desktop", "Obsidian.desktop")
	runner := testutil.NewFakeRunner("cliamp", "flowtunes")
	env := newTestEnv(home, runner, false)
	eng := engine.New(env, New())

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err == nil {
		t.Fatal("expected RootRequiredError, got nil")
	}
	if len(results) != 1 || results[0].Status != "root_required" || len(results[0].Applied) != 0 {
		t.Errorf("results = %+v, want one root_required with nothing applied", results)
	}
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) {
		t.Fatalf("error type = %T (%v), want *RootRequiredError", err, err)
	}
	if rootErr.StepID != "cleanup" {
		t.Errorf("StepID = %q", rootErr.StepID)
	}
	wantArgv := []string{"sudo", "pacman", "-Rns", "--noconfirm", "--", "cliamp", "flowtunes"}
	if !reflect.DeepEqual(rootErr.Argv, wantArgv) {
		t.Errorf("Argv = %v, want %v", rootErr.Argv, wantArgv)
	}
	if rootErr.Command() != "sudo pacman -Rns --noconfirm -- cliamp flowtunes" {
		t.Errorf("Command() = %q", rootErr.Command())
	}
	if len(runner.RnsCalls()) != 0 {
		t.Errorf("sudo/pacman -Rns must not be run: %v", runner.RnsCalls())
	}
	if _, err := os.Lstat(filepath.Join(apps, "ChatGPT.desktop")); err != nil {
		t.Errorf("launcher was removed despite root_required: %v", err)
	}
	if !runner.Installed["cliamp"] || !runner.Installed["flowtunes"] {
		t.Error("packages were removed without root")
	}
}

func TestApplyIdempotent(t *testing.T) {
	home, apps := setupHome(t, "Spotify.desktop", "Obsidian.desktop")
	runner := testutil.NewFakeRunner("cliamp")
	env := newTestEnv(home, runner, true)
	eng := engine.New(env, New())

	first, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if first[0].Status != "applied" || len(first[0].Applied) != 2 {
		t.Fatalf("first result = %+v", first[0])
	}

	second, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if second[0].Status != "satisfied" || len(second[0].Changes) != 0 || len(second[0].Applied) != 0 {
		t.Errorf("second result = %+v, want satisfied with no changes", second[0])
	}
	if second[0].Verify == nil || !second[0].Verify.OK {
		t.Errorf("second verify = %+v, want ok", second[0].Verify)
	}
	if len(runner.RnsCalls()) != 1 {
		t.Errorf("pacman -Rns calls = %d, want 1 (idempotent)", len(runner.RnsCalls()))
	}
	if _, err := os.Lstat(filepath.Join(apps, "Obsidian.desktop")); err != nil {
		t.Errorf("kept launcher removed: %v", err)
	}

	plan, err := eng.PlanStep(context.Background(), New())
	if err != nil {
		t.Fatalf("PlanStep: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || plan.RequiresRoot {
		t.Errorf("plan after apply = %+v, want satisfied/no root", plan)
	}
}

func TestApplyVerifiesPackagesGoneAfterRemoval(t *testing.T) {
	home, _ := setupHome(t)
	runner := testutil.NewFakeRunner("cliamp")
	runner.IgnoreRemoval = true
	env := newTestEnv(home, runner, true)
	step := New()

	_, err := step.Apply(context.Background(), env, engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "package still installed after cleanup: cliamp") {
		t.Fatalf("error = %v, want still-installed failure", err)
	}
}

func TestApplyPacmanFailureStopsBeforeLaunchers(t *testing.T) {
	home, apps := setupHome(t, "Basecamp.desktop")
	runner := testutil.NewFakeRunner("cliamp")
	runner.RemoveResult = &engine.CmdResult{ExitCode: 1, Stderr: "transaction failed"}
	env := newTestEnv(home, runner, true)
	step := New()

	_, err := step.Apply(context.Background(), env, engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "transaction failed") {
		t.Fatalf("error = %v, want pacman failure detail", err)
	}
	if _, statErr := os.Lstat(filepath.Join(apps, "Basecamp.desktop")); statErr != nil {
		t.Errorf("launcher removed despite package failure: %v", statErr)
	}
}

func TestVerifyFailsOnRemainingItemsAndPassesWhenAbsent(t *testing.T) {
	home, apps := setupHome(t, "ChatGPT.desktop", "Game Vibes.desktop", "Obsidian.desktop")
	runner := testutil.NewFakeRunner("flowtunes")
	env := newTestEnv(home, runner, false)
	step := New()

	fail, err := step.Verify(context.Background(), env)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if fail.OK {
		t.Fatalf("Verify should fail: %+v", fail)
	}
	joined := strings.Join(fail.Problems, "\n")
	for _, want := range []string{"package still installed: flowtunes", "launcher still present: ChatGPT.desktop", "launcher still present: Game Vibes.desktop"} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems missing %q: %v", want, fail.Problems)
		}
	}
	if strings.Contains(joined, "Obsidian.desktop") {
		t.Errorf("kept launcher reported as problem: %v", fail.Problems)
	}
	// Verify is read-only.
	if _, err := os.Lstat(filepath.Join(apps, "ChatGPT.desktop")); err != nil {
		t.Errorf("Verify removed a launcher: %v", err)
	}

	if err := os.Remove(filepath.Join(apps, "ChatGPT.desktop")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(apps, "Game Vibes.desktop")); err != nil {
		t.Fatal(err)
	}
	delete(runner.Installed, "flowtunes")

	pass, err := step.Verify(context.Background(), env)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !pass.OK || len(pass.Problems) != 0 {
		t.Errorf("Verify = %+v, want pass with no problems", pass)
	}
}

func TestSymlinkLauncherIsRemoved(t *testing.T) {
	home, apps := setupHome(t)
	link := filepath.Join(apps, "Discord.desktop")
	if err := os.Symlink("/nonexistent/target.desktop", link); err != nil {
		t.Fatal(err)
	}
	runner := testutil.NewFakeRunner()
	env := newTestEnv(home, runner, false)
	step := New()

	plan, err := step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].Target != link {
		t.Fatalf("plan changes = %+v, want symlink launcher", plan.Changes)
	}
	if _, err := step.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("symlink launcher still present (err=%v)", err)
	}
}

func TestApplicationsDirOverride(t *testing.T) {
	home := t.TempDir()
	apps := t.TempDir()
	if err := os.WriteFile(filepath.Join(apps, "HEY.desktop"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := testutil.NewFakeRunner()
	env := &engine.Env{Home: home, ApplicationsDir: apps, Runner: runner}
	plan, err := New().Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].Target != filepath.Join(apps, "HEY.desktop") {
		t.Errorf("changes = %+v, want override dir launcher", plan.Changes)
	}
}

func TestPacmanUnavailableIsReported(t *testing.T) {
	home, _ := setupHome(t)
	runner := testutil.NewFakeRunner()
	runner.QueryErr = errors.New("exec: pacman: executable file not found")
	env := newTestEnv(home, runner, false)

	if _, err := New().Plan(context.Background(), env); err == nil || !strings.Contains(err.Error(), "pacman") {
		t.Fatalf("Plan error = %v, want pacman error", err)
	}
	if _, err := New().Verify(context.Background(), env); err == nil {
		t.Fatal("Verify should report pacman error")
	}
}
