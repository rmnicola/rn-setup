// Package apps implements the applications step: Superwhisper dictation,
// Firefox and its theme, rn-pad, Yapfast (Discord), ZapFast (WhatsApp),
// Kodi (Emby media center) and Quill (Telegram).
// Versions are never pinned: every install takes the latest one available.
//
// Behavior mirrors setup/modules/apps.sh in rmnicola/Dotfiles. Yapfast is
// provisional until the official Rust Discord client is generally available.
package apps

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "apps"

const (
	// SuperwhisperPackage, FirefoxPackage and KodiPackage are the pacman packages.
	SuperwhisperPackage = "superwhisper-bin"
	FirefoxPackage      = "firefox"
	KodiPackage         = "kodi-gles"
	// KodiJoystickPackage lets Kodi read game controllers.
	KodiJoystickPackage = "kodi-addon-peripheral-joystick"
	// EvolutionPackage signs in to Google and holds the calendars that the bar
	// clock shows.
	EvolutionPackage = "evolution"
	// ICalendarPackage and RecurringPackage let the calendar sync read the
	// events; without them the bar has a clock and no agenda.
	ICalendarPackage = "python-icalendar"
	RecurringPackage = "python-recurring-ical-events"
	// ControllerPackage grants the user /dev/uinput and the game controllers,
	// which rn-pad needs.
	ControllerPackage = "steam-devices"
	// TorrentPackage is the torrent client.
	TorrentPackage = "qbittorrent"
	// DictationRelative is Omarchy's dictation backend file, relative to $HOME.
	DictationRelative = ".config/omarchy/defaults/dictation"
	// MarkersRelative holds the <label>.version markers, relative to $HOME.
	MarkersRelative = ".local/state/rn-setup/apps"
	// CacheRelative is the download cache, relative to $HOME.
	CacheRelative = ".cache/rn-setup/apps"

	dictationBackend = "superwhisper"
	rnPadLabel       = "rn-pad"
	rnPadRepo        = "rmnicola/rn-pad"
	rnPadAsset       = "rn-pad-linux-x86_64"
	rnPadService     = "rn-pad.service"
)

// Packages are the pacman packages, installed under a single authorization.
var Packages = []string{SuperwhisperPackage, FirefoxPackage, KodiPackage, KodiJoystickPackage, EvolutionPackage, ICalendarPackage, RecurringPackage, ControllerPackage, TorrentPackage}

type releaseApp struct {
	label   string
	repo    string
	pattern string
}

var releaseApps = []releaseApp{
	{label: "yapfast", repo: "yapfast/yapfast", pattern: "*x86_64.pkg.tar.zst"},
	{label: "zapfast", repo: "crmne/zapfast", pattern: "zapfast-*-x86_64.pkg.tar.zst"},
}

// Config contains injectable HTTP dependencies for tests.
type Config struct {
	HTTPClient   *http.Client // default http.DefaultClient
	GitHubURL    string       // default https://github.com
	GitHubAPIURL string       // default https://api.github.com
	QuillSiteURL string       // default https://shinycake.github.io/quill/data
}

// Step is the applications step.
type Step struct {
	cfg Config
}

// New returns an apps step using GitHub.
func New() *Step { return &Step{} }

// NewWithConfig returns an apps step with injectable HTTP dependencies.
func NewWithConfig(cfg Config) *Step { return &Step{cfg: cfg} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "Install applications" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Install the latest Superwhisper dictation, Firefox (with the system light/dark theme), rn-pad, Yapfast (Discord), ZapFast (WhatsApp), Kodi (Emby media center), qBittorrent, Quill (Telegram) and Evolution (Google calendars for the bar)."
}

func installArgv(packages []string) []string {
	return append([]string{"pacman", "-S", "--noconfirm", "--needed", "--"}, packages...)
}

func binPath(env *engine.Env, name string) string {
	return filepath.Join(env.Home, ".local", "bin", name)
}

func cacheDir(env *engine.Env, label string) string {
	return filepath.Join(env.Home, filepath.FromSlash(CacheRelative), label)
}

