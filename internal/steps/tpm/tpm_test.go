package tpm

import (
	"context"
	"encoding/json"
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

const testUUID = "00000000-0000-0000-0000-000000000000"

type call struct {
	name string
	args []string
}

type fakeRunner struct {
	mu              sync.Mutex
	calls           []call
	tokenWorks      bool
	metadataMode    string // "none", "ok", "wrongpcrs"
	pcrs            []int
	enrollEffective bool
	enrollResult    *engine.CmdResult
	enrollErr       error
	rebuildResult   *engine.CmdResult
	rebuildErr      error
	luksDumpErr     error
	luksDumpResult  *engine.CmdResult
	openErr         error
	enrollCalls     int
	rebuildCalls    int
}

func metadataJSON(pcrs []int) string {
	parts := make([]string, len(pcrs))
	for i, p := range pcrs {
		parts[i] = fmt.Sprintf("%d", p)
	}
	return fmt.Sprintf(`{"tokens":{"0":{"type":"systemd-tpm2","keyslots":["1"],"tpm2-pcrs":[%s]}}}`, strings.Join(parts, ","))
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{name: name, args: append([]string(nil), args...)})

	switch {
	case name == "cryptsetup" && len(args) >= 1 && args[0] == "luksDump":
		if f.luksDumpErr != nil {
			return engine.CmdResult{}, f.luksDumpErr
		}
		if f.luksDumpResult != nil {
			return *f.luksDumpResult, nil
		}
		pcrs := f.pcrs
		if len(pcrs) == 0 {
			pcrs = []int{7}
		}
		switch f.metadataMode {
		case "none":
			return engine.CmdResult{Stdout: `{"tokens":{}}`, ExitCode: 0}, nil
		case "wrongpcrs":
			return engine.CmdResult{Stdout: metadataJSON(pcrs), ExitCode: 0}, nil
		default:
			return engine.CmdResult{Stdout: metadataJSON(pcrs), ExitCode: 0}, nil
		}

	case name == "cryptsetup" && len(args) >= 1 && args[0] == "open":
		if f.openErr != nil {
			return engine.CmdResult{}, f.openErr
		}
		if f.tokenWorks {
			return engine.CmdResult{ExitCode: 0}, nil
		}
		return engine.CmdResult{Stderr: "No key available with this passphrase.", ExitCode: 1}, nil

	case name == "systemd-cryptenroll":
		f.enrollCalls++
		if f.enrollErr != nil {
			return engine.CmdResult{}, f.enrollErr
		}
		if f.enrollResult != nil {
			return *f.enrollResult, nil
		}
		if f.enrollEffective {
			f.tokenWorks = true
			f.metadataMode = "ok"
			f.pcrs = []int{7}
		}
		return engine.CmdResult{ExitCode: 0}, nil

	case name == "omarchy" && len(args) == 3 && args[0] == "boot" && args[1] == "rebuild":
		f.rebuildCalls++
		if f.rebuildErr != nil {
			return engine.CmdResult{}, f.rebuildErr
		}
		if f.rebuildResult != nil {
			return *f.rebuildResult, nil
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

type fixture struct {
	t      *testing.T
	etc    string
	proc   string
	dev    string
	state  string
	cfg    Config
	runner *fakeRunner
	uuid   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		t:     t,
		etc:   filepath.Join(root, "etc"),
		proc:  filepath.Join(root, "proc"),
		dev:   filepath.Join(root, "dev"),
		state: filepath.Join(root, "var", "lib", "rn-setup"),
		uuid:  testUUID,
		runner: &fakeRunner{
			metadataMode: "none",
			pcrs:         []int{7},
		},
	}
	f.cfg = Config{
		EtcDir:   f.etc,
		ProcDir:  f.proc,
		DevDir:   f.dev,
		StateDir: f.state,
		SelfExe:  "/usr/local/bin/rn-setup",
	}
	f.setRuntimeCmdline("rd.luks.name=" + f.uuid + "=root root=/dev/mapper/root")
	f.setBootID("boot-1")
	return f
}

func (f *fixture) setBootID(id string) {
	f.t.Helper()
	path := filepath.Join(f.proc, "sys", "kernel", "random", "boot_id")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(id+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) setRuntimeCmdline(line string) {
	f.t.Helper()
	path := filepath.Join(f.proc, "cmdline")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(line+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) writeDropIn(content string) {
	f.t.Helper()
	path := f.cfg.dropInPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) writeKernelCmdline(content string) {
	f.t.Helper()
	path := f.cfg.cmdlinePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) writeValidConfigMinimal() {
	f.writeDropIn(DropInHooks + "\n")
	f.writeKernelCmdline("cryptdevice=PARTUUID=a6d906cc:root root=/dev/mapper/root rd.luks.name=" + f.uuid + "=root rd.luks.options=" + f.uuid + "=discard,no-read-workqueue,tpm2-device=auto\n")
}

func (f *fixture) env(root bool) *engine.Env {
	return &engine.Env{
		Home:   f.t.TempDir(),
		Runner: f.runner,
		IsRoot: root,
		// A person at a terminal can answer systemd-cryptenroll.
		Interactive: root,
	}
}

func (f *fixture) statusPath() string { return f.cfg.statusPath() }

func (f *fixture) readStatus() Status {
	f.t.Helper()
	data, err := os.ReadFile(f.statusPath())
	if err != nil {
		f.t.Fatal(err)
	}
	var st Status
	if err := json.Unmarshal(data, &st); err != nil {
		f.t.Fatalf("invalid status JSON: %v\n%s", err, data)
	}
	return st
}

func stepFor(f *fixture) *Step { return NewWithConfig(f.cfg) }

func actionKinds(actions []engine.Action) []string {
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.Kind
	}
	return out
}

func containsKind(actions []engine.Action, kind string) bool {
	for _, a := range actions {
		if a.Kind == kind {
			return true
		}
	}
	return false
}

func TestLaptopProfileSkipsTPM(t *testing.T) {
	f := newFixture(t)
	env := f.env(false)
	env.Profile = "laptop"
	step := stepFor(f)

	plan, err := step.Plan(context.Background(), env)
	if err != nil || plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || !strings.Contains(plan.Summary, "laptop") {
		t.Fatalf("laptop plan = %+v, %v; want satisfied skip", plan, err)
	}
	if _, err := step.Apply(context.Background(), env, engine.Plan{}); err != nil {
		t.Fatalf("laptop apply: %v", err)
	}
	if v, err := step.Verify(context.Background(), env); err != nil || !v.OK {
		t.Fatalf("laptop verify = %+v, %v; want OK", v, err)
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("laptop profile must not run any command: %+v", f.runner.allCalls())
	}
	if _, err := os.Stat(f.cfg.dropInPath()); !os.IsNotExist(err) {
		t.Errorf("laptop profile wrote the drop-in: %v", err)
	}
}

func TestPlanNonRootMissingConfigIsReadOnlyAndRequiresRoot(t *testing.T) {
	f := newFixture(t)
	env := f.env(false)
	step := stepFor(f)

	plan, err := step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StatePending || !plan.RequiresRoot {
		t.Fatalf("plan = %+v, want pending/requires root", plan)
	}
	wantArgv := []string{"/usr/local/bin/rn-setup", "apply", "--only", "tpm", "--yes"}
	if !reflect.DeepEqual(plan.RootArgv, wantArgv) {
		t.Errorf("RootArgv = %v, want %v", plan.RootArgv, wantArgv)
	}
	for _, kind := range []string{"mkinitcpio_dropin", "kernel_cmdline", "boot_rebuild", "tpm2_verify"} {
		if !containsKind(plan.Changes, kind) {
			t.Errorf("changes %v missing kind %s", actionKinds(plan.Changes), kind)
		}
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("non-root Plan must not run external commands: %+v", f.runner.allCalls())
	}
	if _, err := os.Stat(f.cfg.dropInPath()); !os.IsNotExist(err) {
		t.Errorf("Plan created drop-in: %v", err)
	}
	if _, err := os.Stat(f.cfg.cmdlinePath()); !os.IsNotExist(err) {
		t.Errorf("Plan created kernel cmdline: %v", err)
	}
	if _, err := os.Stat(f.statusPath()); !os.IsNotExist(err) {
		t.Errorf("Plan created status stamp: %v", err)
	}
}

func TestRootApplyConfiguresRebuildsEnrollsVerifiesAndStamps(t *testing.T) {
	f := newFixture(t)
	customUUID := "11111111-1111-1111-1111-111111111111"
	f.uuid = customUUID
	f.setRuntimeCmdline("cryptdevice=PARTUUID=abc:root:allow-discards root=/dev/mapper/root rd.luks.name=" + customUUID + "=root")
	originalCmdline := "cryptdevice=PARTUUID=abc:root:allow-discards zswap.enabled=1 root=/dev/mapper/root\n"
	f.writeKernelCmdline(originalCmdline)
	f.runner.enrollEffective = true
	env := f.env(true)
	step := stepFor(f)
	eng := engine.New(env, step)

	plan, err := eng.PlanStep(context.Background(), step)
	if err != nil {
		t.Fatalf("PlanStep: %v", err)
	}
	if plan.Status != engine.StatePending || !plan.RequiresRoot {
		t.Fatalf("plan = %+v", plan)
	}
	for _, kind := range []string{"mkinitcpio_dropin", "kernel_cmdline", "boot_rebuild", "tpm2_refresh", "status_stamp"} {
		if !containsKind(plan.Changes, kind) {
			t.Errorf("plan changes %v missing %s", actionKinds(plan.Changes), kind)
		}
	}

	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	res := results[0]
	if res.Status != "applied" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Applied) != 5 {
		t.Errorf("applied = %v, want 5 actions", actionKinds(res.Applied))
	}
	if res.Verify == nil || !res.Verify.OK {
		t.Errorf("verify = %+v, want OK", res.Verify)
	}
	if !strings.Contains(res.Message, "reboot required") {
		t.Errorf("message = %q, want reboot required", res.Message)
	}

	dropIn, err := os.ReadFile(f.cfg.dropInPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dropIn), DropInHooks) {
		t.Errorf("drop-in missing hooks:\n%s", dropIn)
	}
	cmdline, err := os.ReadFile(f.cfg.cmdlinePath())
	if err != nil {
		t.Fatal(err)
	}
	line := string(cmdline)
	for _, want := range []string{
		"cryptdevice=PARTUUID=abc:root:allow-discards",
		"zswap.enabled=1",
		"root=/dev/mapper/root",
		"rd.luks.name=" + customUUID + "=root",
		"rd.luks.options=" + customUUID + "=discard,no-read-workqueue,tpm2-device=auto",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("kernel cmdline missing %q:\n%s", want, line)
		}
	}
	backup, err := os.ReadFile(f.cfg.cmdlinePath() + ".rn-setup.bak")
	if err != nil {
		t.Fatalf("cmdline backup: %v", err)
	}
	if string(backup) != originalCmdline {
		t.Errorf("backup = %q, want original %q", backup, originalCmdline)
	}
	if _, err := os.Stat(f.cfg.dropInPath() + ".rn-setup.bak"); !os.IsNotExist(err) {
		t.Errorf("unexpected drop-in backup when file did not exist: %v", err)
	}

	device := filepath.Join(f.dev, "disk", "by-uuid", customUUID)
	rebuildCalls := f.runner.callsFor("omarchy")
	if len(rebuildCalls) != 1 || !reflect.DeepEqual(rebuildCalls[0].args, []string{"boot", "rebuild", "linux-omarchy"}) {
		t.Errorf("omarchy rebuild calls = %+v", rebuildCalls)
	}
	enrollCalls := f.runner.callsFor("systemd-cryptenroll")
	wantEnroll := []string{"--wipe-slot=tpm2", "--tpm2-device=auto", "--tpm2-pcrs=7", device}
	if len(enrollCalls) != 1 || !reflect.DeepEqual(enrollCalls[0].args, wantEnroll) {
		t.Errorf("systemd-cryptenroll calls = %+v, want args %v", enrollCalls, wantEnroll)
	}
	for _, c := range f.runner.allCalls() {
		for _, a := range c.args {
			if a == "--unlock" {
				t.Errorf("must never use --unlock: %+v", c)
			}
		}
	}

	st := f.readStatus()
	if !st.Verified || st.BootID != "boot-1" || st.LuksUUID != customUUID || st.TPM2PCRs != DefaultPCRs {
		t.Errorf("status = %+v", st)
	}
	if !st.RebootRequired {
		t.Errorf("status.RebootRequired = false, want true after config rebuild")
	}
	info, err := os.Stat(f.statusPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o044 != 0o044 {
		t.Errorf("status stamp must be world-readable, mode = %v", info.Mode().Perm())
	}
	statusJSON, _ := os.ReadFile(f.statusPath())
	if strings.Contains(strings.ToLower(string(statusJSON)), "passphrase") || strings.Contains(string(statusJSON), customUUID) == false {
		t.Errorf("unexpected status stamp contents: %s", statusJSON)
	}

	// Non-root plan/verify trust the current-boot stamp without running commands.
	beforeCalls := len(f.runner.allCalls())
	nonRoot := f.env(false)
	plan, err = step.Plan(context.Background(), nonRoot)
	if err != nil {
		t.Fatalf("non-root Plan after apply: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 || plan.RequiresRoot {
		t.Errorf("non-root plan after apply = %+v, want satisfied", plan)
	}
	verify, err := step.Verify(context.Background(), nonRoot)
	if err != nil || !verify.OK {
		t.Errorf("non-root Verify after apply = %+v, err=%v", verify, err)
	}
	if len(f.runner.allCalls()) != beforeCalls {
		t.Errorf("non-root plan/verify must not run external commands")
	}

	// Second root apply is idempotent.
	results, err = eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	if results[0].Status != "satisfied" || len(results[0].Changes) != 0 {
		t.Errorf("second apply result = %+v", results[0])
	}
	if len(f.runner.callsFor("omarchy")) != 1 || len(f.runner.callsFor("systemd-cryptenroll")) != 1 {
		t.Errorf("second apply must not rebuild or re-enroll")
	}
}

func TestRootExistingConfigWorkingTokenOnlyWritesStamp(t *testing.T) {
	f := newFixture(t)
	f.writeValidConfigMinimal()
	f.runner.metadataMode = "ok"
	f.runner.tokenWorks = true
	env := f.env(true)
	step := stepFor(f)

	plan, err := step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.Status != engine.StatePending || !plan.RequiresRoot {
		t.Fatalf("plan = %+v, want pending root stamp write", plan)
	}
	if got := actionKinds(plan.Changes); !reflect.DeepEqual(got, []string{"status_stamp"}) {
		t.Errorf("plan changes = %v, want only status_stamp", got)
	}

	outcome, err := step.Apply(context.Background(), env, plan)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(outcome.Applied) != 1 || outcome.Applied[0].Kind != "status_stamp" {
		t.Errorf("applied = %+v, want status_stamp", outcome.Applied)
	}
	if len(f.runner.callsFor("omarchy")) != 0 || len(f.runner.callsFor("systemd-cryptenroll")) != 0 {
		t.Errorf("must not rebuild or enroll when config/token already valid")
	}
	if _, err := os.Stat(f.cfg.dropInPath() + ".rn-setup.bak"); !os.IsNotExist(err) {
		t.Errorf("valid config must not be backed up/rewritten: %v", err)
	}
	st := f.readStatus()
	if !st.Verified || st.BootID != "boot-1" || st.LuksUUID != testUUID || st.RebootRequired {
		t.Errorf("status = %+v", st)
	}
	verify, err := step.Verify(context.Background(), f.env(false))
	if err != nil || !verify.OK {
		t.Errorf("non-root verify = %+v, err=%v", verify, err)
	}
	plan, err = step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("second Plan: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 {
		t.Errorf("plan after stamp = %+v, want satisfied", plan)
	}
}

func TestStaleBootReportsRootRequiredAndRefresh(t *testing.T) {
	f := newFixture(t)
	f.writeValidConfigMinimal()
	f.runner.metadataMode = "ok"
	f.runner.tokenWorks = true
	step := stepFor(f)
	engRoot := engine.New(f.env(true), step)
	if _, err := engRoot.Apply(context.Background(), engRoot.Steps(), engine.ApplyOptions{}); err != nil {
		t.Fatalf("initial root apply: %v", err)
	}

	// Simulate a reboot with a now-stale token. Desktop decision: the
	// stamp is a one-time verification record, not per-boot — non-root
	// Plan/Verify accept the previous boot's stamp (matching UUID/PCRs)
	// and only a root run re-tests the live token.
	f.setBootID("boot-2")
	f.runner.tokenWorks = false
	beforeCalls := len(f.runner.allCalls())

	nonRoot := f.env(false)
	plan, err := step.Plan(context.Background(), nonRoot)
	if err != nil {
		t.Fatalf("non-root Plan after reboot: %v", err)
	}
	if plan.Status != engine.StateSatisfied || len(plan.Changes) != 0 {
		t.Fatalf("plan after reboot = %+v, want satisfied (stamp accepted across boots)", plan)
	}
	verify, err := step.Verify(context.Background(), nonRoot)
	if err != nil {
		t.Fatalf("non-root Verify: %v", err)
	}
	if !verify.OK {
		t.Errorf("verify = %+v, want OK (stamp accepted across boots)", verify)
	}
	if len(f.runner.allCalls()) != beforeCalls {
		t.Errorf("non-root plan/verify must not run external commands")
	}

	// Root plan detects the stale token live and refreshes it; the
	// still-valid stamp needs no rewrite action in the plan.
	rootEnv := f.env(true)
	plan, err = step.Plan(context.Background(), rootEnv)
	if err != nil {
		t.Fatalf("root Plan: %v", err)
	}
	if !containsKind(plan.Changes, "tpm2_refresh") || containsKind(plan.Changes, "status_stamp") {
		t.Errorf("root plan changes = %v, want tpm2_refresh only", actionKinds(plan.Changes))
	}
	if containsKind(plan.Changes, "boot_rebuild") || containsKind(plan.Changes, "mkinitcpio_dropin") {
		t.Errorf("root plan should not rewrite config: %v", actionKinds(plan.Changes))
	}
	f.runner.enrollEffective = true
	engRoot = engine.New(rootEnv, step)
	results, err := engRoot.Apply(context.Background(), engRoot.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("root refresh Apply: %v", err)
	}
	if results[0].Status != "applied" || results[0].Verify == nil || !results[0].Verify.OK {
		t.Errorf("root refresh result = %+v", results[0])
	}
	if len(f.runner.callsFor("systemd-cryptenroll")) != 1 {
		t.Errorf("expected one systemd-cryptenroll call")
	}
	st := f.readStatus()
	if st.BootID != "boot-2" || !st.Verified || st.RebootRequired {
		t.Errorf("refreshed status = %+v", st)
	}
	verify, err = step.Verify(context.Background(), f.env(false))
	if err != nil || !verify.OK {
		t.Errorf("non-root Verify after refresh = %+v, err=%v", verify, err)
	}
}

func TestConfigChangeWithoutTokenRefreshRebuildsAndKeepsToken(t *testing.T) {
	f := newFixture(t)
	f.writeValidConfigMinimal()
	f.runner.metadataMode = "ok"
	f.runner.tokenWorks = true
	step := stepFor(f)
	rootEnv := f.env(true)
	eng := engine.New(rootEnv, step)
	if _, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{}); err != nil {
		t.Fatalf("initial apply: %v", err)
	}

	// Remove the TPM2 options from /etc/kernel/cmdline only.
	f.writeKernelCmdline("cryptdevice=PARTUUID=abc:root root=/dev/mapper/root rd.luks.name=" + f.uuid + "=root\n")
	plan, err := step.Plan(context.Background(), rootEnv)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if !containsKind(plan.Changes, "kernel_cmdline") || !containsKind(plan.Changes, "boot_rebuild") {
		t.Errorf("changes = %v, want kernel_cmdline + boot_rebuild", actionKinds(plan.Changes))
	}
	if containsKind(plan.Changes, "tpm2_refresh") {
		t.Errorf("working token must not be refreshed: %v", actionKinds(plan.Changes))
	}
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply config fix: %v", err)
	}
	if !strings.Contains(results[0].Message, "reboot required") {
		t.Errorf("message = %q, want reboot required", results[0].Message)
	}
	if len(f.runner.callsFor("omarchy")) != 1 {
		t.Errorf("omarchy rebuild calls = %d, want 1 (initial apply had valid config)", len(f.runner.callsFor("omarchy")))
	}
	if len(f.runner.callsFor("systemd-cryptenroll")) != 0 {
		t.Errorf("must not enroll when token still works")
	}
	if _, err := os.Stat(f.cfg.cmdlinePath() + ".rn-setup.bak"); err != nil {
		t.Errorf("changed cmdline must be backed up: %v", err)
	}
	st := f.readStatus()
	if !st.RebootRequired {
		t.Errorf("status reboot_required = false, want true")
	}
}

