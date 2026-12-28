package openrgb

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
	mu            sync.Mutex
	calls         []call
	installed     bool
	queryErr      error
	listOutput    string
	listResult    *engine.CmdResult
	listErr       error
	installResult *engine.CmdResult
	installErr    error
	offResult     *engine.CmdResult
	offErr        error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{name: name, args: append([]string(nil), args...)})

	switch {
	case name == "pacman" && len(args) == 2 && args[0] == "-Q" && args[1] == Package:
		if f.queryErr != nil {
			return engine.CmdResult{}, f.queryErr
		}
		if f.installed {
			return engine.CmdResult{Stdout: "openrgb 1.1-1\n", ExitCode: 0}, nil
		}
		return engine.CmdResult{Stderr: "error: package 'openrgb' was not found", ExitCode: 1}, nil

	case name == "pacman" && len(args) > 0 && args[0] == "-S":
		if f.installErr != nil {
			return engine.CmdResult{}, f.installErr
		}
		if f.installResult != nil {
			return *f.installResult, nil
		}
		for _, a := range args {
			if a == Package {
				f.installed = true
			}
		}
		return engine.CmdResult{ExitCode: 0}, nil

	case name == "openrgb" && len(args) == 1 && args[0] == "--list-devices":
		if f.listErr != nil {
			return engine.CmdResult{}, f.listErr
		}
		if f.listResult != nil {
			return *f.listResult, nil
		}
		return engine.CmdResult{Stdout: f.listOutput, ExitCode: 0}, nil

	case name == "openrgb" && len(args) == 4 && args[0] == "-d" && args[2] == "-m" && args[3] == "Off":
		if f.offErr != nil {
			return engine.CmdResult{}, f.offErr
		}
		if f.offResult != nil {
			return *f.offResult, nil
		}
		return engine.CmdResult{ExitCode: 0}, nil
	}
	return engine.CmdResult{}, fmt.Errorf("unexpected command: %s %s", name, strings.Join(args, " "))
}

func (f *fakeRunner) allCalls() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

func (f *fakeRunner) countOffCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.name == "openrgb" && len(c.args) == 4 && c.args[0] == "-d" && c.args[2] == "-m" && c.args[3] == "Off" {
			n++
		}
	}
	return n
}

func (f *fakeRunner) callsFor(name string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]call, 0)
	for _, c := range f.calls {
		if c.name == name {
			out = append(out, c)
		}
	}
	return out
}

const asusOutput = "0: ASUS TUF GAMING B550M-PLUS WIFI II\n"

type fixture struct {
	t      *testing.T
	home   string
	runner *fakeRunner
}

func newFixture(t *testing.T, installed bool) *fixture {
	return &fixture{
		t:      t,
		home:   t.TempDir(),
		runner: &fakeRunner{installed: installed, listOutput: asusOutput},
	}
}

func (f *fixture) env(root bool) *engine.Env {
	return &engine.Env{Home: f.home, Runner: f.runner, IsRoot: root}
}

func (f *fixture) markerPath() string {
	return filepath.Join(f.home, filepath.FromSlash(MarkerRelative))
}

func (f *fixture) writeMarker(content string) {
	f.t.Helper()
	path := f.markerPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func actionKinds(actions []engine.Action) []string {
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.Kind
	}
	return out
}

