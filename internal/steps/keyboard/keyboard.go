// Package keyboard implements the CIDOO QK61 hardware step: install the udev
// rule granting the logged-in user uaccess to the wired keyboard's VIA/QMK
// raw HID interface, then reload and trigger udev hidraw rules.
package keyboard

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "keyboard"

// RuleRelative is the udev rule path relative to the etc root.
const RuleRelative = "udev/rules.d/60-cidoo-qk61.rules"

// RuleContent is the exact desired udev rule.
const RuleContent = "# CIDOO QK61 wired — VIA/QMK raw HID (usage page 0xFF60)\n" +
	"KERNEL==\"hidraw*\", SUBSYSTEM==\"hidraw\", ATTRS{idVendor}==\"36b0\", ATTRS{idProduct}==\"3035\", TAG+=\"uaccess\"\n"

// Config contains injectable paths for tests/machines.
type Config struct {
	EtcDir  string // default /etc
	SelfExe string // default resolved current executable
}

func (c Config) etcDir() string {
	if c.EtcDir != "" {
		return c.EtcDir
	}
	return "/etc"
}

func (c Config) selfExe() string {
	if c.SelfExe != "" {
		return c.SelfExe
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return exe
	}
	return "/proc/self/exe"
}

func (c Config) rulePath() string {
	return filepath.Join(c.etcDir(), filepath.FromSlash(RuleRelative))
}

func (c Config) rootArgv() []string {
	return []string{c.selfExe(), "apply", "--only", ID, "--yes"}
}

// Step is the CIDOO QK61 keyboard setup step.
type Step struct {
	cfg Config
}

// New returns a keyboard step using production system paths.
func New() *Step { return &Step{} }

// NewWithConfig returns a keyboard step with injectable paths.
func NewWithConfig(cfg Config) *Step { return &Step{cfg: cfg} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "CIDOO QK61 keyboard VIA permissions" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Install the udev rule granting uaccess to the wired CIDOO QK61 keyboard's VIA/QMK raw HID interface (060-cidoo-qk61.rules), then reload rules and trigger hidraw."
}

func normalizeRule(s string) string {
	return strings.TrimRight(s, "\r\n")
}

func readRule(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, fmt.Errorf("read udev rule %s: %w", path, err)
}

func ruleMatches(data []byte) bool {
	return normalizeRule(string(data)) == normalizeRule(RuleContent)
}

func ruleAction(path string) engine.Action {
	return engine.Action{
		Kind:        "udev_rule",
		Target:      path,
		Description: "write the CIDOO QK61 VIA/QMK udev rule (uaccess on hidraw 36b0:3035)",
	}
}

func udevReloadAction() engine.Action {
	return engine.Action{
		Kind:        "udev_reload",
		Target:      "hidraw",
		Description: "run `udevadm control --reload-rules`, `udevadm trigger --action=change --subsystem-match=hidraw`, and `udevadm settle`",
	}
}

// Plan compares the udev rule contents read-only.
func (s *Step) Plan(_ context.Context, env *engine.Env) (engine.Plan, error) {
	path := s.cfg.rulePath()
	data, exists, err := readRule(path)
	if err != nil {
		return engine.Plan{}, err
	}
	if exists && ruleMatches(data) {
		return engine.Plan{
			Status:       engine.StateSatisfied,
			Summary:      "CIDOO QK61 udev rule already present",
			Changes:      []engine.Action{},
			RequiresRoot: false,
		}, nil
	}
	summary := "install CIDOO QK61 udev rule and reload hidraw rules"
	if exists {
		summary = "update CIDOO QK61 udev rule and reload hidraw rules"
	}
	plan := engine.Plan{
		Status:       engine.StatePending,
		Summary:      summary,
		Changes:      []engine.Action{ruleAction(path), udevReloadAction()},
		RequiresRoot: true,
	}
	if !env.IsRoot {
		plan.RootArgv = s.cfg.rootArgv()
	}
	return plan, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".rn-setup-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmpName, path, err)
	}
	cleanup = false
	return nil
}

func detailFrom(res engine.CmdResult) string {
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	if detail == "" {
		detail = fmt.Sprintf("exit status %d", res.ExitCode)
	}
	return detail
}

func runUdevadm(ctx context.Context, env *engine.Env, args ...string) error {
	env.Log("running udevadm %s", strings.Join(args, " "))
	res, err := env.Runner.Run(ctx, "udevadm", args...)
	if err != nil {
		return fmt.Errorf("running udevadm %s: %w", strings.Join(args, " "), err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("udevadm %s exited with status %d: %s", strings.Join(args, " "), res.ExitCode, detailFrom(res))
	}
	return nil
}

// Apply writes the udev rule with a backup when replacing a different file,
// then reloads/triggers/settles udev.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	path := s.cfg.rulePath()
	data, exists, err := readRule(path)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	if exists && ruleMatches(data) {
		return engine.ApplyOutcome{Message: "already satisfied; nothing to do"}, nil
	}
	if !env.IsRoot {
		return engine.ApplyOutcome{}, &engine.RootRequiredError{
			StepID: ID,
			Reason: "root privileges required to write " + path + " and reload udev rules",
			Argv:   append([]string{"sudo"}, s.cfg.rootArgv()...),
		}
	}

	perm := os.FileMode(0o644)
	if exists {
		if info, statErr := os.Stat(path); statErr == nil {
			perm = info.Mode().Perm()
		}
		if err := atomicWriteFile(path+".rn-setup.bak", data, perm); err != nil {
			return engine.ApplyOutcome{}, fmt.Errorf("backup udev rule: %w", err)
		}
	}
	if err := atomicWriteFile(path, []byte(RuleContent), perm); err != nil {
		return engine.ApplyOutcome{}, fmt.Errorf("write udev rule: %w", err)
	}
	env.Log("wrote udev rule %s", path)

	if err := runUdevadm(ctx, env, "control", "--reload-rules"); err != nil {
		return engine.ApplyOutcome{}, err
	}
	if err := runUdevadm(ctx, env, "trigger", "--action=change", "--subsystem-match=hidraw"); err != nil {
		return engine.ApplyOutcome{}, err
	}
	if err := runUdevadm(ctx, env, "settle"); err != nil {
		return engine.ApplyOutcome{}, err
	}

	return engine.ApplyOutcome{
		Applied: []engine.Action{ruleAction(path), udevReloadAction()},
		Message: "installed CIDOO QK61 udev rule and reloaded hidraw rules",
	}, nil
}

// Verify checks the udev rule contents exactly (trailing newline normalized).
func (s *Step) Verify(_ context.Context, env *engine.Env) (engine.VerifyResult, error) {
	path := s.cfg.rulePath()
	data, exists, err := readRule(path)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if !exists {
		return engine.VerifyResult{
			StepID:   ID,
			OK:       false,
			Problems: []string{"missing udev rule: " + path},
		}, nil
	}
	if !ruleMatches(data) {
		return engine.VerifyResult{
			StepID:   ID,
			OK:       false,
			Problems: []string{"udev rule content differs from expected: " + path},
		}, nil
	}
	return engine.VerifyResult{StepID: ID, OK: true}, nil
}
