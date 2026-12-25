// Package bitwarden implements the manual secret step: store the Bitwarden
// master password in the session keyring (GNOME Keyring via secret-tool) so
// the rn-pad chord LB+RB+R3 can type it on demand.
//
// The secret is only ever typed by a human at a hidden TTY prompt (human CLI
// on a terminal) and piped over stdin to `secret-tool store`. It is never
// accepted via argv, flags or environment, never printed or logged, and
// never persisted by rn-setup itself: the keyring owns it from then on.
// Agent/--json runs, piped runs and the TUI never prompt; Apply returns a
// *engine.ManualRequiredError with the exact command to run by hand.
package bitwarden

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/rmnicola/rn-setup/internal/engine"
	"golang.org/x/sys/unix"
)

// ID is the stable step identifier used with --only.
const ID = "bitwarden"

const (
	defaultService = "rn-pad"
	defaultItem    = "bitwarden"
	defaultLabel   = "rn-pad: bitwarden master password"
	lookupTimeout  = 5 * time.Second
)

// Config contains injectable keyring coordinates. Empty fields fall back to
// the rn-pad defaults (service "rn-pad", item "bitwarden").
type Config struct {
	Service string
	Item    string
	Label   string
}

func (c Config) service() string {
	if c.Service != "" {
		return c.Service
	}
	return defaultService
}

func (c Config) item() string {
	if c.Item != "" {
		return c.Item
	}
	return defaultItem
}

func (c Config) label() string {
	if c.Label != "" {
		return c.Label
	}
	return defaultLabel
}

// Step stores the Bitwarden master password into the session keyring.
type Step struct {
	cfg Config
	// Injectable seams (tests override these); nil means production defaults.
	lookupFn  func(ctx context.Context, env *engine.Env) bool
	promptFn  func() (string, error)
	storeFn   func(ctx context.Context, secret string) error
	ttyOpenFn func() bool
}

// New returns a bitwarden step using production defaults. The keyring
// coordinates may be overridden with RN_SETUP_BITWARDEN_SERVICE /
// RN_SETUP_BITWARDEN_ITEM (used to test the prompt against a scratch item
// without touching the real rn-pad/bitwarden entry).
func New() *Step {
	return &Step{cfg: Config{
		Service: os.Getenv("RN_SETUP_BITWARDEN_SERVICE"),
		Item:    os.Getenv("RN_SETUP_BITWARDEN_ITEM"),
	}}
}

// NewWithConfig returns a bitwarden step with injectable keyring coordinates.
func NewWithConfig(cfg Config) *Step { return &Step{cfg: cfg} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Bitwarden master password (rn-pad chord)" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Store the Bitwarden master password in the session keyring (service " + s.cfg.service() + ", item " + s.cfg.item() + ") so the rn-pad LB+RB+R3 chord can type it. Manual step: prompts hidden on the TTY in a terminal; agent/TUI runs return the exact command instead of prompting."
}

func (s *Step) target() string {
	return "gnome-keyring: " + s.cfg.service() + "/" + s.cfg.item()
}

func (s *Step) storeAction() engine.Action {
	return engine.Action{
		Kind:   "secret_store",
		Target: s.target(),
		Description: fmt.Sprintf("store the Bitwarden master password in the session keyring (%s/%s) via a hidden TTY prompt; the secret is never printed, logged or kept by rn-setup",
			s.cfg.service(), s.cfg.item()),
	}
}

func (s *Step) manualArgv() []string {
	return []string{"rn-setup", "apply", "--only", ID, "--yes"}
}

// lookup reports whether the secret item currently resolves. The looked-up
// value itself is discarded immediately and never logged or returned.
func (s *Step) lookup(ctx context.Context, env *engine.Env) bool {
	if s.lookupFn != nil {
		return s.lookupFn(ctx, env)
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	res, err := env.Runner.Run(ctx, "secret-tool", "lookup",
		"service", s.cfg.service(), "item", s.cfg.item())
	if err != nil || res.ExitCode != 0 {
		return false
	}
	return strings.TrimSpace(res.Stdout) != ""
}

func (s *Step) ttyOpen() bool {
	if s.ttyOpenFn != nil {
		return s.ttyOpenFn()
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = tty.Close()
	return true
}

// Plan reports the secret_store action until the keyring item resolves.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	if s.lookup(ctx, env) {
		return engine.Plan{
			Status:  engine.StateSatisfied,
			Summary: "Bitwarden master password present in the session keyring (" + s.target() + ")",
			Changes: []engine.Action{},
		}, nil
	}
	return engine.Plan{
		Status:  engine.StatePending,
		Summary: "store the Bitwarden master password in the session keyring (" + s.target() + ") — manual step; run in a terminal with a hidden prompt",
		Changes: []engine.Action{s.storeAction()},
	}, nil
}

