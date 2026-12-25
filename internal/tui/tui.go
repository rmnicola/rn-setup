// Package tui implements the human-facing Bubble Tea interface over the
// shared engine. It never escalates silently: privileged work is shown as an
// exact command and run through `sudo` only after explicit confirmation, with
// the TUI suspended via tea.ExecProcess.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rmnicola/rn-setup/internal/engine"
)

type screen int

const (
	screenSelect screen = iota
	screenPlan
	screenConfirm
	screenApplying
	screenRootConfirm
	screenVerify
	screenResults
)

type stepRow struct {
	step     engine.Step
	selected bool
	info     engine.StepInfo
}

type statusMsg struct {
	infos []engine.StepInfo
}

type planMsg struct {
	plans []engine.Plan
	err   error
}

type applyMsg struct {
	results []engine.ApplyResult
	err     error
	dryRun  bool
}

type verifyMsg struct {
	results []engine.VerifyResult
	err     error
}

type logMsg string

type rootDoneMsg struct {
	err error
}

type model struct {
	eng     *engine.Engine
	version string

	rows   []stepRow
	cursor int
	screen screen

	dryRun   bool
	busy     bool
	scroll   int
	plans    []engine.Plan
	results  []engine.ApplyResult
	verifies []engine.VerifyResult

	logs []string

	spinner spinner.Model
	program *tea.Program

	errMsg   string
	applyErr string
	rootErr  *engine.RootRequiredError
	rootMsg  string

	width  int
	height int
}

var (
	accentStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("62")).Padding(0, 1)
	mutedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	okStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42"))
	warnStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	dangerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("203"))
	errStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196"))
	boxStyle    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1)
	helpStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	codeStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("229")).Background(lipgloss.Color("236")).Padding(0, 1)
)

// Launch starts the Bubble Tea program using the given engine.
func Launch(eng *engine.Engine, version string) error {
	m := newModel(eng, version)
	p := tea.NewProgram(m, tea.WithAltScreen())
	m.program = p
	_, err := p.Run()
	return err
}

func newModel(eng *engine.Engine, version string) *model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = accentStyle

	rows := make([]stepRow, 0, len(eng.Steps()))
	for _, s := range eng.Steps() {
		rows = append(rows, stepRow{
			step:     s,
			selected: true,
			info: engine.StepInfo{
				ID:          s.ID(),
				Title:       s.Title(),
				Description: s.Description(),
				Destructive: s.Destructive(),
				Changes:     []engine.Action{},
			},
		})
	}
	return &model{
		eng:     eng,
		version: version,
		rows:    rows,
		screen:  screenSelect,
		spinner: sp,
		width:   100,
		height:  32,
	}
}

func (m *model) Init() tea.Cmd {
	return m.fetchStatus()
}

func (m *model) fetchStatus() tea.Cmd {
	eng := m.eng
	steps := eng.Steps()
	return func() tea.Msg {
		return statusMsg{infos: eng.List(context.Background(), steps)}
	}
}

func (m *model) selectedSteps() []engine.Step {
	out := make([]engine.Step, 0, len(m.rows))
	for _, r := range m.rows {
		if r.selected {
			out = append(out, r.step)
		}
	}
	return out
}

func (m *model) planCmd() tea.Cmd {
	eng := m.eng
	steps := m.selectedSteps()
	return func() tea.Msg {
		plans, err := eng.Plan(context.Background(), steps)
		return planMsg{plans: plans, err: err}
	}
}

func (m *model) verifyCmd() tea.Cmd {
	eng := m.eng
	steps := m.selectedSteps()
	return func() tea.Msg {
		results, err := eng.Verify(context.Background(), steps)
		return verifyMsg{results: results, err: err}
	}
}

