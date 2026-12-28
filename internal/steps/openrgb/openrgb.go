// Package openrgb implements the motherboard RGB step: ensure the openrgb
// package is installed (root) and turn off the detected Aura/OpenRGB device
// once per board, recording a per-user state marker so the step is idempotent.
package openrgb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "openrgb"

const (
	// Package is the Arch package installed from extra.
	Package = "openrgb"
	// MarkerRelative is the per-user state marker file, relative to $HOME.
	MarkerRelative = ".local/state/rn-setup/openrgb-off"
)

// Device is one controller parsed from `openrgb --list-devices`.
type Device struct {
	ID   int
	Name string
}

// Step is the OpenRGB hardware step.
type Step struct{}

// New returns an OpenRGB step.
func New() *Step { return &Step{} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Turn off motherboard RGB (OpenRGB)" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Ensure the openrgb package is installed and turn off the detected motherboard Aura/OpenRGB LED controller with `openrgb -d 0 -m Off`; machines without a detected device (e.g. laptops) are skipped."
}

func installArgv() []string {
	return []string{"pacman", "-S", "--noconfirm", "--needed", Package}
}

func packageInstalled(ctx context.Context, env *engine.Env) (bool, error) {
	res, err := env.Runner.Run(ctx, "pacman", "-Q", Package)
	if err != nil {
		return false, fmt.Errorf("checking package %s with pacman: %w", Package, err)
	}
	return res.ExitCode == 0, nil
}

var deviceLine = regexp.MustCompile(`^\s*(\d+):\s*(.+?)\s*$`)

func parseDevices(output string) []Device {
	devices := make([]Device, 0)
	for _, line := range strings.Split(output, "\n") {
		m := deviceLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		id, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		name := strings.TrimSpace(m[2])
		if name == "" {
			continue
		}
		devices = append(devices, Device{ID: id, Name: name})
	}
	return devices
}

func detectDevice(ctx context.Context, env *engine.Env) (*Device, error) {
	res, err := env.Runner.Run(ctx, "openrgb", "--list-devices")
	if err != nil {
		return nil, fmt.Errorf("running openrgb --list-devices: %w", err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		if detail == "" {
			detail = fmt.Sprintf("exit status %d", res.ExitCode)
		}
		return nil, fmt.Errorf("openrgb --list-devices exited with status %d: %s", res.ExitCode, detail)
	}
	devices := parseDevices(res.Stdout)
	if len(devices) == 0 {
		return nil, nil
	}
	// Prefer the motherboard Aura/ASUS controller the step exists for; any
	// other device at id 0 (keyboard, DRAM, ...) must not be turned off by
	// mistake. Fall back to id 0, then to the first device.
	for i := range devices {
		name := strings.ToLower(devices[i].Name)
		if strings.Contains(name, "aura") || strings.Contains(name, "asus") {
			return &devices[i], nil
		}
	}
	for i := range devices {
		if devices[i].ID == 0 {
			return &devices[i], nil
		}
	}
	return &devices[0], nil
}

func markerPath(env *engine.Env) string {
	return filepath.Join(env.Home, filepath.FromSlash(MarkerRelative))
}

func markerContent(dev *Device) string {
	return fmt.Sprintf("%d\t%s\n", dev.ID, dev.Name)
}

func markerMatches(path string, dev *Device) (bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return strings.TrimSpace(string(data)) == fmt.Sprintf("%d\t%s", dev.ID, dev.Name), nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("read OpenRGB state marker %s: %w", path, err)
}

func writeMarker(path string, dev *Device) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create OpenRGB state directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".openrgb-off-*")
	if err != nil {
		return fmt.Errorf("create temp OpenRGB marker in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp OpenRGB marker: %w", err)
	}
	if _, err := tmp.WriteString(markerContent(dev)); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp OpenRGB marker: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp OpenRGB marker: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp OpenRGB marker: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename OpenRGB marker into place: %w", err)
	}
	cleanup = false
	return nil
}

func offAction(dev *Device) engine.Action {
	return engine.Action{
		Kind:        "openrgb_off",
		Target:      dev.Name,
		Description: fmt.Sprintf("Turn off %s with `openrgb -d %d -m Off`", dev.Name, dev.ID),
	}
}

func packageAction() engine.Action {
	return engine.Action{
		Kind:        "package_install",
		Target:      Package,
		Description: "install package " + Package,
	}
}

