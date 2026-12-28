package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rmnicola/rn-setup/internal/engine"
)

func sum(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

type release struct {
	tag    string
	assets map[string]string
}

// fakeGitHub serves the latest-release redirect, asset downloads and the
// release API for a fixed set of repositories.
type fakeGitHub struct {
	releases  map[string]*release
	requests  []string
	quillSums string // when set, served at /data/sums/<tag>.txt instead of the default
}

const quillBundleContent = "quill-bundle"

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.requests = append(g.requests, r.Method+" "+r.URL.Path)
	if r.URL.Path == "/data/release-tag.txt" {
		_, _ = w.Write([]byte("v2026.1.1\n"))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/data/sums/") {
		sums := g.quillSums
		if sums == "" {
			sums = sum(quillBundleContent) + "  " + quillAsset + "\n"
		}
		_, _ = w.Write([]byte(sums))
		return
	}
	for repo, rel := range g.releases {
		base := "/" + repo + "/releases/"
		switch {
		case r.URL.Path == base+"latest":
			http.Redirect(w, r, base+"tag/"+rel.tag, http.StatusFound)
			return
		case strings.HasPrefix(r.URL.Path, base+"download/"+rel.tag+"/"):
			if content, ok := rel.assets[strings.TrimPrefix(r.URL.Path, base+"download/"+rel.tag+"/")]; ok {
				_, _ = w.Write([]byte(content))
				return
			}
		}
	}
	http.NotFound(w, r)
}

func (g *fakeGitHub) downloads(name string) int {
	n := 0
	for _, r := range g.requests {
		if strings.HasSuffix(r, "/"+name) {
			n++
		}
	}
	return n
}