func (m *model) applyCmd() tea.Cmd {
	eng := m.eng
	steps := m.selectedSteps()
	dryRun := m.dryRun
	prog := m.program
	return func() tea.Msg {
		eng.Env().Logf = func(format string, args ...any) {
			if prog != nil {
				prog.Send(logMsg(fmt.Sprintf(format, args...)))
			}
		}
		results, err := eng.Apply(context.Background(), steps, engine.ApplyOptions{DryRun: dryRun})
		eng.Env().Logf = nil
		return applyMsg{results: results, err: err, dryRun: dryRun}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.width < 40 {
			m.width = 40
		}
		if m.height < 12 {
			m.height = 12
		}
		return m, nil

	case statusMsg:
		byID := make(map[string]engine.StepInfo, len(msg.infos))
		for _, info := range msg.infos {
			byID[info.ID] = info
		}
		for i := range m.rows {
			if info, ok := byID[m.rows[i].step.ID()]; ok {
				m.rows[i].info = info
			}
		}
		return m, nil

	case logMsg:
		m.logs = append(m.logs, string(msg))
		if len(m.logs) > 200 {
			m.logs = m.logs[len(m.logs)-200:]
		}
		return m, nil

	case planMsg:
		m.busy = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.plans = msg.plans
		m.errMsg = ""
		m.scroll = 0
		m.screen = screenPlan
		return m, nil

	case verifyMsg:
		m.busy = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			m.screen = screenSelect
			return m, nil
		}
		m.verifies = msg.results
		m.errMsg = ""
		m.screen = screenVerify
		return m, nil

	case applyMsg:
		m.busy = false
		m.results = msg.results
		var rootErr *engine.RootRequiredError
		if errors.As(msg.err, &rootErr) {
			m.rootErr = rootErr
			m.rootMsg = ""
			m.applyErr = ""
			m.screen = screenRootConfirm
			return m, nil
		}
		if msg.err != nil {
			m.applyErr = msg.err.Error()
		} else {
			m.applyErr = ""
		}
		m.scroll = 0
		m.screen = screenResults
		return m, m.fetchStatus()

	case rootDoneMsg:
		if msg.err != nil {
			m.rootMsg = "Command failed: " + msg.err.Error()
			m.screen = screenRootConfirm
			return m, nil
		}
		m.rootErr = nil
		m.rootMsg = ""
		m.applyErr = ""
		m.screen = screenApplying
		m.busy = true
		return m, tea.Batch(m.spinner.Tick, m.applyCmd())

	case spinner.TickMsg:
		if !m.busy {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}

	switch m.screen {
	case screenSelect:
		if m.busy {
			return m, nil
		}
		switch key {
		case "q":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.rows)-1 {
				m.cursor++
			}
		case " ":
			if len(m.rows) > 0 {
				m.rows[m.cursor].selected = !m.rows[m.cursor].selected
			}
		case "a":
			allSelected := true
			for _, r := range m.rows {
				if !r.selected {
					allSelected = false
					break
				}
			}
			for i := range m.rows {
				m.rows[i].selected = !allSelected
			}
		case "d":
			m.dryRun = !m.dryRun
		case "enter":
			if len(m.selectedSteps()) == 0 {
				m.errMsg = "select at least one step"
				return m, nil
			}
			m.errMsg = ""
			m.busy = true
			return m, tea.Batch(m.spinner.Tick, m.planCmd())
		case "v":
			if len(m.selectedSteps()) == 0 {
				m.errMsg = "select at least one step"
				return m, nil
			}
			m.errMsg = ""
			m.busy = true
			return m, tea.Batch(m.spinner.Tick, m.verifyCmd())
		}

	case screenPlan:
		switch key {
		case "esc", "backspace":
			m.screen = screenSelect
		case "q":
			return m, tea.Quit
		case "d":
			m.dryRun = !m.dryRun
		case "up", "k":
			if m.scroll > 0 {
				m.scroll--
			}
		case "down", "j":
			m.scroll++
		case "enter":
			if m.dryRun {
				m.logs = nil
				m.screen = screenApplying
				m.busy = true
				return m, tea.Batch(m.spinner.Tick, m.applyCmd())
			}
			destructive := false
			for _, r := range m.rows {
				if r.selected && r.step.Destructive() {
					destructive = true
					break
				}
			}
			if destructive {
				m.screen = screenConfirm
				return m, nil
			}
			m.logs = nil
			m.screen = screenApplying
			m.busy = true
			return m, tea.Batch(m.spinner.Tick, m.applyCmd())
		}

	case screenConfirm:
		switch key {
		case "y", "Y", "enter":
			m.logs = nil
			m.screen = screenApplying
			m.busy = true
			return m, tea.Batch(m.spinner.Tick, m.applyCmd())
		case "n", "N", "esc", "backspace":
			m.screen = screenPlan
		case "q":
			return m, tea.Quit
		}

	case screenApplying:
		// Wait for the engine to finish. Only ctrl+c is handled above.
		return m, nil

	case screenRootConfirm:
		switch key {
		case "y", "Y", "enter":
			if m.rootErr == nil || len(m.rootErr.Argv) == 0 {
				m.rootMsg = "No root command is available for this step"
				return m, nil
			}
			argv := m.rootErr.Argv
			cmd := exec.Command(argv[0], argv[1:]...)
			return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
				return rootDoneMsg{err: err}
			})
		case "n", "N", "esc", "backspace":
			m.rootErr = nil
			m.rootMsg = ""
			m.screen = screenPlan
			// The steps that did not need root have already run: show them.
			if len(m.results) > 0 {
				m.scroll = 0
				m.screen = screenResults
				return m, m.fetchStatus()
			}
		case "q":
			return m, tea.Quit
		}

	case screenVerify:
		switch key {
		case "esc", "backspace":
			m.screen = screenSelect
		case "q":
			return m, tea.Quit
		}

	case screenResults:
		switch key {
		case "up", "k":
			if m.scroll > 0 {
				m.scroll--
			}
		case "down", "j":
			m.scroll++
		case "esc", "backspace":
			m.screen = screenSelect
			m.applyErr = ""
			m.errMsg = ""
			return m, m.fetchStatus()
		case "q", "enter":
			return m, tea.Quit
		case "v":
			if len(m.selectedSteps()) > 0 {
				m.busy = true
				return m, tea.Batch(m.spinner.Tick, m.verifyCmd())
			}
		}
	}
	return m, nil
}

