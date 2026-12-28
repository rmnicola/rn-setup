// Package hardware installs the device files kept in the Dotfiles checkout:
// udev rules, the Bluetooth dongle firmware and the keyd remap, plus the keyd
// package and service.
package hardware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps/links"
)

const (
	// ID is the stable step identifier used with --only.
	ID = "hardware"
	// KeydPackage is the key remapping daemon.
	KeydPackage = "keyd"

	keydService = "keyd.service"
)

type kind int

const (
	udevRule kind = iota
	firmware
	keydConfig
)

type file struct {
	source string // relative to <dotfiles>/config
	target string // relative to the system root
	kind   kind
}

// onboardBluetoothRuleSource is the desktop-only rule that disables the
// onboard Bluetooth adapter in favour of the USB dongle; the laptop
// profile uses its onboard adapter, so the rule is skipped there.
const onboardBluetoothRuleSource = "udev/60-disable-onboard-bluetooth.rules"

// files are what the step installs. The CIDOO keyboard rule belongs to the
// keyboard step.
var files = []file{
	{"udev/60-atk-mouse.rules", "etc/udev/rules.d/60-atk-mouse.rules", udevRule},
	{onboardBluetoothRuleSource, "etc/udev/rules.d/60-disable-onboard-bluetooth.rules", udevRule},
	{"udev/60-flydigi-vader4-wakeup.rules", "etc/udev/rules.d/60-flydigi-vader4-wakeup.rules", udevRule},
	{"udev/62-shure-mv7plus.rules", "etc/udev/rules.d/62-shure-mv7plus.rules", udevRule},
	{"hardware/firmware/rtl8761bu_fw.bin", "usr/lib/firmware/updates/rtl_bt/rtl8761bu_fw.bin", firmware},
	{"keyd/default.conf", "etc/keyd/default.conf", keydConfig},
}

// Config contains injectable paths for tests.
type Config struct {
	Root    string // default /
	SelfExe string // default resolved current executable
}

// Step is the device files step.
type Step struct{ cfg Config }

// New returns a hardware step using production system paths.
func New() *Step { return &Step{} }

// NewWithConfig returns a hardware step with injectable paths.
func NewWithConfig(cfg Config) *Step { return &Step{cfg: cfg} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Devices: udev rules, Bluetooth firmware and keyd" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Install the udev rules, the RTL8761BU Bluetooth firmware and the keyd remap from the Dotfiles checkout, and enable keyd. On the laptop profile (" + engine.ProfileEnvVar + "=laptop) the rule disabling the onboard Bluetooth is skipped."
}

func (s *Step) targetPath(f file) string {
	root := s.cfg.Root
	if root == "" {
		root = "/"
	}
	return filepath.Join(root, filepath.FromSlash(f.target))
}

// rootArgv names the checkout, because $HOME is root's under sudo, and
// carries the machine profile across sudo (which strips the environment),
// so the root run skips the same desktop-only files.
func (s *Step) rootArgv(env *engine.Env, dotfiles string) []string {
	exe := s.cfg.SelfExe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil || exe == "" {
			exe = "rn-setup"
		}
	}
	argv := []string{"env", links.DotfilesEnv + "=" + dotfiles}
	if env != nil && env.Profile != "" {
		argv = append(argv, engine.ProfileEnvVar+"="+env.Profile)
	}
	return append(argv, exe, "apply", "--only", ID, "--yes")
}

type pendingFile struct {
	file
	path string
	data []byte
	old  []byte // nil when the target does not exist
}

type state struct {
	dotfiles    string
	files       []pendingFile
	keydMissing bool
	keydStopped bool // not enabled or not running
}

func (st state) satisfied() bool {
	return len(st.files) == 0 && !st.keydMissing && !st.keydStopped
}

func (st state) has(k kind) bool {
	for _, f := range st.files {
		if f.kind == k {
			return true
		}
	}
	return false
}

func (st state) startsKeyd() bool {
	return st.keydMissing || st.keydStopped || st.has(keydConfig)
}

func (s *Step) inspect(ctx context.Context, env *engine.Env) (state, error) {
	dotfiles, err := links.DotfilesDir(env)
	if err != nil {
		return state{}, err
	}
	st := state{dotfiles: dotfiles}
	for _, f := range files {
		if env.LaptopProfile() && f.source == onboardBluetoothRuleSource {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dotfiles, "config", filepath.FromSlash(f.source)))
		if err != nil {
			return state{}, fmt.Errorf("read device file: %w", err)
		}
		p := pendingFile{file: f, path: s.targetPath(f), data: data}
		current, err := os.ReadFile(p.path)
		switch {
		case err == nil && bytes.Equal(current, data):
			continue
		case err == nil:
			p.old = current
		case !errors.Is(err, fs.ErrNotExist):
			return state{}, fmt.Errorf("read %s: %w", p.path, err)
		}
		st.files = append(st.files, p)
	}

	res, err := env.Runner.Run(ctx, "pacman", "-Q", KeydPackage)
	if err != nil {
		return state{}, fmt.Errorf("checking package %s with pacman: %w", KeydPackage, err)
	}
	st.keydMissing = res.ExitCode != 0
	if !st.keydMissing {
		for _, query := range []string{"is-enabled", "is-active"} {
			res, err := env.Runner.Run(ctx, "systemctl", query, "--quiet", keydService)
			if err != nil {
				return state{}, fmt.Errorf("checking %s: %w", keydService, err)
			}
			if res.ExitCode != 0 {
				st.keydStopped = true
			}
		}
	}
	return st, nil
}

