// Package apps implements the applications step: Superwhisper dictation,
// Firefox and its theme, rn-pad, Yapfast (Discord), ZapFast (WhatsApp),
// Kodi (Emby media center) and Quill (Telegram).
// Versions are never pinned: every install takes the latest one available.
package apps

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
	// ZshPackage is the login shell configured in Dotfiles; the other two are
	// loaded by that configuration. Changing the login shell stays manual (chsh).
	ZshPackage            = "zsh"
	ZshHighlightPackage   = "zsh-syntax-highlighting"
	ZshCompletionsPackage = "zsh-completions"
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
	openCodeService  = "opencode.service"
)

// Packages are the pacman packages, installed under a single authorization.
var Packages = []string{SuperwhisperPackage, FirefoxPackage, KodiPackage, KodiJoystickPackage, EvolutionPackage, ICalendarPackage, RecurringPackage, ControllerPackage, TorrentPackage, ZshPackage, ZshHighlightPackage, ZshCompletionsPackage}

// AURPackages are built and installed by Omarchy's AUR helper, which runs as the
// user and asks for the sudo password itself: Yapfast (Discord) and ZapFast
// (WhatsApp).
var AURPackages = []string{"yapfast-bin", "zapfast-bin"}

// Config contains injectable HTTP dependencies for tests.
type Config struct {
	HTTPClient   *http.Client // default http.DefaultClient
	GitHubURL    string       // default https://github.com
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
	return "Install the latest Superwhisper dictation, Firefox (with the system light/dark theme), rn-pad, Yapfast (Discord), ZapFast (WhatsApp), Kodi (Emby media center), qBittorrent, Zsh, Quill (Telegram) and Evolution (Google calendars for the bar)."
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

func missingPackages(ctx context.Context, env *engine.Env, packages []string) ([]string, error) {
	missing := make([]string, 0, len(packages))
	for _, pkg := range packages {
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

// serviceNeedsEnable reports whether the linked unit exists but is not
// enabled. Without a unit there is nothing to manage.
func serviceNeedsEnable(ctx context.Context, env *engine.Env, service string) (exists, needsEnable bool, err error) {
	unit := filepath.Join(env.Home, ".config", "systemd", "user", service)
	if _, err := os.Stat(unit); errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	} else if err != nil {
		return false, false, fmt.Errorf("inspect %s: %w", service, err)
	}
	res, err := env.Runner.Run(ctx, "systemctl", "--user", "is-enabled", service)
	if err != nil {
		return true, false, fmt.Errorf("checking %s: %w", service, err)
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
	localBuild  string // version of a local build that the release would not improve
}

func (s *Step) inspectRnPad(ctx context.Context, env *engine.Env) (rnPadState, error) {
	st := rnPadState{installed: isExecutable(binPath(env, rnPadLabel))}
	var err error
	if st.hasService, st.needsEnable, err = serviceNeedsEnable(ctx, env, rnPadService); err != nil {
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
	if st.pending {
		if version := rnPadVersion(ctx, env); version != "" && !olderVersion(version, st.tag) {
			st.pending, st.localBuild = false, version
		}
	}
	return st, nil
}

// rnPadVersion asks the installed binary for its version. It returns "" when the
// binary cannot tell, as with releases up to v1.2.0.
func rnPadVersion(ctx context.Context, env *engine.Env) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := env.Runner.Run(ctx, binPath(env, rnPadLabel), "--version")
	fields := strings.Fields(res.Stdout)
	if err != nil || res.ExitCode != 0 || len(fields) != 2 || fields[0] != rnPadLabel {
		return ""
	}
	return fields[1]
}

// olderVersion compares x.y.z versions. One that cannot be read counts as older,
// so that the release replaces it.
func olderVersion(version, tag string) bool {
	var a, b [3]int
	if _, err := fmt.Sscanf(version, "%d.%d.%d", &a[0], &a[1], &a[2]); err != nil {
		return true
	}
	if _, err := fmt.Sscanf(strings.TrimPrefix(tag, "v"), "%d.%d.%d", &b[0], &b[1], &b[2]); err != nil {
		return true
	}
	return slices.Compare(a[:], b[:]) < 0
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

func packageAction(pkg string) engine.Action {
	return engine.Action{Kind: "package_install", Target: pkg, Description: "install package " + pkg}
}

func aurArgv(packages []string) []string {
	return append([]string{"omarchy", "pkg", "aur", "add"}, packages...)
}

func aurAction(pkg string) engine.Action {
	return engine.Action{Kind: "aur_install", Target: pkg, Description: "install " + pkg + " from the AUR (asks for the sudo password in the terminal)"}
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

func serviceAction(kind, verb, service string) engine.Action {
	return engine.Action{Kind: kind, Target: service, Description: verb + " user service " + service}
}

func (st rnPadState) actions(env *engine.Env) []engine.Action {
	actions := make([]engine.Action, 0, 3)
	if st.pending {
		actions = append(actions, releaseAction(binPath(env, rnPadLabel), rnPadLabel, st.tag, st.installed, st.lookupErr))
	}
	if st.needsEnable {
		actions = append(actions, serviceAction("service_enable", "enable", rnPadService))
	}
	if st.pending && st.hasService && st.lookupErr == nil {
		actions = append(actions, serviceAction("service_restart", "restart", rnPadService))
	}
	return actions
}

// Plan inspects packages, files and the latest release metadata without
// mutating. A failed release lookup is reported as a pending change instead of
// an error, so planning still works offline.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	missing, err := missingPackages(ctx, env, Packages)
	if err != nil {
		return engine.Plan{}, err
	}
	changes := make([]engine.Action, 0)
	for _, pkg := range missing {
		changes = append(changes, packageAction(pkg))
	}
	userChanges, theme, note, err := s.planUser(ctx, env)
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
	plan.Summary += note
	if theme.path == "" {
		plan.Summary += "; Firefox theme skipped until Firefox creates a profile"
	}
	return plan, nil
}

// planUser lists the pending changes that never need root, and a note for the
// plan summary.
func (s *Step) planUser(ctx context.Context, env *engine.Env) ([]engine.Action, themeState, string, error) {
	changes := make([]engine.Action, 0)
	selected, err := dictationSelected(env)
	if err != nil {
		return nil, themeState{}, "", err
	}
	if !selected {
		changes = append(changes, dictationAction())
	}
	theme, err := inspectTheme(env.Home)
	if err != nil {
		return nil, theme, "", err
	}
	if theme.pending {
		changes = append(changes, themeAction(theme.path))
	}
	rnPad, err := s.inspectRnPad(ctx, env)
	if err != nil {
		return nil, theme, "", err
	}
	changes = append(changes, rnPad.actions(env)...)
	if _, ocNeedsEnable, err := serviceNeedsEnable(ctx, env, openCodeService); err != nil {
		return nil, theme, "", err
	} else if ocNeedsEnable {
		changes = append(changes, serviceAction("service_enable", "enable", openCodeService))
	}
	note := ""
	if rnPad.localBuild != "" {
		note = fmt.Sprintf("; kept the local rn-pad %s build (latest release: %s)", rnPad.localBuild, rnPad.tag)
	}
	quill, err := s.inspectQuill(ctx, env)
	if err != nil {
		return nil, theme, "", err
	}
	if quill.pending {
		changes = append(changes, releaseAction(binPath(env, quillLabel), quillLabel, quill.tag, quill.installed, quill.lookupErr))
	}
	aur, err := missingPackages(ctx, env, AURPackages)
	if err != nil {
		return nil, theme, "", err
	}
	for _, pkg := range aur {
		changes = append(changes, aurAction(pkg))
	}
	return changes, theme, note, nil
}

// Apply installs missing packages (root only), then performs the per-user
// work. The per-user work is refused as root because it targets the user's
// $HOME and systemd user manager.
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	missing, err := missingPackages(ctx, env, Packages)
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
		still, err := missingPackages(ctx, env, Packages)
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
		remaining, _, _, err := s.planUser(ctx, env)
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

	// One unreachable release must not hold back the other applications.
	var failures []error
	applied, err := s.applyRnPad(ctx, env, warn)
	outcome.Applied = append(outcome.Applied, applied...)
	if err != nil {
		failures = append(failures, fmt.Errorf("rn-pad: %w", err))
	}
	applied, err = s.applyQuill(ctx, env, warn)
	outcome.Applied = append(outcome.Applied, applied...)
	if err != nil {
		failures = append(failures, fmt.Errorf("%s: %w", quillLabel, err))
	}
	if err := errors.Join(failures...); err != nil {
		return outcome, err
	}
	if _, ocNeedsEnable, err := serviceNeedsEnable(ctx, env, openCodeService); err != nil {
		return outcome, err
	} else if ocNeedsEnable {
		if err := run(ctx, env, "systemctl", "--user", "enable", openCodeService); err != nil {
			warn("could not enable %s: %v", openCodeService, err)
		} else {
			outcome.Applied = append(outcome.Applied, serviceAction("service_enable", "enable", openCodeService))
		}
	}
	// Dictation and the AUR may have to wait for a person at a terminal, so
	// they run last: a manual_required from dictation is deferred until the
	// AUR attempt, instead of holding back every other application.
	applied, err = applyDictation(ctx, env)
	outcome.Applied = append(outcome.Applied, applied...)
	var deferred error
	if err != nil {
		var manual *engine.ManualRequiredError
		if errors.As(err, &manual) {
			deferred = err
		} else {
			return outcome, err
		}
	}
	applied, err = applyAUR(ctx, env)
	outcome.Applied = append(outcome.Applied, applied...)
	if err != nil {
		return outcome, errors.Join(deferred, err)
	}
	if deferred != nil {
		return outcome, deferred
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
// already present it needs no root, and it owns the shortcut setup. Without
// an interactive terminal it returns a typed manual_required (like the AUR
// install) instead of running the installer half-blind or failing the whole
// step with a generic error.
func applyDictation(ctx context.Context, env *engine.Env) ([]engine.Action, error) {
	selected, err := dictationSelected(env)
	if err != nil || selected {
		return nil, err
	}
	if !env.Interactive {
		return nil, &engine.ManualRequiredError{
			StepID: ID,
			Reason: "setting up Superwhisper dictation runs the Omarchy installer, which needs a person at a terminal; the other applications are done",
			Argv:   dictationArgv(),
		}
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

func applyAUR(ctx context.Context, env *engine.Env) ([]engine.Action, error) {
	missing, err := missingPackages(ctx, env, AURPackages)
	if err != nil || len(missing) == 0 {
		return nil, err
	}
	argv := aurArgv(missing)
	if !env.Interactive {
		return nil, &engine.ManualRequiredError{
			StepID: ID,
			Reason: "installing from the AUR asks for the sudo password; the other applications are done",
			Argv:   argv,
		}
	}
	env.Log("running %s", engine.ShellJoin(argv))
	res, err := engine.RunInteractive(ctx, env, argv[0], argv[1:]...)
	if err != nil {
		return nil, fmt.Errorf("install from the AUR: %w", err)
	}
	still, err := missingPackages(ctx, env, AURPackages)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 || len(still) > 0 {
		return nil, fmt.Errorf("the AUR install did not finish (exit code %d); missing: %s", res.ExitCode, strings.Join(still, ", "))
	}
	actions := make([]engine.Action, 0, len(missing))
	for _, pkg := range missing {
		actions = append(actions, aurAction(pkg))
	}
	return actions, nil
}

func (s *Step) applyRnPad(ctx context.Context, env *engine.Env, warn func(string, ...any)) ([]engine.Action, error) {
	st, err := s.inspectRnPad(ctx, env)
	if err != nil {
		return nil, err
	}
	if st.lookupErr != nil {
		// An unreachable release lookup is a per-app warning, not a step
		// failure: an installed rn-pad keeps working, enabling the service
		// below still happens, and quill/AUR are not held back.
		warn("could not determine the latest rn-pad release: %v", st.lookupErr)
	}
	applied := make([]engine.Action, 0, 3)
	if st.pending && st.lookupErr == nil {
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
			applied = append(applied, serviceAction("service_enable", "enable", rnPadService))
		}
	}
	if st.pending && st.hasService && st.lookupErr == nil {
		if err := run(ctx, env, "systemctl", "--user", "restart", rnPadService); err != nil {
			warn("could not restart %s (run: systemctl --user restart %s): %v", rnPadService, rnPadService, err)
		} else {
			applied = append(applied, serviceAction("service_restart", "restart", rnPadService))
		}
	}
	return applied, nil
}

func cleanCache(dir string) error {
	for _, pattern := range []string{"*.tar.gz", ".rn-setup-tmp-*", "stage-*"} {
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

// Verify checks the local postconditions. It never uses the network: whether
// a newer release exists is reported by Plan.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	problems := make([]string, 0)
	missing, err := missingPackages(ctx, env, slices.Concat(Packages, AURPackages))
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
	for _, label := range []string{rnPadLabel, quillLabel} {
		if !isExecutable(binPath(env, label)) {
			problems = append(problems, "application missing: "+binPath(env, label))
		}
	}
	_, needsEnable, err := serviceNeedsEnable(ctx, env, rnPadService)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if needsEnable {
		problems = append(problems, "user service not enabled: "+rnPadService)
	}
	_, ocNeedsEnable, err := serviceNeedsEnable(ctx, env, openCodeService)
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if ocNeedsEnable {
		problems = append(problems, "user service not enabled: "+openCodeService)
	}
	return engine.VerifyResult{StepID: ID, OK: len(problems) == 0, Problems: problems}, nil
}
