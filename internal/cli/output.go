package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
)

func (a *App) printList(infos []engine.StepInfo) {
	if len(infos) == 0 {
		fmt.Fprintln(a.Stdout, "no steps registered")
		return
	}
	for i, info := range infos {
		if i > 0 {
			fmt.Fprintln(a.Stdout)
		}
		badges := []string{string(info.Status)}
		if info.Destructive {
			badges = append(badges, "destructive")
		}
		if info.RequiresRoot {
			badges = append(badges, "requires root")
		}
		fmt.Fprintf(a.Stdout, "%s — %s [%s]\n", info.ID, info.Title, strings.Join(badges, ", "))
		fmt.Fprintf(a.Stdout, "  %s\n", info.Description)
		switch {
		case info.Error != "":
			fmt.Fprintf(a.Stdout, "  error: %s\n", info.Error)
		case info.PendingChanges > 0:
			fmt.Fprintf(a.Stdout, "  pending changes: %d\n", info.PendingChanges)
			if info.RootCommand != "" {
				fmt.Fprintf(a.Stdout, "  root command: %s\n", info.RootCommand)
			}
		default:
			fmt.Fprintln(a.Stdout, "  nothing to do")
		}
	}
}

func printActionList(w io.Writer, actions []engine.Action) {
	for _, act := range actions {
		fmt.Fprintf(w, "  - [%s] %s (%s)\n", act.Kind, act.Description, act.Target)
	}
}

func (a *App) printPlans(plans []engine.Plan) {
	if len(plans) == 0 {
		fmt.Fprintln(a.Stdout, "no steps selected")
		return
	}
	for i, p := range plans {
		if i > 0 {
			fmt.Fprintln(a.Stdout)
		}
		flags := []string{string(p.Status)}
		if p.Destructive {
			flags = append(flags, "destructive")
		}
		if p.RequiresRoot {
			flags = append(flags, "requires root")
		}
		fmt.Fprintf(a.Stdout, "%s — %s [%s]\n", p.StepID, p.Title, strings.Join(flags, ", "))
		fmt.Fprintf(a.Stdout, "  summary: %s\n", p.Summary)
		if len(p.Changes) > 0 {
			fmt.Fprintln(a.Stdout, "  changes:")
			printActionList(a.Stdout, p.Changes)
		}
		if p.RootCommand != "" {
			fmt.Fprintf(a.Stdout, "  root command: %s\n", p.RootCommand)
		}
	}
}

func (a *App) printStatus(statuses []engine.StepStatus) {
	if len(statuses) == 0 {
		fmt.Fprintln(a.Stdout, "no steps selected")
		return
	}
	for i, st := range statuses {
		if i > 0 {
			fmt.Fprintln(a.Stdout)
		}
		verifyState := "verify: ok"
		if !st.VerifyOK {
			verifyState = "verify: failed"
		}
		fmt.Fprintf(a.Stdout, "%s — %s [%s, %s]\n", st.ID, st.Title, st.Status, verifyState)
		if st.Error != "" {
			fmt.Fprintf(a.Stdout, "  error: %s\n", st.Error)
		}
		if st.PendingChanges > 0 {
			fmt.Fprintf(a.Stdout, "  pending changes: %d\n", st.PendingChanges)
			printActionList(a.Stdout, st.Changes)
		} else if st.Error == "" {
			fmt.Fprintln(a.Stdout, "  no pending changes")
		}
		if st.RootCommand != "" {
			fmt.Fprintf(a.Stdout, "  root command: %s\n", st.RootCommand)
		}
		for _, problem := range st.Problems {
			fmt.Fprintf(a.Stdout, "  problem: %s\n", problem)
		}
	}
}

func (a *App) printVerify(results []engine.VerifyResult) {
	for _, r := range results {
		if r.OK {
			fmt.Fprintf(a.Stdout, "ok - %s\n", r.StepID)
			continue
		}
		fmt.Fprintf(a.Stdout, "FAIL - %s\n", r.StepID)
		for _, problem := range r.Problems {
			fmt.Fprintf(a.Stdout, "  - %s\n", problem)
		}
	}
}

func (a *App) printApply(results []engine.ApplyResult, dryRun bool) {
	if len(results) == 0 {
		fmt.Fprintln(a.Stdout, "no steps selected")
		return
	}
	for i, r := range results {
		if i > 0 {
			fmt.Fprintln(a.Stdout)
		}
		label := r.Status
		if dryRun {
			label = "dry-run"
		}
		fmt.Fprintf(a.Stdout, "%s — %s [%s]\n", r.StepID, r.Title, label)
		if r.Message != "" {
			fmt.Fprintf(a.Stdout, "  %s\n", r.Message)
		}
		if r.Command != "" {
			fmt.Fprintf(a.Stdout, "  run: %s\n", r.Command)
		}
		switch {
		case dryRun:
			if len(r.Changes) == 0 {
				fmt.Fprintln(a.Stdout, "  no changes needed")
			} else {
				fmt.Fprintln(a.Stdout, "  would apply:")
				printActionList(a.Stdout, r.Changes)
			}
			if r.RequiresRoot && r.RootCommand != "" {
				fmt.Fprintf(a.Stdout, "  requires root: %s\n", r.RootCommand)
			} else if r.RequiresRoot {
				fmt.Fprintln(a.Stdout, "  requires root")
			}
		case len(r.Applied) > 0:
			fmt.Fprintln(a.Stdout, "  applied:")
			printActionList(a.Stdout, r.Applied)
		}
		if r.Verify != nil {
			if r.Verify.OK {
				fmt.Fprintln(a.Stdout, "  verify: ok")
			} else {
				fmt.Fprintln(a.Stdout, "  verify: failed")
				for _, problem := range r.Verify.Problems {
					fmt.Fprintf(a.Stdout, "    - %s\n", problem)
				}
			}
		}
	}
}
