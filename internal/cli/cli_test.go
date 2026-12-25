package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps/cleanup"
	"github.com/rmnicola/rn-setup/internal/testutil"
)

type testEnv struct {
	app    *App
	home   string
	apps   string
	runner *testutil.FakeRunner
	env    *engine.Env
}

func newTestEnv(t *testing.T, root bool, packages []string, launchers ...string) *testEnv {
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
	runner := testutil.NewFakeRunner(packages...)
	env := &engine.Env{Home: home, Runner: runner, IsRoot: root}
	app := &App{
		Version: "test",
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
		IsTTY:   func() bool { return false },
		NewEngine: func() (*engine.Engine, error) {
			return engine.New(env, cleanup.New()), nil
		},
		RunTUI: func(*engine.Engine) error {
			t.Fatal("RunTUI must not be called in non-interactive tests")
			return nil
		},
	}
	return &testEnv{app: app, home: home, apps: apps, runner: runner, env: env}
}

func (te *testEnv) run(args ...string) (int, string, string) {
	te.app.Stdout.(*bytes.Buffer).Reset()
	te.app.Stderr.(*bytes.Buffer).Reset()
	code := te.app.Run(args)
	return code, te.app.Stdout.(*bytes.Buffer).String(), te.app.Stderr.(*bytes.Buffer).String()
}

func parseJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("stdout is not a single valid JSON document: %v\nstdout:\n%s", err, out)
	}
	return v
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestNoArgsNonTTYPrintsHelpAndDoesNotOpenTUI(t *testing.T) {
	te := newTestEnv(t, false, nil)
	code, out, errOut := te.run()
	if code != ExitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	if !strings.Contains(out, "Usage:") || !strings.Contains(out, "Exit codes:") {
		t.Errorf("help missing from stdout: %q", out)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}
	if fileExists(filepath.Join(te.home, ".local", "state", "omarchy", "preinstalls-removed")) {
		t.Error("must not create Omarchy preinstalls-removed marker")
	}
}

func TestNoArgsTTYLaunchesTUI(t *testing.T) {
	te := newTestEnv(t, false, nil)
	launched := false
	te.app.IsTTY = func() bool { return true }
	te.app.RunTUI = func(eng *engine.Engine) error {
		launched = true
		if len(eng.Steps()) != 1 || eng.Steps()[0].ID() != "cleanup" {
			t.Errorf("unexpected engine steps: %v", eng.Steps())
		}
		return nil
	}
	code, _, _ := te.run()
	if code != ExitOK || !launched {
		t.Fatalf("exit = %d launched = %v, want 0/true", code, launched)
	}
}

func TestTUIErrors(t *testing.T) {
	te := newTestEnv(t, false, nil)
	if code, _, errOut := te.run("tui"); code != ExitUsage || !strings.Contains(errOut, "tui_requires_terminal") {
		t.Errorf("tui non-TTY: code=%d stderr=%q", code, errOut)
	}
	code, out, _ := te.run("tui", "--json")
	if code != ExitUsage {
		t.Errorf("tui --json exit = %d, want %d", code, ExitUsage)
	}
	v := parseJSON(t, out)
	errObj := v["error"].(map[string]any)
	if errObj["code"] != "invalid_usage" {
		t.Errorf("error.code = %v", errObj["code"])
	}
}