type fakeRunner struct {
	t               *testing.T
	home            string
	installed       map[string]bool
	enabled         bool
	openCodeEnabled bool
	restartErr      bool
	aurFails        bool
	version         string // what `rn-pad --version` prints; empty when it cannot tell
	calls           []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (engine.CmdResult, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	switch {
	case strings.HasPrefix(call, "pacman -Q "):
		if f.installed[args[1]] {
			return engine.CmdResult{Stdout: args[1] + " 1-1\n"}, nil
		}
		return engine.CmdResult{ExitCode: 1}, nil
	case strings.HasPrefix(call, "pacman -S --noconfirm --needed -- "):
		for _, pkg := range args[4:] {
			f.installed[pkg] = true
		}
		return engine.CmdResult{}, nil
	case strings.HasPrefix(call, "omarchy pkg aur add "):
		if f.aurFails {
			return engine.CmdResult{ExitCode: 1}, nil
		}
		for _, pkg := range args[3:] {
			f.installed[pkg] = true
		}
		return engine.CmdResult{}, nil
	case strings.HasSuffix(call, "/rn-pad --version"):
		if f.version == "" {
			return engine.CmdResult{ExitCode: 2, Stderr: "unexpected argument"}, nil
		}
		return engine.CmdResult{Stdout: "rn-pad " + f.version + "\n"}, nil
	case strings.HasSuffix(call, "/quill --quit"):
		return engine.CmdResult{}, nil
	case name == "omarchy-themed-icons":
		return engine.CmdResult{}, nil
	case call == "omarchy install dictation superwhisper --background":
		writeFile(f.t, filepath.Join(f.home, DictationRelative), "superwhisper\n", 0o644)
		return engine.CmdResult{}, nil
	case call == "systemctl --user is-enabled rn-pad.service":
		if f.enabled {
			return engine.CmdResult{Stdout: "enabled\n"}, nil
		}
		return engine.CmdResult{Stdout: "linked\n", ExitCode: 1}, nil
	case call == "systemctl --user enable rn-pad.service":
		f.enabled = true
		return engine.CmdResult{}, nil
	case call == "systemctl --user is-enabled opencode.service":
		if f.openCodeEnabled {
			return engine.CmdResult{Stdout: "enabled\n"}, nil
		}
		return engine.CmdResult{Stdout: "linked\n", ExitCode: 1}, nil
	case call == "systemctl --user enable opencode.service":
		f.openCodeEnabled = true
		return engine.CmdResult{}, nil
	case call == "systemctl --user restart rn-pad.service":
		if f.restartErr {
			return engine.CmdResult{ExitCode: 1, Stderr: "no bus"}, nil
		}
		return engine.CmdResult{}, nil
	case name == "tar" && len(args) == 4 && args[0] == "-xzf":
		content, err := os.ReadFile(args[1])
		if err != nil {
			return engine.CmdResult{}, err
		}
		pkg := filepath.Join(args[3], quillPkgDir)
		writeFile(f.t, filepath.Join(pkg, quillLabel), "bin:"+string(content), 0o755)
		writeFile(f.t, filepath.Join(pkg, "install.sh"), `#!/bin/sh
set -eu
prefix=$1
here=$(dirname $0)
mkdir -p $prefix/opt/quill $prefix/bin $prefix/share/applications
cp -a $here/. $prefix/opt/quill/
ln -sf $prefix/opt/quill/quill $prefix/bin/quill
printf desktop > $prefix/share/applications/org.shinycake.quill.desktop
`, 0o755)
		writeFile(f.t, filepath.Join(pkg, "share/applications/org.shinycake.quill.desktop"), "Exec=quill %u\n", 0o644)
		return engine.CmdResult{}, nil
	case name == "bash":
		if !strings.HasPrefix(args[len(args)-1], f.home) {
			return engine.CmdResult{}, errors.New("installer prefix outside the test home: " + call)
		}
		return engine.CmdResult{}, exec.Command(name, args...).Run()
	}
	return engine.CmdResult{}, fmt.Errorf("unexpected command: %s", call)
}

func (f *fakeRunner) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type fixture struct {
	t      *testing.T
	home   string
	github *fakeGitHub
	server *httptest.Server
	runner *fakeRunner
	step   *Step
	env    *engine.Env
}

// newFixture returns a machine where all packages are installed and
// dictation is selected, but no release app is present.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	f := &fixture{t: t, home: home}
	f.github = &fakeGitHub{releases: map[string]*release{
		rnPadRepo: {tag: "v1", assets: map[string]string{
			rnPadAsset: "rn-pad v1", rnPadAsset + ".sha256": sum("rn-pad v1") + "  " + rnPadAsset + "\n",
		}},
		quillRepo: {tag: "v2026.1.1", assets: map[string]string{
			quillAsset: quillBundleContent,
		}},
	}}
	f.server = httptest.NewServer(f.github)
	t.Cleanup(f.server.Close)
	f.runner = &fakeRunner{t: t, home: home, installed: map[string]bool{SuperwhisperPackage: true, FirefoxPackage: true, KodiPackage: true, KodiJoystickPackage: true, EvolutionPackage: true, ICalendarPackage: true, RecurringPackage: true, ControllerPackage: true, TorrentPackage: true, ZshPackage: true, ZshHighlightPackage: true, ZshCompletionsPackage: true, "yapfast-bin": true, "zapfast-bin": true}}
	f.step = NewWithConfig(Config{HTTPClient: f.server.Client(), GitHubURL: f.server.URL, QuillSiteURL: f.server.URL + "/data"})
	f.env = &engine.Env{Home: home, Runner: f.runner}
	writeFile(t, filepath.Join(home, DictationRelative), "superwhisper\n", 0o644)
	return f
}

func (f *fixture) apply() (engine.ApplyResult, error) {
	return engine.New(f.env, f.step).ApplyStep(context.Background(), f.step, engine.ApplyOptions{})
}