func TestWrongPCRBindingAndStaleTokenRefresh(t *testing.T) {
	f := newFixture(t)
	f.writeValidConfigMinimal()
	f.runner.metadataMode = "wrongpcrs"
	f.runner.pcrs = []int{7, 12}
	f.runner.tokenWorks = true
	step := stepFor(f)
	env := f.env(true)

	verify, err := step.Verify(context.Background(), env)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verify.OK || !strings.Contains(strings.Join(verify.Problems, " "), "PCR") {
		t.Errorf("verify = %+v, want PCR problem", verify)
	}
	plan, err := step.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if !containsKind(plan.Changes, "tpm2_refresh") {
		t.Errorf("changes = %v, want tpm2_refresh", actionKinds(plan.Changes))
	}
	f.runner.enrollEffective = true
	eng := engine.New(env, step)
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if results[0].Verify == nil || !results[0].Verify.OK {
		t.Errorf("verify after refresh = %+v", results[0].Verify)
	}
	if !f.readStatus().Verified {
		t.Errorf("status not verified after refresh")
	}
}

func TestFailedRefreshDoesNotWriteStatusStamp(t *testing.T) {
	f := newFixture(t)
	f.writeValidConfigMinimal()
	f.runner.metadataMode = "ok"
	f.runner.tokenWorks = false
	f.runner.enrollEffective = false
	step := stepFor(f)
	env := f.env(true)

	_, err := step.Apply(context.Background(), env, engine.Plan{})
	if err == nil || !strings.Contains(err.Error(), "still not usable after refresh") {
		t.Fatalf("Apply error = %v, want still-not-usable", err)
	}
	if _, statErr := os.Stat(f.statusPath()); !os.IsNotExist(statErr) {
		t.Errorf("status stamp must only be written after token verification succeeds: %v", statErr)
	}
}

