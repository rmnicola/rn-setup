package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
		case r.URL.Path == "/repos/"+repo+"/releases/tags/"+rel.tag:
			assets := make([]asset, 0)
			for name := range rel.assets {
				assets = append(assets, asset{Name: name, URL: "http://" + r.Host + base + "download/" + rel.tag + "/" + name})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"assets": assets})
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
	t          *testing.T
	home       string
	installed  map[string]bool
	enabled    bool
	restartErr bool
	binaryLink string // when set, the package binary is a link to this path
	calls      []string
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
	case call == "systemctl --user restart rn-pad.service":
		if f.restartErr {
			return engine.CmdResult{ExitCode: 1, Stderr: "no bus"}, nil
		}
		return engine.CmdResult{}, nil
	case name == "tar" && len(args) == 6 && args[0] == "-I" && args[1] == "zstd":
		label := filepath.Base(filepath.Dir(args[3]))
		content, err := os.ReadFile(args[3])
		if err != nil {
			return engine.CmdResult{}, err
		}
		bin := filepath.Join(args[5], "usr/bin", label)
		if f.binaryLink != "" {
			writeFile(f.t, filepath.Join(args[5], "usr/bin/other"), "x", 0o755)
			return engine.CmdResult{}, os.Symlink(f.binaryLink, bin)
		}
		writeFile(f.t, bin, "bin:"+string(content), 0o755)
		writeFile(f.t, filepath.Join(args[5], "usr/share/applications", label+".desktop"), "desktop", 0o644)
		writeFile(f.t, filepath.Join(args[5], "usr/share/icons/hicolor", label+".png"), "icon", 0o644)
		return engine.CmdResult{}, nil
	case name == "cp":
		if !strings.HasPrefix(args[len(args)-1], f.home) {
			return engine.CmdResult{}, errors.New("cp outside the test home: " + call)
		}
		return engine.CmdResult{}, exec.Command(name, args...).Run()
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

const (
	yapPkg = "yapfast-0.5-1-x86_64.pkg.tar.zst"
	zapPkg = "zapfast-0.22-1-x86_64.pkg.tar.zst"
)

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
		"yapfast/yapfast": {tag: "v0.5", assets: map[string]string{
			yapPkg: "yap", "SHA256SUMS.txt": sum("yap") + "  " + yapPkg + "\n",
		}},
		"crmne/zapfast": {tag: "v0.22", assets: map[string]string{
			zapPkg: "zap", "zapfast-0.22-1-aarch64.pkg.tar.zst": "arm",
			"packaging-checksums.txt": sum("other") + "  other.tar.xz\n",
			"checksums.txt":           sum("zap") + " *" + zapPkg + "\n",
		}},
		quillRepo: {tag: "v2026.1.1", assets: map[string]string{
			quillAsset: quillBundleContent,
		}},
	}}
	f.server = httptest.NewServer(f.github)
	t.Cleanup(f.server.Close)
	f.runner = &fakeRunner{t: t, home: home, installed: map[string]bool{SuperwhisperPackage: true, FirefoxPackage: true, KodiPackage: true, KodiJoystickPackage: true, EvolutionPackage: true, ICalendarPackage: true, RecurringPackage: true, ControllerPackage: true, TorrentPackage: true}}
	f.step = NewWithConfig(Config{HTTPClient: f.server.Client(), GitHubURL: f.server.URL, GitHubAPIURL: f.server.URL, QuillSiteURL: f.server.URL + "/data"})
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
	writeFile(t, filepath.Join(f.home, CacheRelative, "yapfast/old.pkg.tar.zst"), "stale", 0o644)
	res := f.mustApply()
	if res.Status != "applied" || len(res.Applied) != 4 || strings.Contains(res.Message, "warning") {
		t.Fatalf("unexpected result: %+v", res)
	}
	if readFile(t, f.bin("rn-pad")) != "rn-pad v1" || readFile(t, f.bin("yapfast")) != "bin:yap" || readFile(t, f.bin("zapfast")) != "bin:zap" || readFile(t, f.bin("quill")) != "bin:"+quillBundleContent {
		t.Fatal("unexpected installed binaries")
	}
	if got := readFile(t, markerPath(f.env, "quill")); got != "v2026.1.1\n" {
		t.Fatalf("quill marker = %q", got)
	}
	if f.runner.count("omarchy-themed-icons") != 1 {
		t.Fatalf("themed icons must run once after quill install.sh, calls = %v", f.runner.calls)
	}
	for _, path := range []string{".local/share/applications/yapfast.desktop", ".local/share/icons/hicolor/zapfast.png"} {
		readFile(t, filepath.Join(f.home, path))
	}
	if got := readFile(t, markerPath(f.env, "zapfast")); got != "v0.22\n" {
		t.Fatalf("marker = %q", got)
	}
	left, _ := filepath.Glob(filepath.Join(f.home, CacheRelative, "yapfast/*"))
	if len(left) != 1 || filepath.Base(left[0]) != yapPkg {
		t.Fatalf("cache = %v", left)
	}

	res = f.mustApply()
	if res.Status != "satisfied" || f.github.downloads(yapPkg) != 1 || f.github.downloads(rnPadAsset) != 1 || f.github.downloads(quillAsset) != 1 {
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
	if v.OK || len(v.Problems) != 15 {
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
	want := []string{"pacman", "-S", "--noconfirm", "--needed", "--", SuperwhisperPackage, FirefoxPackage, KodiPackage, KodiJoystickPackage, EvolutionPackage, ICalendarPackage, RecurringPackage, ControllerPackage, TorrentPackage}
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
	f.mustApply()
	if f.runner.count("omarchy ") != 1 {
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
	for name, tc := range map[string]struct{ checksum, want string }{
		"mismatch": {sum("tampered") + "  " + rnPadAsset, "sha256 mismatch"},
		"no entry": {"not a checksum", "has no entry"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.github.releases[rnPadRepo].assets[rnPadAsset+".sha256"] = tc.checksum
			writeFile(t, f.bin("rn-pad"), "rn-pad v0", 0o755)
			_, err := f.apply()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("apply error = %v", err)
			}
			if readFile(t, f.bin("rn-pad")) != "rn-pad v0" {
				t.Fatal("installed binary changed")
			}
		})
	}
}

