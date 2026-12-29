package links

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rmnicola/rn-setup/internal/engine"
)

type fixture struct {
	t        *testing.T
	home     string
	dotfiles string
	step     *Step
	env      *engine.Env
}

func newFixture(t *testing.T, manifest string) *fixture {
	t.Helper()
	t.Setenv(DotfilesEnv, "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, home: filepath.Join(root, "home"), dotfiles: filepath.Join(root, "dotfiles")}
	f.write(filepath.Join(f.dotfiles, ManifestName), manifest)
	f.write(filepath.Join(f.dotfiles, "config/foot/foot.ini"), "versioned foot")
	f.write(filepath.Join(f.dotfiles, "config/zsh/.zshrc"), "versioned zsh")
	f.write(filepath.Join(f.dotfiles, "config/omarchy/shell.json"), "{\"seed\":true}\n")
	f.write(filepath.Join(f.dotfiles, "config/omarchy-plume/settings.json"), "{\"plume\":true}\n")
	f.write(filepath.Join(f.dotfiles, "config/omarchy-plume/looks.json"), "{\"looks\":true}\n")
	f.write(filepath.Join(f.dotfiles, "config/omarchy-todoist/views.json"), "{\"views\":true}\n")
	f.write(filepath.Join(f.dotfiles, "config/rn-pad-tv/config.json"), "{\"tv\":true}\n")
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	f.step = NewWithConfig(Config{
		DotfilesDir: f.dotfiles,
		Now:         func() time.Time { return time.Date(2026, 12, 22, 10, 11, 12, 0, time.UTC) },
	})
	f.env = &engine.Env{Home: f.home}
	return f
}

const manifest = "# comment\n\nfoot/foot.ini   .config/foot/foot.ini\n  # indented comment\nzsh\t.config/zsh\n"

func (f *fixture) write(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) apply() engine.ApplyResult {
	f.t.Helper()
	res, err := engine.New(f.env, f.step).ApplyStep(context.Background(), f.step, engine.ApplyOptions{})
	if err != nil {
		f.t.Fatalf("apply: %v", err)
	}
	return res
}

func (f *fixture) plan() engine.Plan {
	f.t.Helper()
	p, err := f.step.Plan(context.Background(), f.env)
	if err != nil {
		f.t.Fatalf("plan: %v", err)
	}
	return p
}

func (f *fixture) assertLinks() {
	f.t.Helper()
	for target, source := range map[string]string{".config/foot/foot.ini": "foot/foot.ini", ".config/zsh": "zsh"} {
		dest, err := os.Readlink(filepath.Join(f.home, target))
		if err != nil {
			f.t.Fatal(err)
		}
		if want := filepath.Join(f.dotfiles, "config", source); dest != want {
			f.t.Fatalf("%s -> %s, want %s", target, dest, want)
		}
	}
}

func kinds(actions []engine.Action) []string {
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.Kind
	}
	return out
}

func TestFreshLinkAndIdempotentRerun(t *testing.T) {
	f := newFixture(t, manifest)
	p := f.plan()
	if p.Status != engine.StatePending || p.RequiresRoot || !reflect.DeepEqual(kinds(p.Changes), []string{"link", "link", "seed_copy", "seed_copy", "seed_copy", "seed_copy", "seed_copy"}) {
		t.Fatalf("unexpected plan: %+v", p)
	}
	if entries, _ := os.ReadDir(f.home); len(entries) != 0 {
		t.Fatalf("plan mutated home: %v", entries)
	}

	if res := f.apply(); res.Status != "applied" || !res.Verify.OK {
		t.Fatalf("unexpected result: %+v", res)
	}
	f.assertLinks()

	if res := f.apply(); res.Status != "satisfied" {
		t.Fatalf("second run = %+v", res)
	}
	out, err := f.step.Apply(context.Background(), f.env, engine.Plan{})
	if err != nil || len(out.Applied) != 0 {
		t.Fatalf("direct re-apply = %+v, %v", out, err)
	}
	if _, err := os.Lstat(filepath.Join(f.home, BackupsRelative)); !os.IsNotExist(err) {
		t.Fatalf("no backup expected, got %v", err)
	}
}

func TestDryRunDoesNotMutate(t *testing.T) {
	f := newFixture(t, manifest)
	target := filepath.Join(f.home, ".config/foot/foot.ini")
	f.write(target, "mine")
	res, err := engine.New(f.env, f.step).ApplyStep(context.Background(), f.step, engine.ApplyOptions{DryRun: true})
	if err != nil || res.Status != "dry_run" {
		t.Fatalf("dry run = %+v, %v", res, err)
	}
	if f.read(target) != "mine" {
		t.Fatal("dry run changed target")
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".local")); !os.IsNotExist(err) {
		t.Fatal("dry run created backup directory")
	}
}