func markerPath(env *engine.Env, label string) string {
	return filepath.Join(env.Home, filepath.FromSlash(MarkersRelative), label+".version")
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// readTrimmed returns "" for a missing file.
func readTrimmed(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

func run(ctx context.Context, env *engine.Env, argv ...string) error {
	command := engine.ShellJoin(argv)
	env.Log("running %s", command)
	res, err := env.Runner.Run(ctx, argv[0], argv[1:]...)
	if err != nil {
		return fmt.Errorf("running %s: %w", command, err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		return fmt.Errorf("%s exited with status %d: %s", command, res.ExitCode, detail)
	}
	return nil
}

func missingPackages(ctx context.Context, env *engine.Env) ([]string, error) {
	missing := make([]string, 0, len(Packages))
	for _, pkg := range Packages {
		res, err := env.Runner.Run(ctx, "pacman", "-Q", pkg)
		if err != nil {
			return nil, fmt.Errorf("checking package %s with pacman: %w", pkg, err)
		}
		if res.ExitCode != 0 {
			missing = append(missing, pkg)
		}
	}
	return missing, nil
}

func dictationSelected(env *engine.Env) (bool, error) {
	backend, err := readTrimmed(filepath.Join(env.Home, filepath.FromSlash(DictationRelative)))
	if err != nil {
		return false, fmt.Errorf("read dictation backend: %w", err)
	}
	return backend == dictationBackend, nil
}

// serviceNeedsEnable reports whether the linked rn-pad unit exists but is not
// enabled. Without a unit there is nothing to manage.
func serviceNeedsEnable(ctx context.Context, env *engine.Env) (exists, needsEnable bool, err error) {
	unit := filepath.Join(env.Home, ".config", "systemd", "user", rnPadService)
	if _, err := os.Stat(unit); errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	} else if err != nil {
		return false, false, fmt.Errorf("inspect %s: %w", rnPadService, err)
	}
	res, err := env.Runner.Run(ctx, "systemctl", "--user", "is-enabled", rnPadService)
	if err != nil {
		return true, false, fmt.Errorf("checking %s: %w", rnPadService, err)
	}
	return true, strings.TrimSpace(res.Stdout) != "enabled", nil
}

type rnPadState struct {
	tag         string
	expected    string
	lookupErr   error
	installed   bool
	pending     bool
	hasService  bool
	needsEnable bool
}

func (s *Step) inspectRnPad(ctx context.Context, env *engine.Env) (rnPadState, error) {
	st := rnPadState{installed: isExecutable(binPath(env, rnPadLabel))}
	var err error
	if st.hasService, st.needsEnable, err = serviceNeedsEnable(ctx, env); err != nil {
		return st, err
	}
	if st.tag, st.expected, st.lookupErr = s.latestRnPad(ctx); st.lookupErr != nil {
		st.pending = true
		return st, nil
	}
	if !st.installed {
		st.pending = true
		return st, nil
	}
	actual, err := fileSHA256(binPath(env, rnPadLabel))
	if err != nil {
		return st, err
	}
	st.pending = actual != st.expected
	return st, nil
}

func (s *Step) latestRnPad(ctx context.Context) (tag, expected string, err error) {
	if tag, err = s.cfg.latestTag(ctx, rnPadRepo); err != nil {
		return "", "", err
	}
	data, err := s.cfg.fetchMetadata(ctx, s.cfg.assetURL(rnPadRepo, tag, rnPadAsset+".sha256"))
	if err != nil {
		return "", "", fmt.Errorf("download rn-pad checksum: %w", err)
	}
	expected, ok := findChecksum(string(data), rnPadAsset)
	if !ok {
		return "", "", fmt.Errorf("rn-pad checksum file of %s has no entry for %s", tag, rnPadAsset)
	}
	return tag, expected, nil
}

type releaseState struct {
	releaseApp
	tag       string
	lookupErr error
	installed bool
	pending   bool
}

func (s *Step) inspectRelease(ctx context.Context, env *engine.Env, app releaseApp) (releaseState, error) {
	st := releaseState{releaseApp: app, installed: isExecutable(binPath(env, app.label))}
	marker, err := readTrimmed(markerPath(env, app.label))
	if err != nil {
		return st, fmt.Errorf("read %s version marker: %w", app.label, err)
	}
	st.tag, st.lookupErr = s.cfg.latestTag(ctx, app.repo)
	st.pending = st.lookupErr != nil || !st.installed || marker != st.tag
	return st, nil
}

func packageAction(pkg string) engine.Action {
	return engine.Action{Kind: "package_install", Target: pkg, Description: "install package " + pkg}
}

func dictationArgv() []string {
	return []string{"omarchy", "install", "dictation", "superwhisper", "--background"}
}

func dictationAction() engine.Action {
	return engine.Action{
		Kind:        "dictation_setup",
		Target:      dictationBackend,
		Description: "set up Superwhisper dictation with `" + engine.ShellJoin(dictationArgv()) + "`",
	}
}

func themeAction(path string) engine.Action {
	return engine.Action{
		Kind:        "firefox_theme",
		Target:      path,
		Description: "select the Firefox system light/dark theme (applies on next launch)",
	}
}

func releaseAction(target, label, tag string, installed bool, lookupErr error) engine.Action {
	a := engine.Action{Kind: "release_install", Target: target}
	switch {
	case lookupErr != nil && installed:
		a.Description = fmt.Sprintf("check %s for updates; the latest release could not be determined now: %v", label, lookupErr)
	case lookupErr != nil:
		a.Description = fmt.Sprintf("install the latest %s; its version could not be determined now: %v", label, lookupErr)
	default:
		a.Description = fmt.Sprintf("install %s %s from its GitHub release", label, tag)
	}
	return a
}

func serviceAction(kind, verb string) engine.Action {
	return engine.Action{Kind: kind, Target: rnPadService, Description: verb + " user service " + rnPadService}
}

func (st rnPadState) actions(env *engine.Env) []engine.Action {
	actions := make([]engine.Action, 0, 3)
	if st.pending {
		actions = append(actions, releaseAction(binPath(env, rnPadLabel), rnPadLabel, st.tag, st.installed, st.lookupErr))
	}
	if st.needsEnable {
		actions = append(actions, serviceAction("service_enable", "enable"))
	}
	if st.pending && st.hasService && st.lookupErr == nil {
		actions = append(actions, serviceAction("service_restart", "restart"))
	}
	return actions
}

// Plan inspects packages, files and the latest release metadata without
// mutating. A failed release lookup is reported as a pending change instead of
// an error, so planning still works offline.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	missing, err := missingPackages(ctx, env)
	if err != nil {
		return engine.Plan{}, err
	}
	changes := make([]engine.Action, 0)
	for _, pkg := range missing {
		changes = append(changes, packageAction(pkg))
	}
	userChanges, theme, err := s.planUser(ctx, env)
	if err != nil {
		return engine.Plan{}, err
	}
	changes = append(changes, userChanges...)

	plan := engine.Plan{Status: engine.StateSatisfied, Summary: "all applications up to date", Changes: changes}
	if len(changes) > 0 {
		plan.Status = engine.StatePending
		plan.Summary = fmt.Sprintf("apply %d application change(s)", len(changes))
	}
	if len(missing) > 0 {
		plan.RequiresRoot = true
		plan.RootArgv = installArgv(missing)
		plan.Summary += "; root is needed to install " + strings.Join(missing, ", ")
	}
	if theme.path == "" {
		plan.Summary += "; Firefox theme skipped until Firefox creates a profile"
	}
	return plan, nil
}

// planUser lists the pending changes that never need root.
func (s *Step) planUser(ctx context.Context, env *engine.Env) ([]engine.Action, themeState, error) {
	changes := make([]engine.Action, 0)
	selected, err := dictationSelected(env)
	if err != nil {
		return nil, themeState{}, err
	}
	if !selected {
		changes = append(changes, dictationAction())
	}
	theme, err := inspectTheme(env.Home)
	if err != nil {
		return nil, theme, err
	}
	if theme.pending {
		changes = append(changes, themeAction(theme.path))
	}
	rnPad, err := s.inspectRnPad(ctx, env)
	if err != nil {
		return nil, theme, err
	}
	changes = append(changes, rnPad.actions(env)...)
	for _, app := range releaseApps {
		st, err := s.inspectRelease(ctx, env, app)
		if err != nil {
			return nil, theme, err
		}
		if st.pending {
			changes = append(changes, releaseAction(binPath(env, st.label), st.label, st.tag, st.installed, st.lookupErr))
		}
	}
	quill, err := s.inspectQuill(ctx, env)
	if err != nil {
		return nil, theme, err
	}
	if quill.pending {
		changes = append(changes, releaseAction(binPath(env, quillLabel), quillLabel, quill.tag, quill.installed, quill.lookupErr))
	}
	return changes, theme, nil
}

// Apply installs missing packages (root only), then performs the per-user
// work. The per-user work is refused as root because it targets the user's
// $HOME and systemd user manager.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	missing, err := missingPackages(ctx, env)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	outcome := engine.ApplyOutcome{}
	if len(missing) > 0 {
		argv := installArgv(missing)
		if !env.IsRoot {
			return outcome, &engine.RootRequiredError{
				StepID: ID,
				Reason: "root privileges required to install packages: " + strings.Join(missing, ", "),
				Argv:   append([]string{"sudo"}, argv...),
			}
		}
		if err := run(ctx, env, argv...); err != nil {
			return outcome, err
		}
		still, err := missingPackages(ctx, env)
		if err != nil {
			return outcome, err
		}
		if len(still) > 0 {
			return outcome, fmt.Errorf("packages still not installed after pacman -S: %s", strings.Join(still, ", "))
		}
		for _, pkg := range missing {
			outcome.Applied = append(outcome.Applied, packageAction(pkg))
		}
	}

	if env.IsRoot {
		remaining, _, err := s.planUser(ctx, env)
		if err != nil {
			return outcome, err
		}
		if len(remaining) > 0 {
			return outcome, fmt.Errorf("packages are installed, but %d per-user change(s) remain; run apply again as your normal user, not root", len(remaining))
		}
		outcome.Message = message(outcome.Applied, nil)
		return outcome, nil
	}

	warnings := make([]string, 0)
	warn := func(format string, args ...any) {
		w := fmt.Sprintf(format, args...)
		env.Log("warning: %s", w)
		warnings = append(warnings, w)
	}

	applied, err := applyDictation(ctx, env)
	outcome.Applied = append(outcome.Applied, applied...)
	if err != nil {
		return outcome, err
	}

	theme, err := inspectTheme(env.Home)
	if err != nil {
		return outcome, err
	}
	switch {
	case theme.path == "":
		env.Log("no Firefox profile yet; open Firefox once and re-run to set its theme")
	case theme.pending:
		if err := theme.write(); err != nil {
			return outcome, err
		}
		outcome.Applied = append(outcome.Applied, themeAction(theme.path))
	}

	applied, err = s.applyRnPad(ctx, env, warn)
	outcome.Applied = append(outcome.Applied, applied...)
	if err != nil {
		return outcome, fmt.Errorf("rn-pad: %w", err)
	}
	for _, app := range releaseApps {
		applied, err := s.applyRelease(ctx, env, app, warn)
		outcome.Applied = append(outcome.Applied, applied...)
		if err != nil {
			return outcome, fmt.Errorf("%s: %w", app.label, err)
		}
	}
	applied, err = s.applyQuill(ctx, env, warn)
	outcome.Applied = append(outcome.Applied, applied...)
	if err != nil {
		return outcome, fmt.Errorf("%s: %w", quillLabel, err)
	}
	outcome.Message = message(outcome.Applied, warnings)
	return outcome, nil
}