// Plan inspects the package, device list and state marker without mutating.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	installed, err := packageInstalled(ctx, env)
	if err != nil {
		return engine.Plan{}, err
	}
	if !installed {
		return engine.Plan{
			Status:       engine.StatePending,
			Summary:      "install package " + Package,
			Changes:      []engine.Action{packageAction()},
			RequiresRoot: true,
			RootArgv:     installArgv(),
		}, nil
	}

	dev, err := detectDevice(ctx, env)
	if err != nil {
		return engine.Plan{}, err
	}
	if dev == nil {
		return engine.Plan{
			Status:       engine.StateSatisfied,
			Summary:      "no RGB device detected; nothing to do",
			Changes:      []engine.Action{},
			RequiresRoot: false,
		}, nil
	}

	matches, err := markerMatches(markerPath(env), dev)
	if err != nil {
		return engine.Plan{}, err
	}
	if matches {
		return engine.Plan{
			Status:       engine.StateSatisfied,
			Summary:      fmt.Sprintf("OpenRGB device %s already marked off", dev.Name),
			Changes:      []engine.Action{},
			RequiresRoot: false,
		}, nil
	}
	return engine.Plan{
		Status:       engine.StatePending,
		Summary:      fmt.Sprintf("turn off OpenRGB device %s (id %d)", dev.Name, dev.ID),
		Changes:      []engine.Action{offAction(dev)},
		RequiresRoot: false,
	}, nil
}

// Apply installs the package when needed (root only) and turns the detected
// device off with `openrgb -d <id> -m Off`, writing the state marker only after
// the command exits 0.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	installed, err := packageInstalled(ctx, env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}

	outcome := engine.ApplyOutcome{}
	applied := make([]engine.Action, 0, 2)

	if !installed {
		argv := installArgv()
		if !env.IsRoot {
			return outcome, &engine.RootRequiredError{
				StepID: ID,
				Reason: "root privileges required to install package " + Package,
				Argv:   append([]string{"sudo"}, argv...),
			}
		}
		env.Log("installing package %s", Package)
		res, err := env.Runner.Run(ctx, argv[0], argv[1:]...)
		if err != nil {
			return outcome, fmt.Errorf("installing %s with pacman: %w", Package, err)
		}
		if res.ExitCode != 0 {
			detail := strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
			return outcome, fmt.Errorf("pacman -S exited with status %d: %s", res.ExitCode, detail)
		}
		still, err := packageInstalled(ctx, env)
		if err != nil {
			return outcome, err
		}
		if !still {
			return outcome, fmt.Errorf("package still not installed after pacman -S: %s", Package)
		}
		applied = append(applied, packageAction())
	}

	dev, err := detectDevice(ctx, env)
	if err != nil {
		return outcome, err
	}
	if dev == nil {
		outcome.Applied = applied
		if len(applied) > 0 {
			outcome.Message = "installed package " + Package + "; no RGB device detected"
		} else {
			outcome.Message = "no RGB device detected; nothing to do"
		}
		return outcome, nil
	}

	path := markerPath(env)
	matches, err := markerMatches(path, dev)
	if err != nil {
		return outcome, err
	}
	if matches {
		outcome.Applied = applied
		if len(applied) > 0 {
			outcome.Message = fmt.Sprintf("installed package %s; OpenRGB device %s already marked off", Package, dev.Name)
		} else {
			outcome.Message = fmt.Sprintf("OpenRGB device %s already marked off; nothing to do", dev.Name)
		}
		return outcome, nil
	}

	argv := []string{"-d", strconv.Itoa(dev.ID), "-m", "Off"}
	env.Log("turning off OpenRGB device %s with openrgb %s", dev.Name, strings.Join(argv, " "))
	res, err := env.Runner.Run(ctx, "openrgb", argv...)
	if err != nil {
		return outcome, fmt.Errorf("turning off OpenRGB device: %w", err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		return outcome, fmt.Errorf("openrgb %s exited with status %d: %s", strings.Join(argv, " "), res.ExitCode, detail)
	}
	if err := writeMarker(path, dev); err != nil {
		return outcome, err
	}
	env.Log("wrote OpenRGB state marker %s for %s", path, dev.Name)
	applied = append(applied, offAction(dev))
	outcome.Applied = applied
	if len(applied) > 1 {
		outcome.Message = fmt.Sprintf("installed package %s and turned off %s", Package, dev.Name)
	} else {
		outcome.Message = fmt.Sprintf("turned off %s with `openrgb %s`", dev.Name, strings.Join(argv, " "))
	}
	return outcome, nil
}

// Verify checks that the package is installed, a device is detected (or none
// on laptops, which is satisfied), and the state marker matches the device.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	installed, err := packageInstalled(ctx, env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	problems := make([]string, 0)
	if !installed {
		return engine.VerifyResult{
			StepID:   ID,
			OK:       false,
			Problems: []string{"package not installed: " + Package},
		}, nil
	}
	dev, err := detectDevice(ctx, env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if dev == nil {
		return engine.VerifyResult{StepID: ID, OK: true, Problems: problems}, nil
	}
	matches, err := markerMatches(markerPath(env), dev)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if !matches {
		problems = append(problems, fmt.Sprintf("OpenRGB device %s (id %d) is not marked off; run apply", dev.Name, dev.ID))
	}
	return engine.VerifyResult{
		StepID:   ID,
		OK:       len(problems) == 0,
		Problems: problems,
	}, nil
}