// Apply prompts for the secret (human TTY runs only) and stores it. In every
// non-interactive context it returns *engine.ManualRequiredError before
// prompting or changing anything.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	if s.lookup(ctx, env) {
		return engine.ApplyOutcome{Message: "already satisfied; nothing to do"}, nil
	}
	if !env.Interactive || !s.ttyOpen() {
		return engine.ApplyOutcome{}, &engine.ManualRequiredError{
			StepID: ID,
			Reason: "the Bitwarden master password must be typed by a human at a hidden prompt; agent, piped and TUI runs never prompt for secrets",
			Argv:   s.manualArgv(),
		}
	}
	prompt := s.promptFn
	if prompt == nil {
		prompt = promptPasswordTTY
	}
	secret, err := prompt()
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	store := s.storeFn
	if store == nil {
		store = func(ctx context.Context, secret string) error {
			return s.storeDefault(ctx, secret)
		}
	}
	if err := store(ctx, secret); err != nil {
		return engine.ApplyOutcome{}, err
	}
	if !s.lookup(ctx, env) {
		return engine.ApplyOutcome{}, fmt.Errorf("secret was stored but does not resolve in the session keyring (%s)", s.target())
	}
	env.Log("stored Bitwarden master password in the session keyring (%s)", s.target())
	return engine.ApplyOutcome{
		Applied: []engine.Action{s.storeAction()},
		Message: "stored the Bitwarden master password in the session keyring; test it with the rn-pad LB+RB+R3 chord on a focused text field",
	}, nil
}

func (s *Step) storeDefault(ctx context.Context, secret string) error {
	cmd := exec.CommandContext(ctx, "secret-tool", "store",
		"--label="+s.cfg.label(), "service", s.cfg.service(), "item", s.cfg.item())
	cmd.Stdin = strings.NewReader(secret)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("secret-tool store failed: %s", detail)
	}
	return nil
}

// Verify checks the keyring item resolves, without ever printing its value.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	if s.lookup(ctx, env) {
		return engine.VerifyResult{StepID: ID, OK: true}, nil
	}
	return engine.VerifyResult{
		StepID: ID,
		OK:     false,
		Problems: []string{fmt.Sprintf(
			"Bitwarden master password not found in the session keyring (%s); run in a terminal: %s",
			s.target(), engine.ShellJoin(s.manualArgv()))},
	}, nil
}

// promptPasswordTTY reads the secret twice from /dev/tty with echo disabled
// and cross-checks the confirmation. Error messages never contain input.
func promptPasswordTTY() (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("open /dev/tty: %w", err)
	}
	defer func() { _ = tty.Close() }()

	read := func(label string) (string, error) {
		fmt.Fprint(tty, label)
		line, err := readLineNoEcho(tty)
		fmt.Fprintln(tty)
		if err != nil {
			return "", fmt.Errorf("reading password: %w", err)
		}
		return line, nil
	}

	first, err := read("Bitwarden master password: ")
	if err != nil {
		return "", err
	}
	if first == "" {
		return "", fmt.Errorf("empty password; nothing stored")
	}
	confirm, err := read("Confirm: ")
	if err != nil {
		return "", err
	}
	if confirm != first {
		return "", fmt.Errorf("passwords do not match; nothing stored")
	}
	return first, nil
}

// readLineNoEcho reads one line from the TTY with kernel echo disabled
// (canonical mode stays on, so erase/kill editing still works), restoring
// the original termios afterwards no matter what.
func readLineNoEcho(tty *os.File) (string, error) {
	fd := int(tty.Fd())
	oldState, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", err
	}
	noEcho := *oldState
	noEcho.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &noEcho); err != nil {
		return "", err
	}
	defer func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, oldState) }()

	var buf []byte
	chunk := make([]byte, 1)
	for {
		n, err := tty.Read(chunk)
		if n > 0 {
			if chunk[0] == '\n' {
				break
			}
			buf = append(buf, chunk[0])
		}
		if err != nil {
			return "", err
		}
	}
	return strings.TrimSuffix(string(buf), "\r"), nil
}
