// Package system provides the real OS-backed implementation of engine.Env.
package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"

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
	}, nil
}
