package system

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestDevNullIsNotATerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if IsTerminal(null) {
		t.Fatal("/dev/null passed as a terminal")
	}
	stdin := os.Stdin
	os.Stdin = null
	defer func() { os.Stdin = stdin }()
	if _, err := (ExecRunner{}).RunInteractive(context.Background(), "true"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("err = %v", err)
	}
}

func TestExeNameIsThePathWhenNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := exeName(); got != exe {
		t.Fatalf("exeName = %q, want %q", got, exe)
	}
}