func TestReleaseChecksumPolicy(t *testing.T) {
	for name, tc := range map[string]struct{ checksums, want string }{
		"mismatch": {sum("tampered") + "  " + yapPkg, "sha256 mismatch"},
		"no entry": {sum("yap") + "  other.zip", "has no entry for " + yapPkg},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.github.releases["yapfast/yapfast"].assets["SHA256SUMS.txt"] = tc.checksums
			_, err := f.apply()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("apply error = %v", err)
			}
			if isExecutable(f.bin("yapfast")) || f.runner.count("tar ") != 0 {
				t.Fatal("unverified package must not be extracted")
			}
			if _, err := os.Stat(markerPath(f.env, "yapfast")); !os.IsNotExist(err) {
				t.Fatal("marker written after failure")
			}
		})
	}
	t.Run("not published", func(t *testing.T) {
		f := newFixture(t)
		delete(f.github.releases["yapfast/yapfast"].assets, "SHA256SUMS.txt")
		res := f.mustApply()
		if !strings.Contains(res.Message, "warning: yapfast v0.5 publishes no checksum file") {
			t.Fatalf("message = %q", res.Message)
		}
	})
}

func TestReleaseMarkerDecidesUpdate(t *testing.T) {
	f := newFixture(t)
	f.mustApply()
	f.github.releases["yapfast/yapfast"].tag = "v0.6"
	p := f.plan()
	if len(p.Changes) != 1 || !strings.Contains(p.Changes[0].Description, "yapfast v0.6") {
		t.Fatalf("new tag plan = %+v", p.Changes)
	}
	f.mustApply()
	if err := os.Remove(f.bin("zapfast")); err != nil {
		t.Fatal(err)
	}
	if p := f.plan(); len(p.Changes) != 1 || !has(p.Changes, "release_install", "zapfast") {
		t.Fatalf("missing binary plan = %+v", p.Changes)
	}
}

func TestPackageBinaryLinkingToHostIsRejected(t *testing.T) {
	f := newFixture(t)
	f.runner.binaryLink = "/bin/sh"
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "links outside the package") {
		t.Fatalf("apply error = %v", err)
	}
	if isExecutable(f.bin("yapfast")) {
		t.Fatal("host file installed")
	}
}

func TestOfflinePlanIsPendingAndApplyFails(t *testing.T) {
	f := newFixture(t)
	f.mustApply()
	f.server.Close()
	p := f.plan()
	if len(p.Changes) != 4 || !strings.Contains(p.Changes[0].Description, "could not be determined") {
		t.Fatalf("offline plan = %+v", p.Changes)
	}
	if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "look up latest release") {
		t.Fatalf("offline apply error = %v", err)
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