func (f *fixture) mustApply() engine.ApplyResult {
	f.t.Helper()
	res, err := f.apply()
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

func (f *fixture) bin(name string) string { return filepath.Join(f.home, ".local/bin", name) }

func (f *fixture) addService() {
	writeFile(f.t, filepath.Join(f.home, ".config/systemd/user", rnPadService), "[Service]\n", 0o644)
}

func (f *fixture) addOpenCodeService() {
	writeFile(f.t, filepath.Join(f.home, ".config/systemd/user", openCodeService), "[Service]\n", 0o644)
}

func has(actions []engine.Action, kind, targetSuffix string) bool {
	for _, a := range actions {
		if a.Kind == kind && strings.HasSuffix(a.Target, targetSuffix) {
			return true
		}
	}
	return false
}

func TestFullApplyThenIdempotent(t *testing.T) {
	f := newFixture(t)
	writeFile(t, filepath.Join(f.home, CacheRelative, "quill/old.tar.gz"), "stale", 0o644)
	res := f.mustApply()
	if res.Status != "applied" || len(res.Applied) != 2 || strings.Contains(res.Message, "warning") {
		t.Fatalf("unexpected result: %+v", res)
	}
	if readFile(t, f.bin("rn-pad")) != "rn-pad v1" || readFile(t, f.bin("quill")) != "bin:"+quillBundleContent {
		t.Fatal("unexpected installed binaries")
	}
	if got := readFile(t, markerPath(f.env, "quill")); got != "v2026.1.1\n" {
		t.Fatalf("quill marker = %q", got)
	}
	if f.runner.count("omarchy-themed-icons") != 1 {
		t.Fatalf("themed icons must run once after quill install.sh, calls = %v", f.runner.calls)
	}
	left, _ := filepath.Glob(filepath.Join(f.home, CacheRelative, "quill/*"))
	if len(left) != 1 || filepath.Base(left[0]) != quillAsset {
		t.Fatalf("cache = %v", left)
	}

	res = f.mustApply()
	if res.Status != "satisfied" || f.github.downloads(rnPadAsset) != 1 || f.github.downloads(quillAsset) != 1 {
		t.Fatalf("second run = %+v, requests %v", res, f.github.requests)
	}
}

func TestPlanAndVerifyAreReadOnly(t *testing.T) {
	f := newFixture(t)
	f.runner.installed = map[string]bool{}
	if err := os.Remove(filepath.Join(f.home, DictationRelative)); err != nil {
		t.Fatal(err)
	}
	f.addService()
	snapshot := func() []string {
		var out []string
		_ = filepath.WalkDir(f.home, func(path string, _ os.DirEntry, _ error) error {
			out = append(out, path)
			return nil
		})
		return out
	}
	before := snapshot()
	f.plan()
	requests := len(f.github.requests)
	v, err := f.step.Verify(context.Background(), f.env)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.github.requests) != requests {
		t.Fatal("verify must not use the network")
	}
	if v.OK || len(v.Problems) != 18 {
		t.Fatalf("verify = %+v", v)
	}
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("plan/verify changed the home directory")
	}
	if len(f.runner.calls) != f.runner.count("pacman -Q ")+f.runner.count("systemctl --user is-enabled") {
		t.Fatalf("mutating command run: %v", f.runner.calls)
	}
}

