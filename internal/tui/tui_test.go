package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps/cleanup"
	"github.com/rmnicola/rn-setup/internal/testutil"
)

func newTestModel(t *testing.T) *model {
	t.Helper()
	env := &engine.Env{Home: t.TempDir(), Runner: testutil.NewFakeRunner(), IsRoot: false}
	eng := engine.New(env, cleanup.New())
	m := newModel(eng, "test")
	m.width = 100
	m.height = 30
	return m
}

func keyMsg(k tea.KeyType) tea.KeyMsg {
	return tea.KeyMsg{Type: k}
}

func TestSelectViewAndToggles(t *testing.T) {
	m := newTestModel(t)
	view := m.View()
	if !strings.Contains(view, "rn-setup test") || !strings.Contains(view, "cleanup") {
		t.Fatalf("unexpected select view:\n%s", view)
	}
	if !m.rows[0].selected {
		t.Fatal("step should start selected")
	}
	// Toggle selection off with space.
	_, _ = m.Update(keyMsg(tea.KeySpace))
	if m.rows[0].selected {
		t.Error("space should deselect step")
	}
	// Toggle back and toggle dry-run.
	_, _ = m.Update(keyMsg(tea.KeySpace))
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if !m.dryRun {
		t.Error("d should enable dry-run")
	}
	if !strings.Contains(m.View(), "dry-run: ON") {
		t.Error("view should show dry-run ON")
	}
}

func TestPlanAndConfirmViews(t *testing.T) {
	m := newTestModel(t)
	plan := engine.Plan{
		StepID:       "cleanup",
		Title:        "Cleanup Omarchy preinstalls",
		Destructive:  true,
		Status:       engine.StatePending,
		Summary:      "remove 1 package(s) and 1 launcher(s)",
		Changes:      []engine.Action{{Kind: "package_remove", Target: "cliamp", Description: "remove package cliamp"}},
		RequiresRoot: true,
		RootCommand:  "sudo pacman -Rns --noconfirm -- cliamp",
	}
	_, _ = m.Update(planMsg{plans: []engine.Plan{plan}})
	if m.screen != screenPlan {
		t.Fatalf("screen = %v, want plan", m.screen)
	}
	view := m.View()
	if !strings.Contains(view, "remove package cliamp") || !strings.Contains(view, "sudo pacman -Rns") {
		t.Errorf("plan view missing details:\n%s", view)
	}

	// Enter on a destructive, non-dry-run plan goes to confirmation.
	_, _ = m.Update(keyMsg(tea.KeyEnter))
	if m.screen != screenConfirm {
		t.Fatalf("screen = %v, want confirm", m.screen)
	}
	confirm := m.View()
	if !strings.Contains(confirm, "Confirm destructive") || !strings.Contains(confirm, "remove package cliamp") {
		t.Errorf("confirm view:\n%s", confirm)
	}
	// n returns to plan.
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.screen != screenPlan {
		t.Errorf("screen = %v, want plan", m.screen)
	}
}

func TestRootConfirmShowsExactCommand(t *testing.T) {
	m := newTestModel(t)
	rootErr := &engine.RootRequiredError{
		StepID: "cleanup",
		Reason: "remove 1 package(s)",
		Argv:   []string{"sudo", "pacman", "-Rns", "--noconfirm", "--", "cliamp"},
	}
	_, _ = m.Update(applyMsg{err: rootErr})
	if m.screen != screenRootConfirm {
		t.Fatalf("screen = %v, want root confirm", m.screen)
	}
	view := m.View()
	if !strings.Contains(view, "sudo pacman -Rns --noconfirm -- cliamp") {
		t.Errorf("root confirm view missing command:\n%s", view)
	}
	if !strings.Contains(view, "sudo") || strings.Contains(view, "pkexec") && !strings.Contains(view, "No pkexec") {
		t.Errorf("root confirm view should explain sudo/no pkexec:\n%s", view)
	}
	// Cancel goes back to plan screen.
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.screen != screenPlan {
		t.Errorf("screen = %v, want plan", m.screen)
	}
}

func TestResultsView(t *testing.T) {
	m := newTestModel(t)
	_, _ = m.Update(applyMsg{
		results: []engine.ApplyResult{{
			StepID:  "cleanup",
			Title:   "Cleanup Omarchy preinstalls",
			Status:  "applied",
			Applied: []engine.Action{{Kind: "launcher_remove", Target: "/x", Description: "remove launcher X.desktop"}},
			Verify:  &engine.VerifyResult{StepID: "cleanup", OK: true},
		}},
	})
	if m.screen != screenResults {
		t.Fatalf("screen = %v, want results", m.screen)
	}
	view := m.View()
	if !strings.Contains(view, "remove launcher X.desktop") || !strings.Contains(view, "verify: ok") {
		t.Errorf("results view:\n%s", view)
	}
}

func TestViewDoesNotPanicWithZeroSize(t *testing.T) {
	m := newTestModel(t)
	m.width = 0
	m.height = 0
	_ = m.View()
}