func message(applied []engine.Action, warnings []string) string {
	msg := "already satisfied; nothing to do"
	if len(applied) > 0 {
		msg = fmt.Sprintf("applied %d application change(s)", len(applied))
	}
	for _, w := range warnings {
		msg += "; warning: " + w
	}
	return msg
}

// applyDictation runs Omarchy's installer as the user: with the package
// already present it needs no root, and it owns the shortcut setup.
func applyDictation(ctx context.Context, env *engine.Env) ([]engine.Action, error) {
	selected, err := dictationSelected(env)
	if err != nil || selected {
		return nil, err
	}
	if err := run(ctx, env, dictationArgv()...); err != nil {
		return nil, err
	}
	if selected, err = dictationSelected(env); err != nil {
		return nil, err
	}
	if !selected {
		return nil, fmt.Errorf("dictation backend is still not %q after the Omarchy installer", dictationBackend)
	}
	return []engine.Action{dictationAction()}, nil
}

func (s *Step) applyRnPad(ctx context.Context, env *engine.Env, warn func(string, ...any)) ([]engine.Action, error) {
	st, err := s.inspectRnPad(ctx, env)
	if err != nil {
		return nil, err
	}
	if st.lookupErr != nil {
		return nil, st.lookupErr
	}
	applied := make([]engine.Action, 0, 3)
	if st.pending {
		env.Log("downloading rn-pad %s", st.tag)
		file := filepath.Join(cacheDir(env, rnPadLabel), rnPadAsset)
		sum, err := s.cfg.download(ctx, s.cfg.assetURL(rnPadRepo, st.tag, rnPadAsset), file)
		if err != nil {
			return nil, err
		}
		if err := compareChecksum(rnPadAsset, sum, st.expected); err != nil {
			_ = os.Remove(file)
			return nil, err
		}
		if err := installBinary(file, binPath(env, rnPadLabel)); err != nil {
			return nil, err
		}
		applied = append(applied, releaseAction(binPath(env, rnPadLabel), rnPadLabel, st.tag, true, nil))
	}
	if st.needsEnable {
		if err := run(ctx, env, "systemctl", "--user", "enable", rnPadService); err != nil {
			warn("could not enable %s: %v", rnPadService, err)
		} else {
			applied = append(applied, serviceAction("service_enable", "enable"))
		}
	}
	if st.pending && st.hasService {
		if err := run(ctx, env, "systemctl", "--user", "restart", rnPadService); err != nil {
			warn("could not restart %s (run: systemctl --user restart %s): %v", rnPadService, rnPadService, err)
		} else {
			applied = append(applied, serviceAction("service_restart", "restart"))
		}
	}
	return applied, nil
}