func TestPackagesShareOneAuthorizationThenFinishAsUser(t *testing.T) {
	f := newFixture(t)
	f.runner.installed = map[string]bool{}
	if err := os.Remove(filepath.Join(f.home, DictationRelative)); err != nil {
		t.Fatal(err)
	}
	p := f.plan()
	want := []string{"pacman", "-S", "--noconfirm", "--needed", "--", SuperwhisperPackage, FirefoxPackage, KodiPackage, KodiJoystickPackage, EvolutionPackage, ICalendarPackage, RecurringPackage, ControllerPackage, TorrentPackage, ZshPackage, ZshHighlightPackage, ZshCompletionsPackage}
	if !p.RequiresRoot || !reflect.DeepEqual(p.RootArgv, want) {
		t.Fatalf("plan = %+v", p)
	}
	if !has(p.Changes, "dictation_setup", "superwhisper") {
		t.Fatalf("changes = %+v", p.Changes)
	}

	_, err := f.apply()
	var root *engine.RootRequiredError
	if !errors.As(err, &root) || root.Command() != "sudo "+strings.Join(want, " ") {
		t.Fatalf("apply error = %v", err)
	}
	if _, err := f.step.Apply(context.Background(), f.env, p); !errors.As(err, &root) {
		t.Fatalf("direct apply error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".local")); !os.IsNotExist(err) {
		t.Fatal("root_required must precede every other change")
	}

	if _, err := f.runner.Run(context.Background(), want[0], want[1:]...); err != nil {
		t.Fatal(err)
	}
	if p := f.plan(); p.RequiresRoot || len(p.RootArgv) != 0 {
		t.Fatalf("plan after the root command = %+v", p)
	}
	f.env.Interactive = true
	f.mustApply()
	if f.runner.count("omarchy install") != 1 || f.runner.count("omarchy pkg aur add") != 1 {
		t.Fatalf("calls = %v", f.runner.calls)
	}
}

func TestSuperwhisperSatisfiedAndWrongBackend(t *testing.T) {
	f := newFixture(t)
	if p := f.plan(); has(p.Changes, "dictation_setup", "") || has(p.Changes, "package_install", "") {
		t.Fatalf("satisfied plan = %+v", p)
	}
	writeFile(t, filepath.Join(f.home, DictationRelative), "voxtype\n", 0o644)
	p := f.plan()
	if !has(p.Changes, "dictation_setup", "") || p.RequiresRoot {
		t.Fatalf("wrong-backend plan = %+v", p)
	}
}

func TestRootApplyInstallsOnlyPackages(t *testing.T) {
	f := newFixture(t)
	f.runner.installed = map[string]bool{SuperwhisperPackage: true}
	f.env.IsRoot = true
	_, err := f.apply()
	if err == nil || !strings.Contains(err.Error(), "normal user") {
		t.Fatalf("root apply error = %v", err)
	}
	if !f.runner.installed[FirefoxPackage] {
		t.Fatal("root apply must install the package")
	}
	if _, err := os.Stat(filepath.Join(f.home, ".local")); !os.IsNotExist(err) {
		t.Fatal("root apply must not touch the user's files")
	}
}

func TestRnPadMatchSkipsAndEnablesWithoutRestart(t *testing.T) {
	f := newFixture(t)
	f.addService()
	writeFile(t, f.bin("rn-pad"), "rn-pad v1", 0o755)
	p := f.plan()
	if has(p.Changes, "release_install", "rn-pad") || has(p.Changes, "service_restart", "") || !has(p.Changes, "service_enable", "") {
		t.Fatalf("plan = %+v", p.Changes)
	}
	f.mustApply()
	if f.github.downloads(rnPadAsset) != 0 || f.runner.count("systemctl --user restart") != 0 || !f.runner.enabled {
		t.Fatalf("calls = %v, requests = %v", f.runner.calls, f.github.requests)
	}
}

func TestRnPadOutdatedIsReplacedAndRestarted(t *testing.T) {
	f := newFixture(t)
	f.addService()
	f.runner.enabled = true
	writeFile(t, f.bin("rn-pad"), "rn-pad v0", 0o755)
	f.mustApply()
	if readFile(t, f.bin("rn-pad")) != "rn-pad v1" {
		t.Fatal("rn-pad not updated")
	}
	if f.runner.count("systemctl --user restart") != 1 || f.runner.count("systemctl --user enable ") != 0 {
		t.Fatalf("calls = %v", f.runner.calls)
	}
}

func TestRnPadLocalBuildIsKeptUntilANewerRelease(t *testing.T) {
	for _, tc := range []struct {
		version, tag string
		kept         bool
	}{
		{"1.2.0", "v1.2.0", true}, {"1.10.0", "v1.9.9", true},
		{"1.2.0", "v1.3.0", false}, {"1.9.9", "v1.10.0", false}, {"", "v1.2.0", false}, {"odd", "v1.2.0", false},
	} {
		f := newFixture(t)
		f.github.releases[rnPadRepo].tag = tc.tag
		f.runner.version = tc.version
		writeFile(t, f.bin("rn-pad"), "local build", 0o755)
		p := f.plan()
		if has(p.Changes, "release_install", "/rn-pad") == tc.kept || strings.Contains(p.Summary, "kept the local rn-pad") != tc.kept {
			t.Fatalf("%+v: plan = %+v", tc, p)
		}
		f.mustApply()
		if (readFile(t, f.bin("rn-pad")) == "local build") != tc.kept {
			t.Fatalf("%+v: kept is wrong", tc)
		}
	}
}

func TestOneBrokenReleaseDoesNotHoldBackTheOthers(t *testing.T) {
	f := newFixture(t)
	delete(f.github.releases, rnPadRepo)
	delete(f.runner.installed, "zapfast-bin")
	f.env.Interactive = true
	out, err := f.step.Apply(context.Background(), f.env, engine.Plan{})
	if err != nil {
		t.Fatalf("a lookup failure must warn, not fail the step: %v", err)
	}
	if !strings.Contains(out.Message, "warning: could not determine the latest rn-pad release") {
		t.Fatalf("outcome = %+v, want the lookup warning", out)
	}
	if !isExecutable(f.bin("quill")) {
		t.Error("quill was not installed")
	}
	if !f.runner.installed["zapfast-bin"] {
		t.Error("the AUR install was held back by the rn-pad lookup failure")
	}
}

func TestOpenCodeServiceIsEnabledAndVerified(t *testing.T) {
	f := newFixture(t)
	if p := f.plan(); has(p.Changes, "service_enable", openCodeService) {
		t.Fatalf("without the linked unit there is nothing to enable: %+v", p.Changes)
	}
	f.addOpenCodeService()
	if p := f.plan(); !has(p.Changes, "service_enable", openCodeService) {
		t.Fatalf("linked but disabled opencode.service must be planned: %+v", p.Changes)
	}
	if v, err := f.step.Verify(context.Background(), f.env); err != nil || v.OK || !strings.Contains(strings.Join(v.Problems, "\n"), "user service not enabled: "+openCodeService) {
		t.Fatalf("verify must flag the disabled service: %+v, %v", v, err)
	}
	f.mustApply()
	if !f.runner.openCodeEnabled || f.runner.count("systemctl --user enable opencode.service") != 1 {
		t.Fatalf("opencode.service must be enabled once: %v", f.runner.calls)
	}
	if p := f.plan(); has(p.Changes, "service_enable", openCodeService) {
		t.Fatalf("enabled opencode.service must leave the plan: %+v", p.Changes)
	}
}

func TestRnPadRestartFailureIsAWarning(t *testing.T) {
	f := newFixture(t)
	f.addService()
	f.runner.restartErr = true
	res := f.mustApply()
	if !strings.Contains(res.Message, "warning: could not restart rn-pad.service") || has(res.Applied, "service_restart", "") {
		t.Fatalf("result = %+v", res)
	}
}

func TestRnPadChecksumFailuresKeepInstalledBinary(t *testing.T) {
	t.Run("downloaded mismatch is an error", func(t *testing.T) {
		f := newFixture(t)
		f.github.releases[rnPadRepo].assets[rnPadAsset+".sha256"] = sum("tampered") + "  " + rnPadAsset
		writeFile(t, f.bin("rn-pad"), "rn-pad v0", 0o755)
		_, err := f.apply()
		if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("apply error = %v", err)
		}
		if readFile(t, f.bin("rn-pad")) != "rn-pad v0" {
			t.Fatal("installed binary changed")
		}
	})

	t.Run("checksum metadata without entry is a lookup warning", func(t *testing.T) {
		f := newFixture(t)
		f.github.releases[rnPadRepo].assets[rnPadAsset+".sha256"] = "not a checksum"
		writeFile(t, f.bin("rn-pad"), "rn-pad v0", 0o755)
		out, err := f.step.Apply(context.Background(), f.env, engine.Plan{})
		if err != nil {
			t.Fatalf("apply error = %v", err)
		}
		if !strings.Contains(out.Message, "warning: could not determine the latest rn-pad release") || !strings.Contains(out.Message, "has no entry") {
			t.Fatalf("outcome = %+v, want the lookup warning", out)
		}
		if readFile(t, f.bin("rn-pad")) != "rn-pad v0" {
			t.Fatal("installed binary changed")
		}
		if f.github.downloads(rnPadAsset) != 0 {
			t.Fatal("the asset must not be downloaded without a checksum entry")
		}
	})
}