func TestListJSON(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp"}, "ChatGPT.desktop", "Obsidian.desktop")
	code, out, errOut := te.run("list", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d, want 0 (stderr=%q)", code, errOut)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}
	v := parseJSON(t, out)
	if v["ok"] != true {
		t.Errorf("ok = %v", v["ok"])
	}
	steps := v["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("steps = %d", len(steps))
	}
	step := steps[0].(map[string]any)
	if step["id"] != "cleanup" || step["status"] != "pending" || step["destructive"] != true {
		t.Errorf("step = %v", step)
	}
	if step["requires_root"] != true {
		t.Errorf("requires_root = %v", step["requires_root"])
	}
	if step["root_command"] != "sudo pacman -Rns --noconfirm -- cliamp" {
		t.Errorf("root_command = %v", step["root_command"])
	}
	if int(step["pending_changes"].(float64)) != 2 {
		t.Errorf("pending_changes = %v", step["pending_changes"])
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
		t.Error("list modified launchers")
	}
}

func TestListDoesNotCreateOmarchyMarker(t *testing.T) {
	te := newTestEnv(t, false, nil)
	te.run("list", "--json")
	marker := filepath.Join(te.home, ".local", "state", "omarchy", "preinstalls-removed")
	if fileExists(marker) {
		t.Fatal("Omarchy preinstalls-removed marker must never be created")
	}
}

func TestPlanJSONIsReadOnly(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp", "flowtunes"}, "Discord.desktop", "Obsidian.desktop")
	code, out, errOut := te.run("plan", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, errOut)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty in JSON mode", errOut)
	}
	v := parseJSON(t, out)
	sum := v["summary"].(map[string]any)
	if int(sum["pending_changes"].(float64)) != 3 || sum["requires_root"] != true || sum["destructive"] != true {
		t.Errorf("summary = %v", sum)
	}
	steps := v["steps"].([]any)
	plan := steps[0].(map[string]any)
	if plan["step_id"] != "cleanup" || plan["status"] != "pending" {
		t.Errorf("plan = %v", plan)
	}
	changes := plan["changes"].([]any)
	if len(changes) != 3 {
		t.Fatalf("changes = %v", changes)
	}
	rootArgv := plan["root_argv"].([]any)
	got := make([]string, len(rootArgv))
	for i, a := range rootArgv {
		got[i] = a.(string)
	}
	want := "pacman -Rns --noconfirm -- cliamp flowtunes"
	if strings.Join(got, " ") != want {
		t.Errorf("root_argv = %v, want %q", got, want)
	}
	if plan["root_command"] != "sudo "+want {
		t.Errorf("root_command = %v", plan["root_command"])
	}
	if len(te.runner.RnsCalls()) != 0 || !te.runner.Installed["cliamp"] {
		t.Error("plan mutated packages")
	}
	if !fileExists(filepath.Join(te.apps, "Discord.desktop")) {
		t.Error("plan removed launcher")
	}
}