func (st state) actions() []engine.Action {
	actions := make([]engine.Action, 0, len(st.files)+3)
	if st.keydMissing {
		actions = append(actions, engine.Action{Kind: "package_install", Target: KeydPackage, Description: "install package " + KeydPackage})
	}
	for _, f := range st.files {
		actions = append(actions, engine.Action{Kind: "file_install", Target: f.path, Description: "install " + f.path + " from Dotfiles"})
	}
	if st.has(udevRule) {
		actions = append(actions, engine.Action{Kind: "udev_reload", Target: "usb, hidraw", Description: "reload the udev rules and trigger usb and hidraw devices"})
	}
	if st.startsKeyd() {
		actions = append(actions, engine.Action{Kind: "service_enable", Target: keydService, Description: "enable and restart " + keydService})
	}
	return actions
}

// Plan compares the files and the keyd service without changing anything.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	st, err := s.inspect(ctx, env)
	if err != nil {
		return engine.Plan{}, err
	}
	if st.satisfied() {
		return engine.Plan{Status: engine.StateSatisfied, Summary: "device files and keyd up to date", Changes: []engine.Action{}}, nil
	}
	changes := st.actions()
	return engine.Plan{
		Status:       engine.StatePending,
		Summary:      fmt.Sprintf("apply %d device change(s)", len(changes)),
		Changes:      changes,
		RequiresRoot: true,
		RootArgv:     s.rootArgv(env, st.dotfiles),
	}, nil
}

func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".rn-setup-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func run(ctx context.Context, env *engine.Env, argv ...string) error {
	command := engine.ShellJoin(argv)
	env.Log("running %s", command)
	res, err := env.Runner.Run(ctx, argv[0], argv[1:]...)
	if err != nil {
		return fmt.Errorf("running %s: %w", command, err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%s exited with status %d: %s", command, res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// Apply installs what differs, keeping a replaced file as <file>.rn-setup.bak.
// The new firmware is loaded when the dongle is next plugged in, or on reboot.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	st, err := s.inspect(ctx, env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	if st.satisfied() {
		return engine.ApplyOutcome{Message: "already satisfied; nothing to do"}, nil
	}
	if !env.IsRoot {
		return engine.ApplyOutcome{}, &engine.RootRequiredError{
			StepID: ID,
			Reason: "root privileges required to install device files and enable keyd",
			Argv:   append([]string{"sudo"}, s.rootArgv(env, st.dotfiles)...),
		}
	}

	if st.keydMissing {
		if err := run(ctx, env, "pacman", "-S", "--noconfirm", "--needed", "--", KeydPackage); err != nil {
			return engine.ApplyOutcome{}, err
		}
	}
	for _, f := range st.files {
		if f.old != nil {
			if err := writeFile(f.path+".rn-setup.bak", f.old); err != nil {
				return engine.ApplyOutcome{}, fmt.Errorf("back up %s: %w", f.path, err)
			}
		}
		if err := writeFile(f.path, f.data); err != nil {
			return engine.ApplyOutcome{}, fmt.Errorf("install %s: %w", f.path, err)
		}
		env.Log("installed %s", f.path)
	}
	if st.has(udevRule) {
		for _, argv := range [][]string{
			{"udevadm", "control", "--reload-rules"},
			{"udevadm", "trigger", "--action=change", "--subsystem-match=usb", "--subsystem-match=hidraw"},
			{"udevadm", "settle"},
		} {
			if err := run(ctx, env, argv...); err != nil {
				return engine.ApplyOutcome{}, err
			}
		}
	}
	if st.startsKeyd() {
		for _, verb := range []string{"enable", "restart"} {
			if err := run(ctx, env, "systemctl", verb, keydService); err != nil {
				return engine.ApplyOutcome{}, err
			}
		}
	}
	message := "device files installed"
	if st.has(firmware) {
		message += "; reboot to load the Bluetooth firmware"
	}
	return engine.ApplyOutcome{Applied: st.actions(), Message: message}, nil
}

// Verify checks the files and the keyd service.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	st, err := s.inspect(ctx, env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	var problems []string
	if st.keydMissing {
		problems = append(problems, "package "+KeydPackage+" is not installed")
	}
	if st.keydStopped {
		problems = append(problems, keydService+" is not enabled and running")
	}
	for _, f := range st.files {
		problems = append(problems, f.path+" is missing or differs from Dotfiles")
	}
	return engine.VerifyResult{StepID: ID, OK: len(problems) == 0, Problems: problems}, nil
}