func TestApplyCommandFailureAndErrors(t *testing.T) {
	t.Run("rebuild failure aborts before enroll and stays pending", func(t *testing.T) {
		f := newFixture(t)
		f.runner.enrollEffective = true
		f.runner.rebuildResult = &engine.CmdResult{ExitCode: 1, Stderr: "bootctl failed"}
		step := stepFor(f)
		_, err := step.Apply(context.Background(), f.env(true), engine.Plan{})
		if err == nil || !strings.Contains(err.Error(), "bootctl failed") {
			t.Fatalf("error = %v", err)
		}
		if len(f.runner.callsFor("systemd-cryptenroll")) != 0 {
			t.Errorf("must not enroll when rebuild failed")
		}
		// The pending flag is persisted before the rebuild, so the next run
		// retries it even though the boot files now match.
		st := f.readStatus()
		if !st.RebuildPending || st.Verified {
			t.Errorf("status = %+v, want rebuild_pending and not verified", st)
		}
		plan, err := step.Plan(context.Background(), f.env(false))
		if err != nil || plan.Status != engine.StatePending || !containsKind(plan.Changes, "boot_rebuild") {
			t.Errorf("non-root plan after failed rebuild = %+v, %v; want boot_rebuild pending", plan, err)
		}
		if v, _ := step.Verify(context.Background(), f.env(false)); v.OK || !strings.Contains(strings.Join(v.Problems, " "), "rebuild pending") {
			t.Errorf("verify after failed rebuild = %+v, want rebuild pending problem", v)
		}

		// Retry: rebuild succeeds now, the flag clears and the token enrolls.
		f.runner.rebuildResult = nil
		if _, err := step.Apply(context.Background(), f.env(true), engine.Plan{}); err != nil {
			t.Fatalf("retry apply: %v", err)
		}
		if f.runner.rebuildCalls != 2 {
			t.Errorf("rebuild calls = %d, want 2 (failed attempt + retry)", f.runner.rebuildCalls)
		}
		st = f.readStatus()
		if st.RebuildPending || !st.Verified || !st.RebootRequired {
			t.Errorf("status after retry = %+v, want verified, reboot required, no pending rebuild", st)
		}
		if plan, _ := step.Plan(context.Background(), f.env(false)); plan.Status != engine.StateSatisfied {
			t.Errorf("plan after retry = %+v, want satisfied", plan)
		}
	})

	t.Run("cryptsetup start error", func(t *testing.T) {
		f := newFixture(t)
		f.writeValidConfigMinimal()
		f.runner.metadataMode = "ok"
		f.runner.luksDumpErr = errors.New("exec: cryptsetup: not found")
		if _, err := stepFor(f).Plan(context.Background(), f.env(true)); err == nil || !strings.Contains(err.Error(), "cryptsetup") {
			t.Fatalf("Plan error = %v, want cryptsetup error", err)
		}
	})

	t.Run("cryptenroll nonzero", func(t *testing.T) {
		f := newFixture(t)
		f.writeValidConfigMinimal()
		f.runner.metadataMode = "ok"
		f.runner.tokenWorks = false
		f.runner.enrollResult = &engine.CmdResult{ExitCode: 1, Stderr: "wrong passphrase"}
		_, err := stepFor(f).Apply(context.Background(), f.env(true), engine.Plan{})
		if err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestNonRootApplyReturnsRootRequiredNoTouch(t *testing.T) {
	f := newFixture(t)
	step := stepFor(f)
	_, err := step.Apply(context.Background(), f.env(false), engine.Plan{})
	if err == nil {
		t.Fatal("expected RootRequiredError")
	}
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) {
		t.Fatalf("error = %T, want *RootRequiredError", err)
	}
	want := []string{"sudo", "/usr/local/bin/rn-setup", "apply", "--only", "tpm", "--yes"}
	if !reflect.DeepEqual(rootErr.Argv, want) {
		t.Errorf("Argv = %v, want %v", rootErr.Argv, want)
	}
	if rootErr.Command() != "sudo /usr/local/bin/rn-setup apply --only tpm --yes" {
		t.Errorf("Command() = %q", rootErr.Command())
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("non-root Apply ran commands: %+v", f.runner.allCalls())
	}
	if _, err := os.Stat(f.statusPath()); !os.IsNotExist(err) {
		t.Errorf("non-root Apply wrote status")
	}
	if _, err := os.Stat(f.cfg.dropInPath()); !os.IsNotExist(err) {
		t.Errorf("non-root Apply wrote drop-in")
	}
}

func TestEngineRootFlowNoLoop(t *testing.T) {
	f := newFixture(t)
	f.writeValidConfigMinimal()
	f.runner.metadataMode = "ok"
	f.runner.tokenWorks = true
	step := stepFor(f)

	nonRootEng := engine.New(f.env(false), step)
	_, err := nonRootEng.Apply(context.Background(), nonRootEng.Steps(), engine.ApplyOptions{})
	var rootErr *engine.RootRequiredError
	if !errors.As(err, &rootErr) {
		t.Fatalf("error = %v, want RootRequiredError", err)
	}
	if rootErr.Command() != "sudo /usr/local/bin/rn-setup apply --only tpm --yes" {
		t.Errorf("root command = %q", rootErr.Command())
	}

	// Simulate the root re-exec command completing.
	rootEng := engine.New(f.env(true), step)
	rootResults, err := rootEng.Apply(context.Background(), rootEng.Steps(), engine.ApplyOptions{})
	if err != nil || rootResults[0].Status != "applied" || !rootResults[0].Verify.OK {
		t.Fatalf("root apply = %+v, err=%v", rootResults, err)
	}

	// TUI re-runs the step as the normal user: must be satisfied, no root loop.
	nonRootEng = engine.New(f.env(false), step)
	results, err := nonRootEng.Apply(context.Background(), nonRootEng.Steps(), engine.ApplyOptions{})
	if err != nil {
		t.Fatalf("non-root re-run: %v", err)
	}
	if results[0].Status != "satisfied" || results[0].Verify == nil || !results[0].Verify.OK {
		t.Errorf("non-root re-run = %+v", results[0])
	}
}

func TestDryRunNonRootReadOnly(t *testing.T) {
	f := newFixture(t)
	eng := engine.New(f.env(false), stepFor(f))
	results, err := eng.Apply(context.Background(), eng.Steps(), engine.ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	res := results[0]
	if res.Status != "dry_run" || !res.RequiresRoot {
		t.Errorf("result = %+v", res)
	}
	if res.RootCommand != "sudo /usr/local/bin/rn-setup apply --only tpm --yes" {
		t.Errorf("RootCommand = %q", res.RootCommand)
	}
	if len(f.runner.allCalls()) != 0 {
		t.Errorf("dry-run ran commands")
	}
	if _, err := os.Stat(f.statusPath()); !os.IsNotExist(err) {
		t.Errorf("dry-run wrote status")
	}
	if _, err := os.Stat(f.cfg.dropInPath()); !os.IsNotExist(err) {
		t.Errorf("dry-run wrote drop-in")
	}
}

// addDisk creates a partition node with its by-uuid and by-partuuid links.
func (f *fixture) addDisk(node, uuid, partuuid string) {
	f.t.Helper()
	for _, dir := range []string{"by-uuid", "by-partuuid"} {
		if err := os.MkdirAll(filepath.Join(f.dev, "disk", dir), 0o755); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.dev, node), nil, 0o644); err != nil {
		f.t.Fatal(err)
	}
	for _, link := range []string{"by-uuid/" + uuid, "by-partuuid/" + partuuid} {
		if err := os.Symlink("../../"+node, filepath.Join(f.dev, "disk", link)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestRootUUID(t *testing.T) {
	f := newFixture(t)
	f.addDisk("sda1", "boot-uuid", "part-boot")
	f.addDisk("sda2", "luks-new-machine", "part-root")
	cases := []struct{ name, cmdline, want, wantErr string }{
		{"rd.luks.name", "quiet rd.luks.name=abc=root root=/dev/mapper/root", "abc", ""},
		{"other volume", "rd.luks.name=data=home cryptdevice=UUID=dead:root", "dead", ""},
		{"rd.luks.uuid", "rd.luks.uuid=luks-abc", "abc", ""},
		{"fresh Omarchy", "cryptdevice=PARTUUID=part-root:root:allow-discards,no-read-workqueue root=/dev/mapper/root", "luks-new-machine", ""},
		{"device path", "cryptdevice=/dev/sda2:root", "luks-new-machine", ""},
		{"rd.luks.name wins", "cryptdevice=PARTUUID=missing:root rd.luks.name=abc=root", "abc", ""},
		{"unknown partition", "cryptdevice=PARTUUID=missing:root", "", "find the LUKS UUID"},
		{"not encrypted", "root=/dev/sda2 rw", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.cfg.rootUUID([]byte(tc.cmdline))
			if got != tc.want || (err != nil) != (tc.wantErr != "") {
				t.Fatalf("rootUUID = %q, %v; want %q, error %q", got, err, tc.want, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// Another machine must never get this desktop's disk in its boot config.
func TestFreshMachineUsesItsOwnDisk(t *testing.T) {
	f := newFixture(t)
	f.addDisk("sda2", "luks-new-machine", "part-root")
	line := "cryptdevice=PARTUUID=part-root:root root=/dev/mapper/root"
	f.setRuntimeCmdline(line)
	f.writeKernelCmdline(line + "\n")
	f.runner.enrollEffective = true
	if _, err := stepFor(f).Apply(context.Background(), f.env(true), engine.Plan{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.cfg.cmdlinePath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "rd.luks.name=luks-new-machine=root") || strings.Contains(string(data), testUUID) {
		t.Fatalf("cmdline = %s", data)
	}
}

func TestUnidentifiedOrUnencryptedDiskIsLeftAlone(t *testing.T) {
	for _, tc := range []struct {
		cmdline string
		wantErr bool
	}{{"cryptdevice=PARTUUID=missing:root", true}, {"root=/dev/sda2 rw", false}} {
		f := newFixture(t)
		f.setRuntimeCmdline(tc.cmdline)
		step, env := stepFor(f), f.env(true)
		plan, err := step.Plan(context.Background(), env)
		if (err != nil) != tc.wantErr || len(plan.Changes) != 0 {
			t.Fatalf("%s: plan = %+v, %v", tc.cmdline, plan, err)
		}
		if _, err := step.Apply(context.Background(), env, plan); (err != nil) != tc.wantErr {
			t.Fatalf("%s: apply = %v", tc.cmdline, err)
		}
		if v, err := step.Verify(context.Background(), env); (err != nil) != tc.wantErr || v.OK == tc.wantErr {
			t.Fatalf("%s: verify = %+v, %v", tc.cmdline, v, err)
		}
		if _, err := os.Stat(f.etc); !os.IsNotExist(err) || len(f.runner.allCalls()) != 0 {
			t.Fatalf("%s: something was touched: %v", tc.cmdline, f.runner.allCalls())
		}
	}
}

func TestPassphraseNeedsATerminalBeforeAnyChange(t *testing.T) {
	f := newFixture(t)
	env := f.env(true)
	env.Interactive = false
	_, err := stepFor(f).Apply(context.Background(), env, engine.Plan{})
	var manual *engine.ManualRequiredError
	if !errors.As(err, &manual) || manual.Command() != "sudo /usr/local/bin/rn-setup apply --only tpm --yes" {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(f.etc); !os.IsNotExist(err) || f.runner.enrollCalls+f.runner.rebuildCalls != 0 {
		t.Fatal("changed something before asking for a terminal")
	}
}

func TestParseTPMTokenPCRs(t *testing.T) {
	md := `{"tokens":{"0":{"type":"systemd-tpm2","keyslots":["1"],"tpm2-pcrs":[7]}}}`
	pcrs, found, err := parseTPMTokenPCRs(md, DefaultPCRs)
	if err != nil || !found || !reflect.DeepEqual(pcrs, []int{7}) {
		t.Fatalf("parse = pcrs=%v found=%v err=%v", pcrs, found, err)
	}
	_, found, err = parseTPMTokenPCRs(`{"tokens":{"0":{"type":"systemd-fido2"}}}`, DefaultPCRs)
	if err != nil || found {
		t.Fatalf("fido token: found=%v err=%v", found, err)
	}
	if _, _, err := parseTPMTokenPCRs("not json", DefaultPCRs); err == nil {
		t.Error("expected parse error")
	}
}