func (m *model) View() string {
	switch m.screen {
	case screenPlan:
		return m.planView()
	case screenConfirm:
		return m.confirmView()
	case screenApplying:
		return m.applyingView()
	case screenRootConfirm:
		return m.rootConfirmView()
	case screenVerify:
		return m.verifyView()
	case screenResults:
		return m.resultsView()
	default:
		return m.selectView()
	}
}

func (m *model) header(subtitle string) string {
	dry := "off"
	dryStyle := mutedStyle
	if m.dryRun {
		dry = "ON"
		dryStyle = warnStyle
	}
	title := titleStyle.Render(" rn-setup " + m.version + " ")
	home := mutedStyle.Render(shortenPath(m.eng.Env().Home))
	line1 := title + "  " + home + "  dry-run: " + dryStyle.Render(dry)
	if subtitle != "" {
		return line1 + "\n" + accentStyle.Render(subtitle)
	}
	return line1
}

func shortenPath(path string) string {
	if len(path) <= 48 {
		return path
	}
	return "…" + path[len(path)-47:]
}

func (m *model) wrap(s string) string {
	return lipgloss.NewStyle().Width(m.width - 2).Render(s)
}

func (m *model) statusBadge(info engine.StepInfo) string {
	switch {
	case info.Error != "":
		return errStyle.Render("error")
	case info.Status == engine.StateSatisfied:
		return okStyle.Render("satisfied")
	case info.Status == engine.StatePending:
		return warnStyle.Render("pending")
	default:
		return mutedStyle.Render("checking…")
	}
}

func (m *model) selectView() string {
	var b strings.Builder
	b.WriteString(m.header("Choose setup steps"))
	b.WriteString("\n\n")

	if len(m.rows) == 0 {
		b.WriteString(mutedStyle.Render("No setup steps are registered."))
		b.WriteString("\n")
	} else {
		for i, r := range m.rows {
			cursor := "  "
			if i == m.cursor {
				cursor = accentStyle.Render("› ")
			}
			check := "[ ]"
			if r.selected {
				check = "[x]"
			}
			line := fmt.Sprintf("%s%s %s  %s", cursor, check, accentStyle.Render(r.step.ID()), r.step.Title())
			tags := []string{m.statusBadge(r.info)}
			if r.step.Destructive() {
				tags = append(tags, dangerStyle.Render("destructive"))
			}
			if r.info.RequiresRoot {
				tags = append(tags, warnStyle.Render("needs root"))
			}
			b.WriteString(line + "  " + mutedStyle.Render("·") + " " + strings.Join(tags, mutedStyle.Render(" · ")) + "\n")
			b.WriteString("     " + mutedStyle.Render(m.wrap(r.step.Description())) + "\n")
			if r.info.Error != "" {
				b.WriteString("     " + errStyle.Render("error: "+r.info.Error) + "\n")
			} else if r.info.PendingChanges > 0 {
				b.WriteString(fmt.Sprintf("     %s\n", mutedStyle.Render(fmt.Sprintf("%d pending change(s)", r.info.PendingChanges))))
			}
			b.WriteString("\n")
		}
	}

	if m.busy {
		b.WriteString("\n" + m.spinner.View() + " Inspecting machine state…\n")
	}
	if m.errMsg != "" {
		b.WriteString("\n" + errStyle.Render("error: "+m.errMsg) + "\n")
	}
	b.WriteString("\n")
	b.WriteString(helpStyle.Render("↑/↓ move · space toggle · a all · enter preview plan · d toggle dry-run · v verify · q quit"))
	return b.String()
}