func TestPlanMissingPackageShowsExactInstallAndRootArgv(t *testing.T) {
	f := newFixture(t, false)
	step := New()
	eng := engine.New(f.env(false), step)
	plan, err := eng.PlanStep(context.Background(), step)
	if err != nil {
		t.Fatalf("PlanStep: %v", err)
	}
	if plan.Status != engine.StatePending || !plan.RequiresRoot {
		t.Fatalf("plan = %+v, want pending/requires root", plan)
	}
	wantArgv := []string{"pacman", "-S", "--noconfirm", "--needed", "openrgb"}
	if !reflect.DeepEqual(plan.RootArgv, wantArgv) {
		t.Errorf("RootArgv = %v, want %v", plan.RootArgv, wantArgv)
	}
	if plan.RootCommand != "sudo pacman -S --noconfirm --needed openrgb" {
		t.Errorf("RootCommand = %q", plan.RootCommand)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].Kind != "package_install" || plan.Changes[0].Target != Package {
		t.Errorf("changes = %+v, want package_install openrgb", plan.Changes)
	}
	if len(f.runner.callsFor("openrgb")) != 0 {
		t.Errorf("Plan must not call openrgb while package is missing: %+v", f.runner.allCalls())
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("Plan wrote marker: %v", err)
	}
}

func TestMissingPackageApplyNonRootReturnsRootRequiredNoTouch(t *testing.T) {
	f := newFixture(t, false)
	eng := engine.New(f.env(false), New())
	_, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err == nil {
		t.Fatal("expected RootRequiredError")
	}
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) {
		t.Fatalf("error = %T, want *RootRequiredError", err)
	}
	want := "sudo pacman -S --noconfirm --needed openrgb"
	if rootErr.Command() != want {
		t.Errorf("Command() = %q, want %q", rootErr.Command(), want)
	}
	if len(f.runner.callsFor("pacman")) > 1 {
		t.Errorf("must not run pacman -S without root: %+v", f.runner.allCalls())
	}
	if f.runner.installed {
		t.Error("package installed without root")
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("marker written despite root_required: %v", err)
	}
}

func TestTUIInstallFlowThenUserAppliesOff(t *testing.T) {
	f := newFixture(t, false)
	step := New()
	eng := engine.New(f.env(false), step)

	_, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) || rootErr.Command() != "sudo pacman -S --noconfirm --needed openrgb" {
		t.Fatalf("initial apply error = %v, want root_required install", err)
	}

	// Simulate the TUI having run the sudo pacman command interactively.
	f.runner.mu.Lock()
	f.runner.installed = true
	f.runner.mu.Unlock()

	plan, err := step.Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan after install: %v", err)
	}
	if plan.Status != engine.StatePending || plan.RequiresRoot {
		t.Fatalf("plan after install = %+v, want pending without root", plan)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].Kind != "openrgb_off" {
		t.Fatalf("changes = %+v, want openrgb_off", plan.Changes)
	}

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply after install: %v", err)
	}
	if results[0].Status != "applied" || results[0].RequiresRoot {
		t.Errorf("result = %+v", results[0])
	}
	if results[0].Verify == nil || !results[0].Verify.OK {
		t.Errorf("verify = %+v", results[0].Verify)
	}
	if _, err := os.Stat(f.markerPath()); err != nil {
		t.Errorf("marker missing after apply: %v", err)
	}
	if f.runner.countOffCalls() != 1 {
		t.Errorf("off calls = %d, want 1", f.runner.countOffCalls())
	}

	results, err = eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if results[0].Status != "satisfied" {
		t.Errorf("second result = %+v", results[0])
	}
	if f.runner.countOffCalls() != 1 {
		t.Errorf("second apply reran openrgb off")
	}
}