func cleanCache(dir string) error {
	for _, pattern := range []string{"*.pkg.tar.zst", "*.tar.gz", ".rn-setup-tmp-*", "stage-*"} {
		stale, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return err
		}
		for _, path := range stale {
			if err := os.RemoveAll(path); err != nil {
				return fmt.Errorf("clean stale download: %w", err)
			}
		}
	}
	return nil
}

func (s *Step) applyRelease(ctx context.Context, env *engine.Env, app releaseApp, warn func(string, ...any)) ([]engine.Action, error) {
	st, err := s.inspectRelease(ctx, env, app)
	if err != nil {
		return nil, err
	}
	if st.lookupErr != nil {
		return nil, st.lookupErr
	}
	if !st.pending {
		return nil, nil
	}
	assets, err := s.cfg.releaseAssets(ctx, app.repo, st.tag)
	if err != nil {
		return nil, err
	}
	pkg, err := selectAsset(assets, app.pattern)
	if err != nil {
		return nil, err
	}
	cache := cacheDir(env, app.label)
	if err := cleanCache(cache); err != nil {
		return nil, err
	}
	env.Log("downloading %s %s (%s)", app.label, st.tag, pkg.Name)
	file := filepath.Join(cache, pkg.Name)
	sum, err := s.cfg.download(ctx, pkg.URL, file)
	if err != nil {
		return nil, err
	}
	verified, err := s.cfg.verifyPublished(ctx, assets, pkg.Name, sum)
	if err != nil {
		_ = os.Remove(file)
		return nil, err
	}
	action := releaseAction(binPath(env, app.label), app.label, st.tag, true, nil)
	if !verified {
		warn("%s %s publishes no checksum file; installed without verification", app.label, st.tag)
		action.Description += " (unverified: no published checksum)"
	}
	if err := installPackage(ctx, env, app.label, file, cache); err != nil {
		return nil, err
	}
	if err := atomicWrite(markerPath(env, app.label), strings.NewReader(st.tag+"\n"), 0o644); err != nil {
		return nil, fmt.Errorf("write version marker: %w", err)
	}
	return []engine.Action{action}, nil
}

