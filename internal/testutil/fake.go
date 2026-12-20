// Package testutil provides test doubles shared by unit tests.
package testutil

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// Call records one external command invocation.
type Call struct {
	Name string
	Args []string
}

// FakeRunner simulates pacman -Q / pacman -Rns / pacman -S for tests.
type FakeRunner struct {
	mu            sync.Mutex
	Installed     map[string]bool
	Calls         []Call
	RemoveResult  *engine.CmdResult // optional canned result for -Rns
	IgnoreRemoval bool              // simulate removal that does not take effect
	RemoveErr     error             // simulate pacman -Rns execution failure
	QueryErr      error             // simulate failure to run pacman -Q
}

// NewFakeRunner returns a FakeRunner with the given packages installed.
func NewFakeRunner(packages ...string) *FakeRunner {
	installed := make(map[string]bool, len(packages))
	for _, p := range packages {
		installed[p] = true
	}
	return &FakeRunner{Installed: installed}
}

// Run implements engine.Runner.
func (f *FakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, Call{Name: name, Args: append([]string(nil), args...)})

	switch {
	case name == "pacman" && len(args) >= 3 && args[0] == "-Q" && args[1] == "--":
		return f.queryPackage(args[len(args)-1])

	case name == "pacman" && len(args) == 2 && args[0] == "-Q":
		return f.queryPackage(args[1])

	case name == "pacman" && len(args) > 0 && args[0] == "-S":
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if f.Installed == nil {
				f.Installed = make(map[string]bool)
			}
			f.Installed[arg] = true
		}
		return engine.CmdResult{ExitCode: 0}, nil

	case name == "pacman" && len(args) > 0 && args[0] == "-Rns":
		if f.RemoveResult != nil {
			return *f.RemoveResult, f.RemoveErr
		}
		if f.RemoveErr != nil {
			return engine.CmdResult{}, f.RemoveErr
		}
		if !f.IgnoreRemoval {
			sep := -1
			for i, a := range args {
				if a == "--" {
					sep = i
					break
				}
			}
			if sep >= 0 {
				for _, pkg := range args[sep+1:] {
					delete(f.Installed, pkg)
				}
			}
		}
		return engine.CmdResult{ExitCode: 0}, nil
	}
	return engine.CmdResult{Stderr: "unexpected command: " + name + " " + strings.Join(args, " ")}, nil
}

func (f *FakeRunner) queryPackage(pkg string) (engine.CmdResult, error) {
	if f.QueryErr != nil {
		return engine.CmdResult{}, f.QueryErr
	}
	if f.Installed[pkg] {
		return engine.CmdResult{Stdout: pkg + " 1.0-1\n", ExitCode: 0}, nil
	}
	return engine.CmdResult{Stderr: fmt.Sprintf("error: package '%s' was not found", pkg), ExitCode: 1}, nil
}

// RnsCalls returns recorded pacman -Rns invocations.
func (f *FakeRunner) RnsCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.Calls {
		if c.Name == "pacman" && len(c.Args) > 0 && c.Args[0] == "-Rns" {
			out = append(out, append([]string(nil), c.Args...))
		}
	}
	return out
}

// AllCalls returns a copy of all recorded calls.
func (f *FakeRunner) AllCalls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.Calls...)
}