func TestRootApplyInstallsThenTurnsOffAndVerifies(t *testing.T) {
	f := newFixture(t, false)
	step := New()
	eng := engine.New(f.env(true), step)

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply as root: %v", err)
	}
	res := results[0]
	if res.Status != "applied" || !res.RequiresRoot {
		t.Errorf("result = %+v", res)
	}
	if got := actionKinds(res.Applied); !reflect.DeepEqual(got, []string{"package_install", "openrgb_off"}) {
		t.Errorf("applied = %v, want package_install + openrgb_off", got)
	}
	if res.Verify == nil || !res.Verify.OK {
		t.Errorf("verify = %+v", res.Verify)
	}
	if !strings.Contains(res.Message, "installed package openrgb") {
		t.Errorf("message = %q", res.Message)
	}
	if !f.runner.installed {
		t.Error("package not installed")
	}
	if _, err := os.Stat(f.markerPath()); err != nil {
		t.Errorf("marker missing: %v", err)
	}
	if f.runner.countOffCalls() != 1 {
		t.Errorf("off calls = %d, want 1", f.runner.countOffCalls())
	}
	installCalls := f.runner.callsFor("pacman")
	foundInstall := false
	for _, c := range installCalls {
		if strings.Join(c.args, " ") == "-S --noconfirm --needed openrgb" {
			foundInstall = true
		}
	}
	if !foundInstall {
		t.Errorf("pacman install call missing: %+v", installCalls)
	}
	offCalls := f.runner.callsFor("openrgb")
	foundOff := false
	for _, c := range offCalls {
		if reflect.DeepEqual(c.args, []string{"-d", "0", "-m", "Off"}) {
			foundOff = true
		}
	}
	if !foundOff {
		t.Errorf("openrgb off call missing: %+v", offCalls)
	}
}

func TestPlanDeviceActionAndReadOnly(t *testing.T) {
	f := newFixture(t, true)
	step := New()
	plan, err := step.Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StatePending || plan.RequiresRoot {
		t.Fatalf("plan = %+v, want pending without root", plan)
	}
	if len(plan.Changes) != 1 {
		t.Fatalf("changes = %+v, want 1", plan.Changes)
	}
	ch := plan.Changes[0]
	if ch.Kind != "openrgb_off" {
		t.Errorf("Kind = %q, want openrgb_off", ch.Kind)
	}
	if ch.Target != "ASUS TUF GAMING B550M-PLUS WIFI II" {
		t.Errorf("Target = %q", ch.Target)
	}
	wantDesc := "Turn off ASUS TUF GAMING B550M-PLUS WIFI II with `openrgb -d 0 -m Off`"
	if ch.Description != wantDesc {
		t.Errorf("Description = %q, want %q", ch.Description, wantDesc)
	}
	if f.runner.countOffCalls() != 0 {
		t.Errorf("Plan ran openrgb off")
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("Plan wrote marker: %v", err)
	}
}

func TestDryRunDoesNotMutateOrRunOff(t *testing.T) {
	t.Run("installed device", func(t *testing.T) {
		f := newFixture(t, true)
		eng := engine.New(f.env(false), New())
		results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{DryRun: true})
		if err != nil {
			t.Fatalf("dry-run: %v", err)
		}
		res := results[0]
		if res.Status != "dry_run" || !res.DryRun || res.RequiresRoot {
			t.Errorf("result = %+v", res)
		}
		if len(res.Changes) != 1 || res.Changes[0].Kind != "openrgb_off" {
			t.Errorf("changes = %+v", res.Changes)
		}
		if f.runner.countOffCalls() != 0 {
			t.Errorf("dry-run ran openrgb off")
		}
		if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
			t.Errorf("dry-run wrote marker")
		}
	})

	t.Run("missing package", func(t *testing.T) {
		f := newFixture(t, false)
		eng := engine.New(f.env(false), New())
		results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{DryRun: true})
		if err != nil {
			t.Fatalf("dry-run: %v", err)
		}
		res := results[0]
		if res.Status != "dry_run" || !res.RequiresRoot {
			t.Errorf("result = %+v", res)
		}
		if res.RootCommand != "sudo pacman -S --noconfirm --needed openrgb" {
			t.Errorf("RootCommand = %q", res.RootCommand)
		}
		if f.runner.installed {
			t.Error("dry-run installed package")
		}
		if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
			t.Error("dry-run wrote marker")
		}
	})
}