func TestCollisionsAreBackedUp(t *testing.T) {
	f := newFixture(t, manifest)
	f.write(filepath.Join(f.home, ".config/foot/foot.ini"), "my foot")
	f.write(filepath.Join(f.home, ".config/zsh/custom"), "my zsh")

	p := f.plan()
	if !reflect.DeepEqual(kinds(p.Changes), []string{"backup", "link", "backup", "link", "seed_copy", "seed_copy", "seed_copy", "seed_copy", "seed_copy"}) {
		t.Fatalf("unexpected changes: %+v", p.Changes)
	}
	f.apply()
	f.assertLinks()
	backups := filepath.Join(f.home, BackupsRelative, "20261222-101112")
	if got := f.read(filepath.Join(backups, ".config/foot/foot.ini")); got != "my foot" {
		t.Fatalf("file backup = %q", got)
	}
	if got := f.read(filepath.Join(backups, ".config/zsh/custom")); got != "my zsh" {
		t.Fatalf("directory backup = %q", got)
	}
}

func TestBackupNeverOverwritesEarlierBackup(t *testing.T) {
	f := newFixture(t, manifest)
	target := filepath.Join(f.home, ".config/foot/foot.ini")
	f.write(target, "first")
	f.apply()
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	f.write(target, "second")
	f.apply()
	base := filepath.Join(f.home, BackupsRelative, "20261222-101112")
	if f.read(filepath.Join(base, ".config/foot/foot.ini")) != "first" ||
		f.read(filepath.Join(base+"-1", ".config/foot/foot.ini")) != "second" {
		t.Fatal("backups from the same second must be kept apart")
	}
}

func TestWrongAndDanglingSymlinksAreReplaced(t *testing.T) {
	f := newFixture(t, manifest)
	other := filepath.Join(f.home, "other.ini")
	f.write(other, "other")
	if err := os.MkdirAll(filepath.Join(f.home, ".config/foot"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(f.home, ".config/foot/foot.ini")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/zsh", filepath.Join(f.home, ".config/zsh")); err != nil {
		t.Fatal(err)
	}
	f.apply()
	f.assertLinks()
	if f.read(other) != "other" {
		t.Fatal("old link destination must stay untouched")
	}
	dest, err := os.Readlink(filepath.Join(f.home, BackupsRelative, "20261222-101112/.config/foot/foot.ini"))
	if err != nil || dest != other {
		t.Fatalf("backup link = %q, %v", dest, err)
	}
}

func TestInvalidManifestLines(t *testing.T) {
	for name, line := range map[string]string{
		"missing target":   "foot/foot.ini",
		"extra field":      "foot/foot.ini .config/foot extra",
		"escaping target":  "foot/foot.ini ../outside",
		"absolute target":  "foot/foot.ini /etc/foot",
		"home itself":      "zsh .",
		"duplicate target": "zsh .config/foot/foot.ini",
		"nested target":    "zsh .config/foot/foot.ini/sub",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "foot/foot.ini .config/foot/foot.ini\n"+line+"\n")
			_, err := f.step.Plan(context.Background(), f.env)
			if err == nil || !strings.Contains(err.Error(), "invalid manifest line 2") {
				t.Fatalf("plan error = %v", err)
			}
			if _, err := f.step.Apply(context.Background(), f.env, engine.Plan{}); err == nil {
				t.Fatal("apply must fail")
			}
			if entries, _ := os.ReadDir(f.home); len(entries) != 0 {
				t.Fatalf("invalid manifest must not mutate home: %v", entries)
			}
		})
	}
}