func TestApplyDryRunJSON(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp"}, "ChatGPT.desktop", "Obsidian.desktop")
	code, out, errOut := te.run("apply", "--dry-run", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d (stderr=%q out=%s)", code, errOut, out)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}
	v := parseJSON(t, out)
	if v["ok"] != true || v["dry_run"] != true {
		t.Errorf("response = %v", v)
	}
	res := v["results"].([]any)[0].(map[string]any)
	if res["status"] != "dry_run" || res["dry_run"] != true || res["requires_root"] != true {
		t.Errorf("result = %v", res)
	}
	if res["root_command"] != "sudo pacman -Rns --noconfirm -- cliamp" {
		t.Errorf("root_command = %v", res["root_command"])
	}
	if len(res["changes"].([]any)) != 2 {
		t.Errorf("changes = %v", res["changes"])
	}
	if len(te.runner.RnsCalls()) != 0 {
		t.Errorf("dry-run called pacman -Rns: %v", te.runner.RnsCalls())
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) || !fileExists(filepath.Join(te.apps, "Obsidian.desktop")) {
		t.Error("dry-run modified launchers")
	}
}

func TestApplyDestructiveRequiresYes(t *testing.T) {
	te := newTestEnv(t, false, nil, "ChatGPT.desktop")
	code, out, _ := te.run("apply", "--only", "cleanup", "--json")
	if code != ExitConfirmRequired {
		t.Fatalf("exit = %d, want %d", code, ExitConfirmRequired)
	}
	v := parseJSON(t, out)
	errObj := v["error"].(map[string]any)
	if errObj["code"] != "confirmation_required" {
		t.Errorf("error = %v", errObj)
	}
	if !strings.Contains(errObj["command"].(string), "--yes") {
		t.Errorf("command = %v, want --yes hint", errObj["command"])
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
		t.Error("launcher removed without --yes")
	}
}

func TestApplyRootRequiredJSON(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp", "libreoffice-fresh"}, "ChatGPT.desktop", "Obsidian.desktop")
	code, out, _ := te.run("apply", "--only", "cleanup", "--yes", "--json")
	if code != ExitRootRequired {
		t.Fatalf("exit = %d, want %d", code, ExitRootRequired)
	}
	v := parseJSON(t, out)
	if v["ok"] != false {
		t.Errorf("ok = %v", v["ok"])
	}
	errObj := v["error"].(map[string]any)
	if errObj["code"] != "root_required" {
		t.Errorf("error.code = %v", errObj["code"])
	}
	if errObj["step"] != "cleanup" {
		t.Errorf("error.step = %v", errObj["step"])
	}
	wantCmd := "sudo pacman -Rns --noconfirm -- cliamp libreoffice-fresh"
	if errObj["command"] != wantCmd {
		t.Errorf("error.command = %q, want %q", errObj["command"], wantCmd)
	}
	argv := errObj["argv"].([]any)
	if len(argv) != 7 || argv[0] != "sudo" {
		t.Errorf("error.argv = %v", argv)
	}
	if len(te.runner.RnsCalls()) != 0 {
		t.Errorf("pacman -Rns ran without root: %v", te.runner.RnsCalls())
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
		t.Error("launcher removed despite root_required")
	}
	if !te.runner.Installed["cliamp"] {
		t.Error("package removed despite root_required")
	}
}

func TestApplyLaunchersOnlySucceedsWithoutRoot(t *testing.T) {
	te := newTestEnv(t, false, nil, "ChatGPT.desktop", "Obsidian.desktop")
	code, out, errOut := te.run("apply", "--yes", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d (stderr=%q out=%s)", code, errOut, out)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}
	v := parseJSON(t, out)
	res := v["results"].([]any)[0].(map[string]any)
	if res["status"] != "applied" || res["requires_root"] != false {
		t.Errorf("result = %v", res)
	}
	verify := res["verify"].(map[string]any)
	if verify["ok"] != true {
		t.Errorf("verify = %v", verify)
	}
	if fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
		t.Error("launcher was not removed")
	}
	if !fileExists(filepath.Join(te.apps, "Obsidian.desktop")) {
		t.Error("kept launcher was removed")
	}
	// Second run is idempotent.
	code, out, _ = te.run("apply", "--yes", "--json")
	if code != ExitOK {
		t.Fatalf("second apply exit = %d", code)
	}
	v = parseJSON(t, out)
	res = v["results"].([]any)[0].(map[string]any)
	if res["status"] != "satisfied" {
		t.Errorf("second result = %v", res)
	}
	if filenames := te.runner.RnsCalls(); len(filenames) != 0 {
		t.Errorf("unexpected pacman -Rns calls: %v", filenames)
	}
}

func TestApplyAsRootRemovesAll(t *testing.T) {
	te := newTestEnv(t, true, []string{"cliamp", "libreoffice-fresh", "flowtunes"}, "Game Vibes.desktop", "Obsidian.desktop")
	code, out, errOut := te.run("apply", "--yes", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d (stderr=%q out=%s)", code, errOut, out)
	}
	v := parseJSON(t, out)
	res := v["results"].([]any)[0].(map[string]any)
	if res["status"] != "applied" || res["requires_root"] != true {
		t.Errorf("result = %v", res)
	}
	if len(res["applied"].([]any)) != 4 {
		t.Errorf("applied = %v", res["applied"])
	}
	if fileExists(filepath.Join(te.apps, "Game Vibes.desktop")) {
		t.Error("launcher not removed")
	}
	if !fileExists(filepath.Join(te.apps, "Obsidian.desktop")) {
		t.Error("kept launcher removed")
	}
	rns := te.runner.RnsCalls()
	if len(rns) != 1 {
		t.Fatalf("pacman -Rns calls = %d", len(rns))
	}
	want := "-Rns --noconfirm -- cliamp libreoffice-fresh flowtunes"
	if strings.Join(rns[0], " ") != want {
		t.Errorf("rns args = %v, want %q", rns[0], want)
	}
}

func TestApplyRootFailureJSON(t *testing.T) {
	te := newTestEnv(t, true, []string{"cliamp"}, "ChatGPT.desktop")
	te.runner.RemoveResult = &engine.CmdResult{ExitCode: 1, Stderr: "transaction failed"}
	code, out, _ := te.run("apply", "--yes", "--json")
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	v := parseJSON(t, out)
	if v["ok"] != false {
		t.Errorf("ok = %v", v["ok"])
	}
	errObj := v["error"].(map[string]any)
	if errObj["code"] != "apply_failed" || !strings.Contains(errObj["message"].(string), "transaction failed") {
		t.Errorf("error = %v", errObj)
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
		t.Error("launcher removed despite package failure")
	}
}

func TestVerifyJSON(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp"}, "ChatGPT.desktop", "Obsidian.desktop")
	code, out, _ := te.run("verify", "--json")
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	v := parseJSON(t, out)
	if v["ok"] != false {
		t.Errorf("ok = %v", v["ok"])
	}
	res := v["results"].([]any)[0].(map[string]any)
	if res["step_id"] != "cleanup" || res["ok"] != false {
		t.Errorf("result = %v", res)
	}
	problems := res["problems"].([]any)
	if len(problems) != 2 {
		t.Errorf("problems = %v", problems)
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
		t.Error("verify modified launcher")
	}

	// Satisfy everything and verify passes.
	if err := os.Remove(filepath.Join(te.apps, "ChatGPT.desktop")); err != nil {
		t.Fatal(err)
	}
	delete(te.runner.Installed, "cliamp")
	code, out, _ = te.run("verify", "--json")
	if code != ExitOK {
		t.Fatalf("verify after cleanup exit = %d", code)
	}
	v = parseJSON(t, out)
	if v["ok"] != true {
		t.Errorf("ok = %v", v["ok"])
	}
}

func TestStatusJSONIsReadOnly(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp"}, "ChatGPT.desktop", "Obsidian.desktop")
	code, out, errOut := te.run("status", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, errOut)
	}
	if errOut != "" {
		t.Errorf("stderr = %q", errOut)
	}
	v := parseJSON(t, out)
	if v["ok"] != true || v["verified"] != false {
		t.Errorf("response = %v", v)
	}
	step := v["steps"].([]any)[0].(map[string]any)
	if step["status"] != "pending" || step["verify_ok"] != false {
		t.Errorf("step = %v", step)
	}
	if len(step["problems"].([]any)) != 2 {
		t.Errorf("problems = %v", step["problems"])
	}
	if !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) || len(te.runner.RnsCalls()) != 0 {
		t.Error("status mutated system")
	}
}