func TestApplyWritesMarkerAtomicallyIdempotentAndVerify(t *testing.T) {
	f := newFixture(t, true)
	step := New()
	eng := engine.New(f.env(false), step)

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	res := results[0]
	if res.Status != "applied" || res.DryRun || res.RequiresRoot {
		t.Errorf("result = %+v", res)
	}
	if len(res.Applied) != 1 || res.Applied[0].Kind != "openrgb_off" {
		t.Errorf("applied = %+v", res.Applied)
	}
	if res.Verify == nil || !res.Verify.OK {
		t.Errorf("verify = %+v", res.Verify)
	}
	marker := f.markerPath()
	info, err := os.Stat(marker)
	if err != nil {
		t.Fatalf("marker: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("marker mode = %v, want 0600", info.Mode().Perm())
	}
	content, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	wantContent := "0\tASUS TUF GAMING B550M-PLUS WIFI II\n"
	if string(content) != wantContent {
		t.Errorf("marker content = %q, want %q", content, wantContent)
	}
	if f.runner.countOffCalls() != 1 {
		t.Errorf("off calls = %d, want 1", f.runner.countOffCalls())
	}
	// No leftover temp files in state dir.
	entries, err := os.ReadDir(filepath.Dir(marker))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "openrgb-off" {
		t.Errorf("state dir entries = %v, want only openrgb-off", entries)
	}

	plan, err := step.Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || plan.RequiresRoot {
		t.Errorf("plan after apply = %+v, want satisfied", plan)
	}
	results, err = eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if results[0].Status != "satisfied" {
		t.Errorf("second result = %+v", results[0])
	}
	if f.runner.countOffCalls() != 1 {
		t.Errorf("second apply reran off")
	}

	verify, err := step.Verify(context.Background(), f.env(false))
	if err != nil || !verify.OK {
		t.Errorf("Verify = %+v, err=%v", verify, err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	verify, err = step.Verify(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Verify after marker removal: %v", err)
	}
	if verify.OK || !strings.Contains(strings.Join(verify.Problems, "\n"), "not marked off") {
		t.Errorf("verify after marker removal = %+v", verify)
	}
}

func TestMarkerForDifferentDeviceTriggersOff(t *testing.T) {
	f := newFixture(t, true)
	f.writeMarker("0\tOld Board\n")
	step := New()
	plan, err := step.Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StatePending || len(plan.Changes) != 1 || plan.Changes[0].Kind != "openrgb_off" {
		t.Errorf("plan = %+v, want openrgb_off for different device", plan)
	}
	if _, err := step.Apply(context.Background(), f.env(false), plan); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	content, err := os.ReadFile(f.markerPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "0\tASUS TUF GAMING B550M-PLUS WIFI II\n" {
		t.Errorf("marker content = %q", content)
	}
	if f.runner.countOffCalls() != 1 {
		t.Errorf("off calls = %d, want 1", f.runner.countOffCalls())
	}
}

func TestNoDeviceLaptopSatisfiedSkippedAndVerifiesOK(t *testing.T) {
	f := newFixture(t, true)
	f.runner.listOutput = "No devices found\n"
	step := New()
	plan, err := step.Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || plan.RequiresRoot {
		t.Errorf("plan = %+v, want satisfied skip", plan)
	}
	if !strings.Contains(plan.Summary, "no RGB device detected") {
		t.Errorf("summary = %q", plan.Summary)
	}
	eng := engine.New(f.env(false), step)
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if results[0].Status != "satisfied" || results[0].Verify == nil || !results[0].Verify.OK {
		t.Errorf("result = %+v", results[0])
	}
	if f.runner.countOffCalls() != 0 {
		t.Errorf("off called with no device")
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("marker written with no device")
	}
	verify, err := step.Verify(context.Background(), f.env(false))
	if err != nil || !verify.OK || len(verify.Problems) != 0 {
		t.Errorf("Verify = %+v, err=%v", verify, err)
	}
}

func TestApplyOffFailureDoesNotWriteMarker(t *testing.T) {
	f := newFixture(t, true)
	f.runner.offResult = &engine.CmdResult{ExitCode: 1, Stderr: "usb access failed"}
	step := New()
	_, err := step.Apply(context.Background(), f.env(false), engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "usb access failed") {
		t.Fatalf("error = %v, want command failure detail", err)
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("marker written despite openrgb failure: %v", err)
	}
}

func TestInstallFailureDoesNotTurnOffOrWriteMarker(t *testing.T) {
	f := newFixture(t, false)
	f.runner.installResult = &engine.CmdResult{ExitCode: 1, Stderr: "failed retrieving file"}
	step := New()
	_, err := step.Apply(context.Background(), f.env(true), engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "failed retrieving file") {
		t.Fatalf("error = %v", err)
	}
	if f.runner.countOffCalls() != 0 {
		t.Errorf("openrgb off ran after install failure")
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("marker written after install failure")
	}
}

func TestVerifyMissingPackageAndQueryErrors(t *testing.T) {
	f := newFixture(t, false)
	verify, err := New().Verify(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verify.OK || len(verify.Problems) != 1 || !strings.Contains(verify.Problems[0], "package not installed: openrgb") {
		t.Errorf("verify = %+v", verify)
	}
	if len(f.runner.callsFor("openrgb")) != 0 {
		t.Errorf("Verify called openrgb while package missing")
	}

	f.runner.queryErr = errors.New("exec: pacman: not found")
	if _, err := New().Plan(context.Background(), f.env(false)); err == nil || !strings.Contains(err.Error(), "pacman") {
		t.Errorf("Plan error = %v", err)
	}
	if _, err := New().Verify(context.Background(), f.env(false)); err == nil || !strings.Contains(err.Error(), "pacman") {
		t.Errorf("Verify error = %v", err)
	}
}

func TestParseDevicesAndDeviceZeroPreference(t *testing.T) {
	devices := parseDevices("No devices found\n\n1: Other Controller\n0: ASUS TUF GAMING B550M-PLUS WIFI II\n")
	if len(devices) != 2 {
		t.Fatalf("devices = %+v, want 2", devices)
	}
	f := newFixture(t, true)
	f.runner.listOutput = "1: Other Controller\n0: ASUS TUF GAMING B550M-PLUS WIFI II\n"
	plan, err := New().Plan(context.Background(), f.env(false))
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(plan.Changes) != 1 || !strings.Contains(plan.Changes[0].Description, "openrgb -d 0 -m Off") {
		t.Errorf("plan changes = %+v, want device 0", plan.Changes)
	}
}

func TestDetectDevicePrefersAuraAsusOverIDZero(t *testing.T) {
	for output, want := range map[string]string{
		"0: Some Keyboard\n2: ASUS ROG Strix\n":          "openrgb -d 2 -m Off",
		"0: Some DRAM\n3: AURA LED Controller\n":         "openrgb -d 3 -m Off",
		"0: Some Keyboard\n1: Generic Controller\n":      "openrgb -d 0 -m Off",
		"5: Generic Controller\n6: Another Controller\n": "openrgb -d 5 -m Off",
	} {
		f := newFixture(t, true)
		f.runner.listOutput = output
		plan, err := New().Plan(context.Background(), f.env(false))
		if err != nil || len(plan.Changes) != 1 || !strings.Contains(plan.Changes[0].Description, want) {
			t.Errorf("output %q: plan = %+v, %v; want %q", output, plan, err, want)
		}
	}
}

func TestRootApplyInstallNoDeviceSkip(t *testing.T) {
	f := newFixture(t, false)
	f.runner.listOutput = ""
	eng := engine.New(f.env(true), New())
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	res := results[0]
	if res.Status != "applied" || res.Verify == nil || !res.Verify.OK {
		t.Errorf("result = %+v", res)
	}
	if f.runner.countOffCalls() != 0 {
		t.Errorf("off ran with no device")
	}
	if _, err := os.Stat(f.markerPath()); !os.IsNotExist(err) {
		t.Errorf("marker written with no device")
	}
}