// installPackage extracts an Arch package and copies its binaries and desktop
// data under ~/.local.
func installPackage(ctx context.Context, env *engine.Env, label, file, cache string) error {
	stage, err := os.MkdirTemp(cache, "stage-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	if err := run(ctx, env, "tar", "-I", "zstd", "-xf", file, "-C", stage); err != nil {
		return err
	}

	bins, err := stagedBinaries(stage)
	if err != nil {
		return err
	}
	if bins[label] == "" {
		return fmt.Errorf("package does not contain usr/bin/%s", label)
	}
	shares := []struct{ name, dest string }{
		{"applications", env.LaunchersDir()},
		{"icons", filepath.Join(env.Home, ".local", "share", "icons")},
		{"pixmaps", filepath.Join(env.Home, ".local", "share", "pixmaps")},
	}
	for _, share := range shares {
		source := filepath.Join(stage, "usr", "share", share.name)
		if !isDir(source) {
			continue
		}
		if err := os.MkdirAll(share.dest, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", share.dest, err)
		}
		if err := run(ctx, env, "cp", "-a", "--", source+"/.", share.dest+"/"); err != nil {
			return err
		}
	}
	for name, source := range bins {
		if err := installBinary(source, binPath(env, name)); err != nil {
			return err
		}
	}
	return nil
}

