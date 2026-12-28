// Package system provides the real OS-backed implementation of engine.Env.
package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ExecRunner runs external commands via os/exec.
type ExecRunner struct{}

// Run executes name with args and captures stdout/stderr. A non-zero exit is
// returned as CmdResult with a nil error; errors are reserved for commands
// that could not be started or interrupted contexts.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (engine.CmdResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := engine.CmdResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err == nil {
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	return res, err
}

// RunInteractive runs a command that asks the user something: it gets the real
// terminal. Captured output would hide the question and look like a hang.
func (ExecRunner) RunInteractive(ctx context.Context, name string, args ...string) (engine.CmdResult, error) {
	if !IsTerminal(os.Stdin) {
		return engine.CmdResult{}, errors.New("a terminal is needed to run " + name)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return engine.CmdResult{ExitCode: exitErr.ExitCode()}, nil
	}
	return engine.CmdResult{}, err
}

// IsTerminal reports whether f is a real terminal. /dev/null is a character
// device too, so the file mode is not enough.
func IsTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// exeName is "rn-setup" when that name reaches this very binary through PATH,
// and the full path otherwise, so the commands shown to the user always work.
func exeName() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if found, err := exec.LookPath("rn-setup"); err == nil {
		a, errA := os.Stat(found)
		b, errB := os.Stat(exe)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return "rn-setup"
		}
	}
	return exe
}

// Home resolves the bounded machine home from $HOME, falling back to
// os.UserHomeDir only when $HOME is unset.
func Home() (string, error) {
	if home := os.Getenv("HOME"); home != "" {
		return home, nil
	}
	return os.UserHomeDir()
}

// NewEnv builds the production environment from the current process.
func NewEnv() (*engine.Env, error) {
	home, err := Home()
	if err != nil {
		return nil, err
	}
	return &engine.Env{
		Home:            home,
		ApplicationsDir: os.Getenv("OMARCHY_SETUP_APPLICATIONS_DIR"),
		Runner:          ExecRunner{},
		IsRoot:          os.Geteuid() == 0,
		Exe:             exeName(),
		Profile:         os.Getenv(engine.ProfileEnvVar),
	}, nil
}