func TestAURPackagesNeedATerminalAndComeLast(t *testing.T) {
	f := newFixture(t)
	delete(f.runner.installed, "zapfast-bin")
	if p := f.plan(); !has(p.Changes, "aur_install", "zapfast-bin") || has(p.Changes, "aur_install", "yapfast-bin") || p.RequiresRoot {
		t.Fatalf("plan = %+v", p)
	}
	_, err := f.apply()
	var manual *engine.ManualRequiredError
	if !errors.As(err, &manual) || manual.Command() != "omarchy pkg aur add zapfast-bin" {
		t.Fatalf("err = %v", err)
	}
	if f.runner.count("omarchy pkg") != 0 || !isExecutable(f.bin("rn-pad")) || !isExecutable(f.bin("quill")) {
		t.Fatalf("the other applications must be installed without a prompt: %v", f.runner.calls)
	}

	f.env.Interactive = true
	f.runner.aurFails = true
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "missing: zapfast-bin") {
		t.Fatalf("err = %v", err)
	}
	f.runner.aurFails = false
	if res := f.mustApply(); !has(res.Applied, "aur_install", "zapfast-bin") {
		t.Fatalf("applied = %+v", res.Applied)
	}
	if res := f.mustApply(); res.Status != "satisfied" {
		t.Fatalf("second run = %+v", res)
	}
}