func (m *model) planLines() []string {
	lines := make([]string, 0)
	for _, p := range m.plans {
		badges := []string{string(p.Status)}
		if p.Destructive && len(p.Changes) > 0 {
			badges = append(badges, "destructive")
		}
		if p.RequiresRoot {
			badges = append(badges, "needs root")
		}
		lines = append(lines, accentStyle.Render(p.StepID)+" — "+p.Title+" ["+strings.Join(badges, ", ")+"]")
		lines = append(lines, "  "+p.Summary)
		if len(p.Changes) == 0 {
			lines = append(lines, "  "+okStyle.Render("✓ already satisfied — nothing to do"))
		} else {
			lines = append(lines, "  Planned changes:")
			for _, act := range p.Changes {
				lines = append(lines, fmt.Sprintf("    • [%s] %s", act.Kind, act.Description))
			}
		}
		if p.RootCommand != "" {
			lines = append(lines, "  Root command (shown for transparency; not run from this screen):")
			lines = append(lines, "    "+codeStyle.Render(p.RootCommand))
		}
		lines = append(lines, "")
	}
	return lines
}

func (m *model) planView() string {
	var b strings.Builder
	b.WriteString(m.header("Plan preview"))
	b.WriteString("\n\n")

	lines := m.planLines()
	maxLines := m.height - 9
	if maxLines < 5 {
		maxLines = 5
	}
	if m.scroll > len(lines)-maxLines {
		m.scroll = len(lines) - maxLines
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
	end := m.scroll + maxLines
	if end > len(lines) {
		end = len(lines)
	}
	for _, line := range lines[m.scroll:end] {
		b.WriteString(m.wrap(line) + "\n")
	}
	if len(lines) > maxLines {
		b.WriteString(mutedStyle.Render(fmt.Sprintf("lines %d-%d of %d · ↑/↓ scroll", m.scroll+1, end, len(lines))) + "\n")
	}

	if m.errMsg != "" {
		b.WriteString("\n" + errStyle.Render("error: "+m.errMsg) + "\n")
	}
	b.WriteString("\n")
	if m.dryRun {
		b.WriteString(warnStyle.Render("Dry-run is ON: apply will preview only and change nothing.") + "\n")
	}
	b.WriteString(helpStyle.Render("enter apply · d toggle dry-run · ↑/↓ scroll · esc back · q quit"))
	return b.String()
}

func (m *model) confirmView() string {
	var b strings.Builder
	b.WriteString(m.header("Confirm destructive changes"))
	b.WriteString("\n\n")
	b.WriteString(dangerStyle.Render("⚠ This will permanently remove the following from your system:") + "\n\n")
	for _, p := range m.plans {
		if !p.Destructive || len(p.Changes) == 0 {
			continue
		}
		b.WriteString(accentStyle.Render(p.StepID) + " — " + p.Summary + "\n")
		for _, act := range p.Changes {
			b.WriteString("  • " + act.Description + "\n")
		}
		if p.RequiresRoot && p.RootCommand != "" {
			b.WriteString("  Root command: " + codeStyle.Render(p.RootCommand) + "\n")
			b.WriteString(mutedStyle.Render("  You will be asked to confirm the root command separately before sudo runs.") + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(dangerStyle.Render("Press y or enter to confirm, n or esc to go back.") + "\n\n")
	b.WriteString(helpStyle.Render("y/enter confirm · n/esc back · q quit"))
	return b.String()
}

func (m *model) applyingView() string {
	var b strings.Builder
	b.WriteString(m.header("Applying changes"))
	b.WriteString("\n\n")
	b.WriteString(m.spinner.View() + " Working")
	if m.dryRun {
		b.WriteString(warnStyle.Render(" (dry-run: no changes will be made)"))
	}
	b.WriteString("…\n\n")

	maxLogs := m.height - 10
	if maxLogs < 4 {
		maxLogs = 4
	}
	logs := m.logs
	if len(logs) > maxLogs {
		logs = logs[len(logs)-maxLogs:]
	}
	if len(logs) == 0 {
		b.WriteString(mutedStyle.Render("waiting for step output…") + "\n")
	} else {
		b.WriteString(boxStyle.Render(strings.Join(logs, "\n")) + "\n")
	}
	b.WriteString("\n" + helpStyle.Render("ctrl+c quit"))
	return b.String()
}

func (m *model) rootConfirmView() string {
	var b strings.Builder
	b.WriteString(m.header("Root privileges required"))
	b.WriteString("\n\n")
	if m.rootErr != nil {
		b.WriteString(warnStyle.Render("Step "+m.rootErr.StepID+" needs root privileges:") + "\n")
		b.WriteString("  " + m.rootErr.Reason + "\n\n")
		b.WriteString("rn-setup will suspend the TUI and run this exact command with sudo,\n")
		b.WriteString("so sudo can ask for your password interactively:\n\n")
		b.WriteString("  " + codeStyle.Render(m.rootErr.Command()) + "\n\n")
		b.WriteString(mutedStyle.Render("No pkexec or background escalation is used. After the command finishes,\n"))
		b.WriteString(mutedStyle.Render("rn-setup resumes and applies what is left.") + "\n")
	} else {
		b.WriteString(mutedStyle.Render("No root command is available.") + "\n")
	}
	if m.rootMsg != "" {
		b.WriteString("\n" + errStyle.Render(m.rootMsg) + "\n")
	}
	b.WriteString("\n" + helpStyle.Render("y/enter run with sudo · n/esc back · q quit"))
	return b.String()
}

func (m *model) verifyView() string {
	var b strings.Builder
	b.WriteString(m.header("Verification (read-only)"))
	b.WriteString("\n\n")
	for _, r := range m.verifies {
		if r.OK {
			b.WriteString(okStyle.Render("✓ "+r.StepID+" verified ok") + "\n")
		} else {
			b.WriteString(errStyle.Render("✗ "+r.StepID+" verification failed") + "\n")
			for _, p := range r.Problems {
				b.WriteString("  • " + p + "\n")
			}
		}
	}
	b.WriteString("\n" + helpStyle.Render("esc back · q quit"))
	return b.String()
}

func (m *model) resultsView() string {
	var b strings.Builder
	b.WriteString(m.header("Results"))
	b.WriteString("\n\n")

	lines := make([]string, 0)
	if m.applyErr != "" {
		lines = append(lines, errStyle.Render("error: "+m.applyErr), "")
	}
	if len(m.results) == 0 && m.applyErr == "" {
		lines = append(lines, mutedStyle.Render("No results."))
	}
	for _, r := range m.results {
		status := r.Status
		style := okStyle
		if r.Status == "dry_run" {
			status = "dry-run"
			style = warnStyle
		}
		if r.Command != "" {
			style = warnStyle
		}
		lines = append(lines, style.Render(r.StepID+" ["+status+"]")+" "+r.Title)
		if r.Message != "" {
			lines = append(lines, "  "+r.Message)
		}
		if r.Command != "" {
			lines = append(lines, "  Run: "+codeStyle.Render(r.Command))
		}
		if r.Status == "dry_run" && len(r.Changes) > 0 {
			lines = append(lines, "  Would change:")
			for _, act := range r.Changes {
				lines = append(lines, "    • "+act.Description)
			}
			if r.RequiresRoot && r.RootCommand != "" {
				lines = append(lines, "  Root command: "+codeStyle.Render(r.RootCommand))
			}
		}
		if len(r.Applied) > 0 {
			lines = append(lines, "  Applied:")
			for _, act := range r.Applied {
				lines = append(lines, "    ✓ "+act.Description)
			}
		}
		if r.Verify != nil {
			if r.Verify.OK {
				lines = append(lines, "  "+okStyle.Render("verify: ok"))
			} else {
				lines = append(lines, "  "+errStyle.Render("verify: failed"))
				for _, p := range r.Verify.Problems {
					lines = append(lines, "    • "+p)
				}
			}
		}
		lines = append(lines, "")
	}
	if m.errMsg != "" {
		lines = append(lines, errStyle.Render("error: "+m.errMsg))
	}

	maxLines := m.height - 8
	if maxLines < 4 {
		maxLines = 4
	}
	if m.scroll > len(lines)-maxLines {
		m.scroll = len(lines) - maxLines
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
	end := m.scroll + maxLines
	if end > len(lines) {
		end = len(lines)
	}
	for _, line := range lines[m.scroll:end] {
		b.WriteString(m.wrap(line) + "\n")
	}
	if len(lines) > maxLines {
		b.WriteString(mutedStyle.Render(fmt.Sprintf("lines %d-%d of %d · ↑/↓ scroll", m.scroll+1, end, len(lines))) + "\n")
	}
	b.WriteString("\n")
	b.WriteString(helpStyle.Render("esc back to steps · v verify selected · ↑/↓ scroll · q quit"))
	return b.String()
}