// stagedBinaries maps each usr/bin name to its real file. Links leaving the
// staging directory are rejected: they would copy an unrelated host file.
func stagedBinaries(stage string) (map[string]string, error) {
	root, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "usr", "bin"))
	if err != nil {
		return nil, fmt.Errorf("read package binaries: %w", err)
	}
	bins := make(map[string]string, len(entries))
	for _, entry := range entries {
		real, err := filepath.EvalSymlinks(filepath.Join(root, "usr", "bin", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("resolve package binary: %w", err)
		}
		if !strings.HasPrefix(real, root+string(filepath.Separator)) {
			return nil, fmt.Errorf("package binary %s links outside the package: %s", entry.Name(), real)
		}
		bins[entry.Name()] = real
	}
	return bins, nil
}

// Verify checks the local postconditions. It never uses the network: whether
// a newer release exists is reported by Plan.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	problems := make([]string, 0)
	missing, err := missingPackages(ctx, env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	for _, pkg := range missing {
		problems = append(problems, "package not installed: "+pkg)
	}
	selected, err := dictationSelected(env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if !selected {
		problems = append(problems, "dictation backend is not "+dictationBackend)
	}
	theme, err := inspectTheme(env.Home)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if theme.pending {
		problems = append(problems, "Firefox system theme not set in "+theme.path)
	}
	labels := []string{rnPadLabel, quillLabel}
	for _, app := range releaseApps {
		labels = append(labels, app.label)
	}
	for _, label := range labels {
		if !isExecutable(binPath(env, label)) {
			problems = append(problems, "application missing: "+binPath(env, label))
		}
	}
	_, needsEnable, err := serviceNeedsEnable(ctx, env)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if needsEnable {
		problems = append(problems, "user service not enabled: "+rnPadService)
	}
	return engine.VerifyResult{StepID: ID, OK: len(problems) == 0, Problems: problems}, nil
}