func TestDictationWithoutTerminalIsManualRequired(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.home, DictationRelative)); err != nil {
		t.Fatal(err)
	}
	delete(f.runner.installed, "zapfast-bin")
	_, err := f.apply()
	var manual *engine.ManualRequiredError
	if !errors.As(err, &manual) || manual.Command() != "omarchy install dictation superwhisper --background" {
		t.Fatalf("err = %v, want manual_required with the dictation command", err)
	}
	if f.runner.count("omarchy install") != 0 {
		t.Fatalf("dictation installer ran without a terminal: %v", f.runner.calls)
	}
	if !isExecutable(f.bin("rn-pad")) || !isExecutable(f.bin("quill")) {
		t.Fatalf("manual dictation must not hold back the other applications: %v", f.runner.calls)
	}

	f.env.Interactive = true
	f.mustApply()
	if f.runner.count("omarchy install") != 1 || !f.runner.installed["zapfast-bin"] {
		t.Fatalf("interactive rerun must finish dictation and AUR: %v", f.runner.calls)
	}
}

func TestOfflinePlanIsPendingAndApplyWarns(t *testing.T) {
	f := newFixture(t)
	f.mustApply()
	f.server.Close()
	p := f.plan()
	if len(p.Changes) != 2 || !strings.Contains(p.Changes[0].Description, "could not be determined") {
		t.Fatalf("offline plan = %+v", p.Changes)
	}
	// Both binaries are installed, so failed lookups are per-app warnings:
	// apply succeeds (verify passes on the installed binaries).
	res := f.mustApply()
	if !strings.Contains(res.Message, "warning: could not determine the latest rn-pad release") || !strings.Contains(res.Message, "warning: could not determine the latest quill release") {
		t.Fatalf("offline apply = %+v, want both lookup warnings", res)
	}
	v, err := f.step.Verify(context.Background(), f.env)
	if err != nil || !v.OK {
		t.Fatalf("offline verify = %+v, %v", v, err)
	}
}

func TestQuillChecksumMismatchKeepsInstalledBinary(t *testing.T) {
	f := newFixture(t)
	f.github.quillSums = sum("tampered") + "  " + quillAsset + "\n"
	writeFile(t, f.bin(quillLabel), "old", 0o755)
	_, err := f.apply()
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("apply error = %v", err)
	}
	if readFile(t, f.bin(quillLabel)) != "old" {
		t.Fatal("installed binary changed")
	}
	if f.runner.count("tar -xzf") != 0 {
		t.Fatalf("unverified bundle must not be extracted: %v", f.runner.calls)
	}
	if _, err := os.Stat(markerPath(f.env, quillLabel)); !os.IsNotExist(err) {
		t.Fatal("marker written after failure")
	}
}