func TestUnknownStepAndFlagJSON(t *testing.T) {
	te := newTestEnv(t, false, nil)
	code, out, _ := te.run("plan", "--only", "nope", "--json")
	if code != ExitUsage {
		t.Fatalf("exit = %d, want %d", code, ExitUsage)
	}
	v := parseJSON(t, out)
	errObj := v["error"].(map[string]any)
	if errObj["code"] != "unknown_step" {
		t.Errorf("error = %v", errObj)
	}
	avail := errObj["available"].([]any)
	if len(avail) != 1 || avail[0] != "cleanup" {
		t.Errorf("available = %v", avail)
	}

	code, out, _ = te.run("plan", "--bogus", "--json")
	if code != ExitUsage {
		t.Fatalf("unknown flag exit = %d, want %d", code, ExitUsage)
	}
	v = parseJSON(t, out)
	if v["error"].(map[string]any)["code"] != "invalid_usage" {
		t.Errorf("error = %v", v)
	}
}

func TestInspectFailureJSON(t *testing.T) {
	te := newTestEnv(t, false, nil)
	te.runner.QueryErr = os.ErrNotExist
	code, out, _ := te.run("plan", "--json")
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	v := parseJSON(t, out)
	if v["error"].(map[string]any)["code"] != "inspect_failed" {
		t.Errorf("error = %v", v["error"])
	}
	// list degrades gracefully instead of failing.
	code, out, _ = te.run("list", "--json")
	if code != ExitOK {
		t.Fatalf("list exit = %d, want 0", code)
	}
	v = parseJSON(t, out)
	step := v["steps"].([]any)[0].(map[string]any)
	if step["status"] != "error" || step["error"] == nil {
		t.Errorf("list step = %v", step)
	}
}

func TestOnlyCommaSeparatedAndRepeated(t *testing.T) {
	te := newTestEnv(t, false, nil)
	code, out, _ := te.run("plan", "--only", "cleanup,cleanup", "--only=cleanup", "--json")
	if code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	v := parseJSON(t, out)
	if len(v["steps"].([]any)) != 1 {
		t.Errorf("steps = %v", v["steps"])
	}
}

func TestVersion(t *testing.T) {
	te := newTestEnv(t, false, nil)
	code, out, _ := te.run("version")
	if code != ExitOK || strings.TrimSpace(out) != "rn-setup test" {
		t.Errorf("version: code=%d out=%q", code, out)
	}
	code, out, _ = te.run("version", "--json")
	if code != ExitOK {
		t.Fatalf("version --json exit = %d", code)
	}
	v := parseJSON(t, out)
	if v["version"] != "test" || v["ok"] != true {
		t.Errorf("version json = %v", v)
	}
}

func TestHumanVerifyOutput(t *testing.T) {
	te := newTestEnv(t, false, []string{"cliamp"})
	code, out, _ := te.run("verify")
	if code != ExitFailure {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(out, "FAIL - cleanup") || !strings.Contains(out, "package still installed: cliamp") {
		t.Errorf("human verify output = %q", out)
	}
}

func TestHelpCommand(t *testing.T) {
	te := newTestEnv(t, false, nil)
	code, out, _ := te.run("help")
	if code != ExitOK || !strings.Contains(out, "rn-setup apply") || !strings.Contains(out, "Exit codes:") {
		t.Errorf("help: code=%d out=%q", code, out)
	}
}

func TestEmptyOnlyNeverSelectsEverything(t *testing.T) {
	for _, args := range [][]string{{"--only", ""}, {"--only="}, {"--only", ","}} {
		te := newTestEnv(t, true, []string{"cliamp"}, "ChatGPT.desktop")
		code, _, _ := te.run(append([]string{"apply", "--yes"}, args...)...)
		if code != ExitUsage || len(te.runner.RnsCalls()) != 0 || !fileExists(filepath.Join(te.apps, "ChatGPT.desktop")) {
			t.Errorf("%v: exit = %d, calls = %v", args, code, te.runner.RnsCalls())
		}
	}
}