func TestMissingSourceManifestAndCheckout(t *testing.T) {
	f := newFixture(t, "nope .config/nope\n")
	if _, err := f.step.Plan(context.Background(), f.env); err == nil || !strings.Contains(err.Error(), "manifest source unavailable") {
		t.Fatalf("missing source error = %v", err)
	}
	if err := os.Remove(filepath.Join(f.dotfiles, ManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.step.Plan(context.Background(), f.env); err == nil || !strings.Contains(err.Error(), "read links manifest") {
		t.Fatalf("missing manifest error = %v", err)
	}
	if _, err := New().Plan(context.Background(), f.env); err == nil || !strings.Contains(err.Error(), "Dotfiles checkout not found") {
		t.Fatalf("missing checkout error = %v", err)
	}
}

func TestParentLinkedIntoCheckoutIsRejected(t *testing.T) {
	f := newFixture(t, manifest)
	if err := os.MkdirAll(filepath.Join(f.home, ".config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.dotfiles, "config/foot"), filepath.Join(f.home, ".config/foot")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.step.Apply(context.Background(), f.env, engine.Plan{}); err == nil || !strings.Contains(err.Error(), "link into the Dotfiles checkout") {
		t.Fatalf("apply error = %v", err)
	}
	if f.read(filepath.Join(f.dotfiles, "config/foot/foot.ini")) != "versioned foot" {
		t.Fatal("versioned file changed")
	}
}

func TestDotfilesDirFromEnvironmentAndDefault(t *testing.T) {
	f := newFixture(t, manifest)
	f.step = New()
	t.Setenv(DotfilesEnv, f.dotfiles)
	if p := f.plan(); len(p.Changes) != 7 {
		t.Fatalf("env checkout plan = %+v", p)
	}
	t.Setenv(DotfilesEnv, "")
	f.write(filepath.Join(f.home, DefaultDotfilesRelative, ManifestName), "# empty\n")
	f.write(filepath.Join(f.home, DefaultDotfilesRelative, "config/omarchy/shell.json"), "{}\n")
	f.write(filepath.Join(f.home, DefaultDotfilesRelative, "config/omarchy-plume/settings.json"), "{}\n")
	f.write(filepath.Join(f.home, DefaultDotfilesRelative, "config/omarchy-plume/looks.json"), "{}\n")
	f.write(filepath.Join(f.home, DefaultDotfilesRelative, "config/omarchy-todoist/views.json"), "{}\n")
	f.write(filepath.Join(f.home, DefaultDotfilesRelative, "config/rn-pad-tv/config.json"), "{}\n")
	// Regular live seed files count as satisfied even on an empty manifest.
	f.write(filepath.Join(f.home, ".config/omarchy/shell.json"), "{}\n")
	f.write(filepath.Join(f.home, ".local/state/omarchy-plume/settings.json"), "{}\n")
	f.write(filepath.Join(f.home, ".local/state/omarchy-plume/looks.json"), "{}\n")
	f.write(filepath.Join(f.home, ".config/omarchy-todoist/views.json"), "{}\n")
	f.write(filepath.Join(f.home, ".config/rn-pad-tv/config.json"), "{}\n")
	if p := f.plan(); p.Status != engine.StateSatisfied {
		t.Fatalf("default checkout plan = %+v", p)
	}
}

func TestVerifyReportsMissingAndWrong(t *testing.T) {
	f := newFixture(t, manifest)
	f.write(filepath.Join(f.home, ".config/zsh"), "a file")
	v, err := f.step.Verify(context.Background(), f.env)
	if err != nil {
		t.Fatal(err)
	}
	if v.OK || len(v.Problems) != 7 || !strings.Contains(v.Problems[0], "link missing: ~/.config/foot/foot.ini") || !strings.Contains(v.Problems[1], "link wrong: ~/.config/zsh") || !strings.Contains(v.Problems[2], "seed missing: ~/.config/omarchy/shell.json") || !strings.Contains(v.Problems[3], "seed missing: ~/.local/state/omarchy-plume/settings.json") || !strings.Contains(v.Problems[4], "seed missing: ~/.local/state/omarchy-plume/looks.json") || !strings.Contains(v.Problems[5], "seed missing: ~/.config/omarchy-todoist/views.json") || !strings.Contains(v.Problems[6], "seed missing: ~/.config/rn-pad-tv/config.json") {
		t.Fatalf("verify = %+v", v)
	}
	f.apply()
	if v, err = f.step.Verify(context.Background(), f.env); err != nil || !v.OK {
		t.Fatalf("verify after apply = %+v, %v", v, err)
	}
}

func TestPlumeSeedsCopiedOnlyWhenAbsent(t *testing.T) {
	f := newFixture(t, manifest)
	settings := filepath.Join(f.home, ".local/state/omarchy-plume/settings.json")
	looks := filepath.Join(f.home, ".local/state/omarchy-plume/looks.json")
	f.apply()
	if got := f.read(settings); got != "{\"plume\":true}\n" {
		t.Fatalf("plume settings seed = %q", got)
	}
	if got := f.read(looks); got != "{\"looks\":true}\n" {
		t.Fatalf("plume looks seed = %q", got)
	}
	// The live state dir belongs to Plume: edits are kept, never reseeded.
	f.write(settings, "{\"edited\":true}\n")
	if res := f.apply(); res.Status != "satisfied" {
		t.Fatalf("re-apply = %+v, want satisfied", res)
	}
	if got := f.read(settings); !strings.Contains(got, "edited") {
		t.Fatalf("live plume settings overwritten: %q", got)
	}
}

func TestTodoistAndTVSeedsCopiedOnlyWhenAbsent(t *testing.T) {
	f := newFixture(t, manifest)
	views := filepath.Join(f.home, ".config/omarchy-todoist/views.json")
	tv := filepath.Join(f.home, ".config/rn-pad-tv/config.json")
	f.apply()
	if got := f.read(views); got != "{\"views\":true}\n" {
		t.Fatalf("todoist views seed = %q", got)
	}
	if got := f.read(tv); got != "{\"tv\":true}\n" {
		t.Fatalf("rn-pad-tv seed = %q", got)
	}
	// Both live files are written by their apps: edits are kept, never reseeded.
	f.write(views, "{\"edited\":true}\n")
	f.write(tv, "{\"host\":\"local-tv\"}\n")
	if res := f.apply(); res.Status != "satisfied" {
		t.Fatalf("re-apply = %+v, want satisfied", res)
	}
	if got := f.read(views); !strings.Contains(got, "edited") {
		t.Fatalf("live todoist views overwritten: %q", got)
	}
	if got := f.read(tv); !strings.Contains(got, "local-tv") {
		t.Fatalf("live rn-pad-tv config overwritten: %q", got)
	}
}

func TestShellSeedCopiedOnlyWhenAbsent(t *testing.T) {
	f := newFixture(t, manifest)
	target := filepath.Join(f.home, ".config/omarchy/shell.json")
	f.apply()
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		t.Fatalf("seed must be a regular copy, mode = %v, err = %v", info.Mode(), err)
	}
	if got := f.read(target); got != "{\"seed\":true}\n" {
		t.Fatalf("seed content = %q", got)
	}
	// A live writer (Gravity/bar/clock) edits the file: divergence is kept,
	// satisfies plan/verify and is never restored from the seed.
	f.write(target, "{\"edited-by-live-writer\":true}\n")
	if p := f.plan(); !reflect.DeepEqual(kinds(p.Changes), []string{}) {
		t.Fatalf("plan after live edit = %+v, want no changes", p)
	}
	if res := f.apply(); res.Status != "satisfied" {
		t.Fatalf("re-apply = %+v, want satisfied", res)
	}
	if got := f.read(target); !strings.Contains(got, "edited-by-live-writer") {
		t.Fatalf("live edit overwritten: %q", got)
	}
}

func TestShellSeedLegacySymlinkBecomesCopy(t *testing.T) {
	f := newFixture(t, manifest)
	target := filepath.Join(f.home, ".config/omarchy/shell.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(f.dotfiles, "config/omarchy/shell.json")
	if err := os.Symlink(source, target); err != nil {
		t.Fatal(err)
	}
	v, err := f.step.Verify(context.Background(), f.env)
	if err != nil || v.OK {
		t.Fatalf("legacy link must not verify ok: %+v, %v", v, err)
	}
	f.apply()
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		t.Fatalf("converted seed must be regular, mode = %v, err = %v", info.Mode(), err)
	}
	if got := f.read(target); got != "{\"seed\":true}\n" {
		t.Fatalf("converted content = %q", got)
	}
	backup := filepath.Join(f.home, BackupsRelative, "20261222-101112/.config/omarchy/shell.json")
	dest, err := os.Readlink(backup)
	if err != nil || dest != source {
		t.Fatalf("legacy link backup = %q, %v", dest, err)
	}
}

func TestSeedWrongTypeIsRefusedWithoutChanges(t *testing.T) {
	f := newFixture(t, manifest)
	target := filepath.Join(f.home, ".config/omarchy/shell.json")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	v, err := f.step.Verify(context.Background(), f.env)
	if err != nil || v.OK || !strings.Contains(strings.Join(v.Problems, "\n"), "seed target wrong") {
		t.Fatalf("verify = %+v, %v", v, err)
	}
	if _, err := f.step.Apply(context.Background(), f.env, engine.Plan{}); err == nil || !strings.Contains(err.Error(), "never overwritten silently") {
		t.Fatalf("apply error = %v", err)
	}
	if entries, _ := os.ReadDir(f.home); len(entries) != 1 || entries[0].Name() != ".config" {
		t.Fatalf("refused apply must not create links: %v", entries)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("directory target changed: %v, %v", info, err)
	}
}

func TestApplyAsRootIsRefused(t *testing.T) {
	f := newFixture(t, manifest)
	f.env.IsRoot = true
	if _, err := f.step.Apply(context.Background(), f.env, engine.Plan{}); err == nil || !strings.Contains(err.Error(), "normal user") {
		t.Fatalf("root apply error = %v", err)
	}
	if entries, _ := os.ReadDir(f.home); len(entries) != 0 {
		t.Fatalf("root apply mutated home: %v", entries)
	}
}
