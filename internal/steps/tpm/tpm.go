// Package tpm implements the heterogenous first hardware step: configure
// systemd/sd-encrypt initramfs hooks and TPM2 LUKS auto-unlock for the root
// LUKS2 volume, refreshing a stale/missing TPM2 token after kernel updates.
package tpm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// ID is the stable step identifier used with --only.
const ID = "tpm"

// Defaults. Config overrides are injectable for tests.
const (
	DefaultPCRs         = "7"
	DefaultKernel       = "linux-omarchy"
	DropInHooks         = "HOOKS=(base systemd plymouth autodetect microcode modconf kms keyboard sd-vconsole block sd-encrypt filesystems fsck)"
	DropInContent       = "# Managed by rn-setup: desktop TPM2 disk unlock.\n# systemd initramfs + sd-encrypt supports the LUKS2 systemd-tpm2 token.\n" + DropInHooks + "\n"
	dropInRelativePath  = "mkinitcpio.conf.d/zz-tpm-systemd.conf"
	cmdlineRelativePath = "kernel/cmdline"
)

// Config contains injectable paths and parameters. Empty fields fall back to
// the real system locations/desktop defaults.
type Config struct {
	EtcDir        string // default /etc
	ProcDir       string // default /proc
	DevDir        string // default /dev
	StateDir      string // default /var/lib/rn-setup
	SelfExe       string // default resolved current executable
	KernelPackage string // default DefaultKernel
	PCRs          string // default DefaultPCRs
}

func (c Config) etcDir() string {
	if c.EtcDir != "" {
		return c.EtcDir
	}
	return "/etc"
}

func (c Config) procDir() string {
	if c.ProcDir != "" {
		return c.ProcDir
	}
	return "/proc"
}

func (c Config) devDir() string {
	if c.DevDir != "" {
		return c.DevDir
	}
	return "/dev"
}

func (c Config) stateDir() string {
	if c.StateDir != "" {
		return c.StateDir
	}
	return "/var/lib/rn-setup"
}

func (c Config) selfExe() string {
	if c.SelfExe != "" {
		return c.SelfExe
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return exe
	}
	return "/proc/self/exe"
}

func (c Config) kernelPackage() string {
	if c.KernelPackage != "" {
		return c.KernelPackage
	}
	return DefaultKernel
}

func (c Config) pcrs() string {
	if c.PCRs != "" {
		return c.PCRs
	}
	return DefaultPCRs
}

func (c Config) dropInPath() string {
	return filepath.Join(c.etcDir(), filepath.FromSlash(dropInRelativePath))
}
func (c Config) cmdlinePath() string {
	return filepath.Join(c.etcDir(), filepath.FromSlash(cmdlineRelativePath))
}
func (c Config) runtimeCmdlinePath() string {
	return filepath.Join(c.procDir(), "cmdline")
}
func (c Config) bootIDPath() string {
	return filepath.Join(c.procDir(), "sys", "kernel", "random", "boot_id")
}
func (c Config) statusPath() string {
	return filepath.Join(c.stateDir(), "tpm-status.json")
}
func (c Config) devicePath(uuid string) string {
	return filepath.Join(c.devDir(), "disk", "by-uuid", uuid)
}

// rootArgv is the argv (without sudo) used by non-root callers to re-exec this
// binary as root for the TPM work. It runs interactively so sudo and
// systemd-cryptenroll can prompt on the TTY.
func (c Config) rootArgv() []string {
	return []string{c.selfExe(), "apply", "--only", ID, "--yes"}
}

// Status is the world-readable, secret-free verification stamp written by a
// successful root Apply so non-root plan/status/verify can trust the current
// boot's TPM state without invoking cryptsetup.
type Status struct {
	BootID         string `json:"boot_id"`
	LuksUUID       string `json:"luks_uuid"`
	Verified       bool   `json:"verified"`
	TPM2PCRs       string `json:"tpm2_pcrs"`
	RebootRequired bool   `json:"reboot_required,omitempty"`
	// RebuildPending is set before `omarchy boot rebuild` runs and cleared
	// only after it succeeds: while set, Plan keeps offering the rebuild
	// even when the boot files already match, so a failed rebuild is
	// retried on the next run instead of looking satisfied.
	RebuildPending bool   `json:"rebuild_pending,omitempty"`
	VerifiedAt     string `json:"verified_at,omitempty"`
}

// Step is the TPM2 LUKS auto-unlock setup step.
type Step struct {
	cfg Config
}

// New returns a TPM step using production system paths.
func New() *Step { return &Step{} }

// NewWithConfig returns a TPM step with injectable paths/parameters.
func NewWithConfig(cfg Config) *Step { return &Step{cfg: cfg} }

func (s *Step) ID() string        { return ID }
func (s *Step) Title() string     { return "TPM2 LUKS auto-unlock" }
func (s *Step) Destructive() bool { return false }
func (s *Step) Description() string {
	return "Configure systemd/sd-encrypt mkinitcpio hooks and TPM2 LUKS auto-unlock for the root volume (PCR 7); verify or refresh a stale TPM2 token while preserving the password keyslot."
}

type inspected struct {
	cfg    Config
	UUID   string
	BootID string

	Device      string
	DropInPath  string
	CmdlinePath string
	StatusPath  string

	DropInExists  bool
	DropInOK      bool
	DropInData    []byte
	CmdlineExists bool
	CmdlineOK     bool
	CmdlineData   []byte

	Stamp *Status
}

type tokenState struct {
	OK     bool
	Reason string
}

func readMaybe(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, fmt.Errorf("read %s: %w", path, err)
}

func (s *Step) inspectBase() (*inspected, error) {
	cfg := s.cfg
	in := &inspected{
		cfg:         cfg,
		DropInPath:  cfg.dropInPath(),
		CmdlinePath: cfg.cmdlinePath(),
		StatusPath:  cfg.statusPath(),
	}

	bootData, _, err := readMaybe(cfg.bootIDPath())
	if err != nil {
		return nil, fmt.Errorf("reading boot_id: %w", err)
	}
	bootID := strings.TrimSpace(string(bootData))
	if bootID == "" {
		return nil, fmt.Errorf("boot_id is empty or missing at %s", cfg.bootIDPath())
	}
	in.BootID = bootID

	cmdlineData, _, err := readMaybe(cfg.runtimeCmdlinePath())
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", cfg.runtimeCmdlinePath(), err)
	}
	if in.UUID, err = cfg.rootUUID(cmdlineData); err != nil {
		return nil, err
	}
	if in.UUID == "" {
		return in, nil
	}
	in.Device = cfg.devicePath(in.UUID)

	dropInData, dropInExists, err := readMaybe(in.DropInPath)
	if err != nil {
		return nil, err
	}
	in.DropInData = dropInData
	in.DropInExists = dropInExists
	in.DropInOK = dropInHasHooks(dropInData)

	cmdlineCfgData, cmdlineExists, err := readMaybe(in.CmdlinePath)
	if err != nil {
		return nil, err
	}
	in.CmdlineData = cmdlineCfgData
	in.CmdlineExists = cmdlineExists
	in.CmdlineOK = kernelCmdlineSatisfied(cmdlineCfgData, in.UUID)

	statusData, statusExists, err := readMaybe(in.StatusPath)
	if err != nil {
		return nil, err
	}
	if statusExists {
		var st Status
		if err := json.Unmarshal(statusData, &st); err == nil {
			in.Stamp = &st
		}
	}
	return in, nil
}

const notEncrypted = "the root disk is not encrypted; nothing to do"

// laptopSkipped is the laptop-profile outcome: TPM auto-unlock is a
// desktop-only decision (the laptop asks the LUKS password at every boot).
const laptopSkipped = "skipped on the laptop profile (" + engine.ProfileEnvVar + "=laptop): TPM auto-unlock is desktop-only"

// rootUUID finds the root LUKS UUID in the kernel cmdline. It returns "" when
// the root is not encrypted, and an error when it is but the disk cannot be
// identified: writing another disk's UUID would leave the machine unbootable.
func (c Config) rootUUID(cmdline []byte) (string, error) {
	tokens := strings.Fields(string(cmdline))
	for _, tok := range tokens {
		if rest, ok := strings.CutPrefix(tok, "rd.luks.name="); ok {
			if uuid, name, _ := strings.Cut(rest, "="); name == "root" && uuid != "" {
				return uuid, nil
			}
		}
		if rest, ok := strings.CutPrefix(tok, "rd.luks.uuid="); ok && rest != "" {
			return strings.TrimPrefix(rest, "luks-"), nil
		}
	}
	for _, tok := range tokens {
		rest, ok := strings.CutPrefix(tok, "cryptdevice=")
		if !ok {
			continue
		}
		device, _, _ := strings.Cut(rest, ":")
		if uuid, ok := strings.CutPrefix(device, "UUID="); ok && uuid != "" {
			return uuid, nil
		}
		uuid, err := c.uuidOfDevice(device)
		if err != nil {
			return "", fmt.Errorf("find the LUKS UUID of the root disk (%s): %w", tok, err)
		}
		return uuid, nil
	}
	return "", nil
}

// uuidOfDevice finds the /dev/disk/by-uuid name of a cryptdevice= value, such as
// the PARTUUID=... that a fresh Omarchy uses.
func (c Config) uuidOfDevice(device string) (string, error) {
	var path string
	if id, ok := strings.CutPrefix(device, "PARTUUID="); ok {
		path = filepath.Join(c.devDir(), "disk", "by-partuuid", strings.ToLower(id))
	} else if id, ok := strings.CutPrefix(device, "PARTLABEL="); ok {
		path = filepath.Join(c.devDir(), "disk", "by-partlabel", id)
	} else if id, ok := strings.CutPrefix(device, "LABEL="); ok {
		path = filepath.Join(c.devDir(), "disk", "by-label", id)
	} else if rest, ok := strings.CutPrefix(device, "/dev/"); ok {
		path = filepath.Join(c.devDir(), rest)
	} else {
		return "", fmt.Errorf("unknown device format %q", device)
	}
	want, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(c.devDir(), "disk", "by-uuid")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if got, err := filepath.EvalSymlinks(filepath.Join(dir, e.Name())); err == nil && got == want {
			return e.Name(), nil
		}
	}
	return "", fmt.Errorf("no entry of %s points to %s", dir, want)
}

func dropInHasHooks(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == DropInHooks {
			return true
		}
	}
	return false
}

func requiredOptions() []string {
	return []string{"discard", "no-read-workqueue", "tpm2-device=auto"}
}

func cmdlineOptionsSatisfied(value string) bool {
	have := make(map[string]bool)
	for _, opt := range strings.Split(value, ",") {
		have[strings.TrimSpace(opt)] = true
	}
	for _, want := range requiredOptions() {
		if !have[want] {
			return false
		}
	}
	return true
}

func kernelCmdlineSatisfied(data []byte, uuid string) bool {
	nameTok := "rd.luks.name=" + uuid + "=root"
	optPrefix := "rd.luks.options=" + uuid + "="
	haveName := false
	for _, tok := range strings.Fields(string(data)) {
		if tok == nameTok {
			haveName = true
		}
		if strings.HasPrefix(tok, optPrefix) && cmdlineOptionsSatisfied(strings.TrimPrefix(tok, optPrefix)) {
			return haveName
		}
	}
	return false
}

func updatedCmdline(data []byte, uuid string) []byte {
	nameTok := "rd.luks.name=" + uuid + "=root"
	optionsTok := "rd.luks.options=" + uuid + "=" + strings.Join(requiredOptions(), ",")
	optPrefix := "rd.luks.options=" + uuid + "="

	kept := make([]string, 0)
	hasRoot := false
	for _, tok := range strings.Fields(string(data)) {
		if strings.HasPrefix(tok, "rd.luks.name=") && strings.HasSuffix(tok, "=root") {
			continue
		}
		if strings.HasPrefix(tok, optPrefix) {
			continue
		}
		if strings.HasPrefix(tok, "root=") {
			hasRoot = true
		}
		kept = append(kept, tok)
	}
	if !hasRoot {
		kept = append(kept, "root=/dev/mapper/root")
	}
	kept = append(kept, nameTok, optionsTok)
	return []byte(strings.Join(kept, " ") + "\n")
}

// stampOK reports whether a previously verified stamp matches the
// configured LUKS UUID and PCR binding. The stamp is a one-time
// verification record on this desktop: its boot_id is informational only
// and is deliberately NOT required to match the current boot, so Plan
// stays satisfied across reboots until the config or PCR binding changes
// (a root run still re-tests the live token). A stamp with a pending boot
// rebuild never counts as OK, even when Verified: the rebuild must be
// retried first.
func stampOK(st *inspected) bool {
	if st.Stamp == nil {
		return false
	}
	return st.Stamp.Verified &&
		!st.Stamp.RebuildPending &&
		st.Stamp.LuksUUID == st.UUID &&
		st.Stamp.TPM2PCRs == st.cfg.pcrs()
}

// stampVerified is stampOK without the pending-rebuild condition: whether
// the token was verified for this UUID/PCR binding at some point.
func stampVerified(st *inspected) bool {
	if st.Stamp == nil {
		return false
	}
	return st.Stamp.Verified &&
		st.Stamp.LuksUUID == st.UUID &&
		st.Stamp.TPM2PCRs == st.cfg.pcrs()
}

// rebootPending reports whether the stamp says a boot rebuild still has to
// happen (it was persisted before the rebuild and is cleared only after
// the rebuild succeeds).
func rebootPending(st *inspected) bool {
	if st.Stamp == nil {
		return false
	}
	return st.Stamp.RebuildPending &&
		st.Stamp.LuksUUID == st.UUID &&
		st.Stamp.TPM2PCRs == st.cfg.pcrs()
}

func detailFrom(res engine.CmdResult) string {
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	return detail
}

func parsePCRs(value any) ([]int, bool) {
	switch v := value.(type) {
	case []any:
		out := make([]int, 0, len(v))
		for _, item := range v {
			switch n := item.(type) {
			case float64:
				out = append(out, int(n))
			case string:
				i, err := strconv.Atoi(n)
				if err != nil {
					return nil, false
				}
				out = append(out, i)
			default:
				return nil, false
			}
		}
		return out, true
	case []int:
		return append([]int(nil), v...), true
	case string:
		return parsePCRString(v)
	default:
		return nil, false
	}
}

func parsePCRString(s string) ([]int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	repl := strings.NewReplacer("+", ",", " ", ",")
	parts := strings.Split(repl.Replace(s), ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func samePCRSet(a []int, expected string) bool {
	want, ok := parsePCRString(expected)
	if !ok {
		return false
	}
	as := append([]int(nil), a...)
	ws := append([]int(nil), want...)
	sort.Ints(as)
	sort.Ints(ws)
	if len(as) != len(ws) {
		return false
	}
	for i := range as {
		if as[i] != ws[i] {
			return false
		}
	}
	return true
}

func parseTPMTokenPCRs(metadata, expectedPCRs string) ([]int, bool, error) {
	var root map[string]any
	if err := json.Unmarshal([]byte(metadata), &root); err != nil {
		return nil, false, fmt.Errorf("parsing LUKS2 JSON metadata: %w", err)
	}
	rawTokens, ok := root["tokens"]
	if !ok || rawTokens == nil {
		return nil, false, nil
	}
	tokens, ok := rawTokens.(map[string]any)
	if !ok {
		return nil, false, nil
	}
	var first []int
	found := false
	for _, raw := range tokens {
		tok, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := tok["type"].(string)
		if typ != "systemd-tpm2" {
			continue
		}
		found = true
		var pcrs []int
		var parsed bool
		for _, key := range []string{"tpm2-pcrs", "tpm2_pcrs", "pcrs"} {
			if val, exists := tok[key]; exists {
				if p, ok := parsePCRs(val); ok {
					pcrs = p
					parsed = true
					break
				}
			}
		}
		if parsed {
			if first == nil {
				first = pcrs
			}
			if samePCRSet(pcrs, expectedPCRs) {
				return pcrs, true, nil
			}
		}
	}
	return first, found, nil
}

func inspectToken(ctx context.Context, env *engine.Env, in *inspected) (tokenState, error) {
	md, err := env.Runner.Run(ctx, "cryptsetup", "luksDump", "--dump-json-metadata", in.Device)
	if err != nil {
		return tokenState{}, fmt.Errorf("running cryptsetup luksDump: %w", err)
	}
	if md.ExitCode != 0 {
		detail := detailFrom(md)
		if detail == "" {
			detail = fmt.Sprintf("exit status %d", md.ExitCode)
		}
		return tokenState{OK: false, Reason: "cryptsetup luksDump failed for " + in.Device + ": " + detail}, nil
	}
	pcrs, found, err := parseTPMTokenPCRs(md.Stdout, in.cfg.pcrs())
	if err != nil {
		return tokenState{}, err
	}
	if !found {
		return tokenState{OK: false, Reason: "no systemd-tpm2 token found in LUKS2 metadata for " + in.Device}, nil
	}
	if !samePCRSet(pcrs, in.cfg.pcrs()) {
		return tokenState{OK: false, Reason: fmt.Sprintf("TPM2 token PCR binding is %v, expected %s", pcrs, in.cfg.pcrs())}, nil
	}

	test, err := env.Runner.Run(ctx, "cryptsetup", "open", "--test-passphrase", "--token-only", in.Device)
	if err != nil {
		return tokenState{}, fmt.Errorf("running cryptsetup test-passphrase: %w", err)
	}
	if test.ExitCode != 0 {
		detail := detailFrom(test)
		if detail == "" {
			detail = fmt.Sprintf("exit status %d", test.ExitCode)
		}
		return tokenState{OK: false, Reason: "TPM2 token does not currently unlock " + in.Device + ": " + detail}, nil
	}
	return tokenState{OK: true}, nil
}

func actionDropIn(in *inspected) engine.Action {
	return engine.Action{
		Kind:        "mkinitcpio_dropin",
		Target:      in.DropInPath,
		Description: "write the systemd/sd-encrypt mkinitcpio drop-in with TPM2-capable HOOKS",
	}
}

func actionCmdline(in *inspected) engine.Action {
	return engine.Action{
		Kind:   "kernel_cmdline",
		Target: in.CmdlinePath,
		Description: fmt.Sprintf("ensure `rd.luks.name=%s=root` and `rd.luks.options=%s=discard,no-read-workqueue,tpm2-device=auto` in the kernel cmdline",
			in.UUID, in.UUID),
	}
}

func actionRebuild(in *inspected) engine.Action {
	return engine.Action{
		Kind:        "boot_rebuild",
		Target:      in.cfg.kernelPackage(),
		Description: fmt.Sprintf("run `omarchy boot rebuild %s` to regenerate signed boot entries (reboot required)", in.cfg.kernelPackage()),
	}
}

func actionRefresh(in *inspected, reason string) engine.Action {
	desc := fmt.Sprintf("refresh TPM2 LUKS token bound to PCRs %s with `systemd-cryptenroll --wipe-slot=tpm2 --tpm2-device=auto --tpm2-pcrs=%s %s` (prompts for the current LUKS passphrase; password keyslots are preserved)",
		in.cfg.pcrs(), in.cfg.pcrs(), in.Device)
	if reason != "" {
		desc += " — " + reason
	}
	return engine.Action{
		Kind:        "tpm2_refresh",
		Target:      in.Device,
		Description: desc,
	}
}

func actionNonRootVerify(in *inspected) engine.Action {
	return engine.Action{
		Kind:        "tpm2_verify",
		Target:      in.Device,
		Description: "verify the root LUKS TPM2 token as root, refresh it if missing/stale, and write the verification stamp (may prompt for the LUKS passphrase)",
	}
}

func actionStatusStamp(in *inspected) engine.Action {
	return engine.Action{
		Kind:        "status_stamp",
		Target:      in.StatusPath,
		Description: "write the world-readable TPM verification status stamp (no secrets)",
	}
}

func configActions(in *inspected) []engine.Action {
	actions := make([]engine.Action, 0, 3)
	if !in.DropInOK {
		actions = append(actions, actionDropIn(in))
	}
	if !in.CmdlineOK {
		actions = append(actions, actionCmdline(in))
	}
	if len(actions) > 0 || rebootPending(in) {
		actions = append(actions, actionRebuild(in))
	}
	return actions
}

func nonRootPlan(in *inspected, env *engine.Env) engine.Plan {
	changes := configActions(in)
	cfgChanged := len(changes) > 0
	if cfgChanged || !stampOK(in) {
		if cfgChanged {
			changes = append(changes, engine.Action{
				Kind:        "tpm2_verify",
				Target:      in.Device,
				Description: "verify the root LUKS TPM2 token as root (refreshing it if missing/stale, which may prompt for the LUKS passphrase) and write the verification stamp",
			})
		} else {
			changes = append(changes, actionNonRootVerify(in))
		}
	}

	plan := engine.Plan{
		Status:       engine.StateSatisfied,
		Summary:      "TPM2 LUKS auto-unlock is configured and verified",
		Changes:      changes,
		RequiresRoot: len(changes) > 0,
	}
	if len(changes) > 0 {
		plan.Status = engine.StatePending
		filesChanged := !in.DropInOK || !in.CmdlineOK
		switch {
		case filesChanged && !stampOK(in):
			plan.Summary = "configure TPM2 boot files, rebuild linux-omarchy (reboot required), verify/refresh the TPM2 LUKS token and write the verification stamp (root required)"
		case filesChanged:
			plan.Summary = "configure TPM2 boot files, rebuild linux-omarchy (reboot required), and verify the TPM2 LUKS token (root required)"
		case rebootPending(in):
			plan.Summary = "retry the pending linux-omarchy boot rebuild (a previous rebuild failed; reboot required afterwards) and write the verification stamp (root required)"
		case !stampOK(in):
			plan.Summary = "verify the TPM2 LUKS token and update the verification stamp (root required; may refresh a stale token and prompt for the LUKS passphrase)"
		}
		if !env.IsRoot {
			plan.RootArgv = in.cfg.rootArgv()
		}
	}
	return plan
}

func rootPlan(ctx context.Context, env *engine.Env, in *inspected) (engine.Plan, error) {
	ts, err := inspectToken(ctx, env, in)
	if err != nil {
		return engine.Plan{}, err
	}
	cfgChanged := !in.DropInOK || !in.CmdlineOK
	needsRebuild := cfgChanged || rebootPending(in)

	changes := configActions(in)
	if !ts.OK {
		changes = append(changes, actionRefresh(in, ts.Reason))
	}
	if !stampOK(in) || needsRebuild {
		changes = append(changes, actionStatusStamp(in))
	}

	plan := engine.Plan{
		Status:       engine.StateSatisfied,
		Summary:      "TPM2 LUKS auto-unlock is configured and verified",
		Changes:      changes,
		RequiresRoot: len(changes) > 0,
	}
	if len(changes) > 0 {
		plan.Status = engine.StatePending
		parts := make([]string, 0, 3)
		if cfgChanged {
			parts = append(parts, "configure TPM2 boot files and rebuild "+in.cfg.kernelPackage()+" (reboot required)")
		} else if rebootPending(in) {
			parts = append(parts, "retry the pending boot rebuild of "+in.cfg.kernelPackage()+" (reboot required afterwards)")
		}
		if !ts.OK {
			parts = append(parts, "refresh the TPM2 LUKS token")
		}
		if !stampOK(in) {
			parts = append(parts, "write the TPM verification stamp")
		}
		if len(parts) > 0 {
			plan.Summary = strings.Join(parts, "; ")
		}
	}
	return plan, nil
}

// Plan inspects TPM/boot configuration read-only. Non-root runs use the
// world-readable status stamp and never invoke privileged commands; root runs
// also verify the live LUKS2 TPM token.
func (s *Step) Plan(ctx context.Context, env *engine.Env) (engine.Plan, error) {
	if env.LaptopProfile() {
		return engine.Plan{Status: engine.StateSatisfied, Summary: laptopSkipped, Changes: []engine.Action{}}, nil
	}
	in, err := s.inspectBase()
	if err != nil {
		return engine.Plan{}, err
	}
	if in.UUID == "" {
		return engine.Plan{Status: engine.StateSatisfied, Summary: notEncrypted, Changes: []engine.Action{}}, nil
	}
	if !env.IsRoot {
		return nonRootPlan(in, env), nil
	}
	return rootPlan(ctx, env, in)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".rn-setup-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmpName, path, err)
	}
	cleanup = false
	return nil
}

func existingPerm(path string, fallback os.FileMode) os.FileMode {
	if info, err := os.Stat(path); err == nil {
		return info.Mode().Perm()
	}
	return fallback
}

func backupFile(path string, data []byte, perm os.FileMode) error {
	backupPath := path + ".rn-setup.bak"
	if err := atomicWriteFile(backupPath, data, perm); err != nil {
		return fmt.Errorf("backup %s: %w", path, err)
	}
	return nil
}

func writeStatus(cfg Config, status Status) error {
	data, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return fmt.Errorf("encode TPM status: %w", err)
	}
	data = append(data, '\n')
	if err := atomicWriteFile(cfg.statusPath(), data, 0o644); err != nil {
		return fmt.Errorf("write TPM status stamp: %w", err)
	}
	return nil
}

// Apply writes/updates boot config with backups, persists the pending-rebuild
// flag, rebuilds signed boot entries when config changed (or a previous
// rebuild is still pending), verifies or refreshes the TPM2 token
// interactively, and only then writes the final world-readable status stamp
// (which clears the pending flag).
func (s *Step) Apply(ctx context.Context, env *engine.Env, _ engine.Plan) (engine.ApplyOutcome, error) {
	if env.LaptopProfile() {
		return engine.ApplyOutcome{Message: laptopSkipped}, nil
	}
	in, err := s.inspectBase()
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	if in.UUID == "" {
		return engine.ApplyOutcome{Message: notEncrypted}, nil
	}

	if !env.IsRoot {
		p := nonRootPlan(in, env)
		if len(p.Changes) > 0 {
			return engine.ApplyOutcome{}, &engine.RootRequiredError{
				StepID: ID,
				Reason: p.Summary,
				Argv:   append([]string{"sudo"}, in.cfg.rootArgv()...),
			}
		}
		return engine.ApplyOutcome{Message: "already satisfied; nothing to do"}, nil
	}

	cfgChanged := !in.DropInOK || !in.CmdlineOK
	needsRebuild := cfgChanged || rebootPending(in)

	ts, err := inspectToken(ctx, env, in)
	if err != nil {
		return engine.ApplyOutcome{}, err
	}
	if !needsRebuild && ts.OK && stampOK(in) {
		return engine.ApplyOutcome{Message: "already satisfied; nothing to do"}, nil
	}

	if !ts.OK && !env.Interactive {
		return engine.ApplyOutcome{}, &engine.ManualRequiredError{
			StepID: ID,
			Reason: ts.Reason + "; replacing the token asks for the disk passphrase",
			Argv:   append([]string{"sudo"}, in.cfg.rootArgv()...),
		}
	}

	outcome := engine.ApplyOutcome{}
	applied := make([]engine.Action, 0, 4)

	if !in.DropInOK {
		perm := existingPerm(in.DropInPath, 0o644)
		if in.DropInExists {
			if err := backupFile(in.DropInPath, in.DropInData, perm); err != nil {
				return outcome, err
			}
		}
		if err := atomicWriteFile(in.DropInPath, []byte(DropInContent), perm); err != nil {
			return outcome, fmt.Errorf("write mkinitcpio drop-in: %w", err)
		}
		env.Log("wrote mkinitcpio drop-in %s", in.DropInPath)
		applied = append(applied, actionDropIn(in))
	}

	if !in.CmdlineOK {
		perm := existingPerm(in.CmdlinePath, 0o644)
		if in.CmdlineExists {
			if err := backupFile(in.CmdlinePath, in.CmdlineData, perm); err != nil {
				return outcome, err
			}
		}
		updated := updatedCmdline(in.CmdlineData, in.UUID)
		if err := atomicWriteFile(in.CmdlinePath, updated, perm); err != nil {
			return outcome, fmt.Errorf("update kernel cmdline: %w", err)
		}
		env.Log("updated kernel cmdline %s", in.CmdlinePath)
		applied = append(applied, actionCmdline(in))
	}

	if needsRebuild {
		// Persist the pending flag before rebuilding: if the rebuild (or
		// this process) fails, the next run still sees it and retries the
		// rebuild even though the boot files already match. It is cleared
		// only by the final stamp after a successful rebuild.
		pendingStatus := Status{
			BootID:         in.BootID,
			LuksUUID:       in.UUID,
			Verified:       stampVerified(in),
			TPM2PCRs:       in.cfg.pcrs(),
			RebootRequired: true,
			RebuildPending: true,
			VerifiedAt:     time.Now().UTC().Format(time.RFC3339),
		}
		if err := writeStatus(in.cfg, pendingStatus); err != nil {
			return outcome, fmt.Errorf("persist pending boot rebuild: %w", err)
		}
		env.Log("rebuilding boot entries with omarchy boot rebuild %s", in.cfg.kernelPackage())
		rebuild, err := env.Runner.Run(ctx, "omarchy", "boot", "rebuild", in.cfg.kernelPackage())
		if err != nil {
			return outcome, fmt.Errorf("running omarchy boot rebuild: %w", err)
		}
		if rebuild.ExitCode != 0 {
			detail := detailFrom(rebuild)
			if detail == "" {
				detail = fmt.Sprintf("exit status %d", rebuild.ExitCode)
			}
			return outcome, fmt.Errorf("omarchy boot rebuild %s failed: %s", in.cfg.kernelPackage(), detail)
		}
		applied = append(applied, actionRebuild(in))
	}

	tokenRefreshed := false
	if !ts.OK {
		env.Log("TPM2 token needs attention: %s", ts.Reason)
		env.Log("refreshing the TPM2 token with systemd-cryptenroll (this prompts for your current LUKS passphrase on the TTY)")
		enroll, err := engine.RunInteractive(ctx, env,
			"systemd-cryptenroll",
			"--wipe-slot=tpm2",
			"--tpm2-device=auto",
			"--tpm2-pcrs="+in.cfg.pcrs(),
			in.Device,
		)
		if err != nil {
			return outcome, fmt.Errorf("running systemd-cryptenroll: %w", err)
		}
		if enroll.ExitCode != 0 {
			detail := detailFrom(enroll)
			if detail == "" {
				detail = fmt.Sprintf("exit status %d", enroll.ExitCode)
			}
			return outcome, fmt.Errorf("systemd-cryptenroll refresh failed: %s", detail)
		}
		after, err := inspectToken(ctx, env, in)
		if err != nil {
			return outcome, err
		}
		if !after.OK {
			return outcome, fmt.Errorf("TPM2 token is still not usable after refresh: %s", after.Reason)
		}
		env.Log("TPM2 LUKS token refreshed and verified")
		applied = append(applied, actionRefresh(in, ""))
		tokenRefreshed = true
	}

	// Only write the verification stamp after all work above succeeded.
	status := Status{
		BootID:         in.BootID,
		LuksUUID:       in.UUID,
		Verified:       true,
		TPM2PCRs:       in.cfg.pcrs(),
		RebootRequired: needsRebuild,
		VerifiedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeStatus(in.cfg, status); err != nil {
		return outcome, err
	}
	env.Log("wrote TPM verification status stamp %s", in.StatusPath)
	applied = append(applied, actionStatusStamp(in))

	outcome.Applied = applied
	switch {
	case needsRebuild && tokenRefreshed:
		outcome.Message = "updated TPM2 boot configuration, refreshed and verified the TPM2 LUKS token; reboot required to use the updated signed boot entries"
	case needsRebuild:
		outcome.Message = "updated TPM2 boot configuration and verified the TPM2 LUKS token; reboot required to use the updated signed boot entries"
	case tokenRefreshed:
		outcome.Message = "refreshed and verified the TPM2 LUKS token; status stamp updated"
	default:
		outcome.Message = "TPM2 LUKS token verified; status stamp updated"
	}
	return outcome, nil
}

// Verify checks boot config and TPM postconditions read-only. Root verifies
// the live token (metadata PCRs + test-passphrase); non-root checks the
// current-boot status stamp without invoking privileged commands.
func (s *Step) Verify(ctx context.Context, env *engine.Env) (engine.VerifyResult, error) {
	if env.LaptopProfile() {
		return engine.VerifyResult{StepID: ID, OK: true}, nil
	}
	in, err := s.inspectBase()
	if err != nil {
		return engine.VerifyResult{}, err
	}
	if in.UUID == "" {
		return engine.VerifyResult{StepID: ID, OK: true}, nil
	}
	problems := make([]string, 0)
	if !in.DropInOK {
		problems = append(problems, "missing or invalid mkinitcpio drop-in: "+in.DropInPath)
	}
	if !in.CmdlineOK {
		problems = append(problems, fmt.Sprintf("kernel cmdline missing rd.luks.name=%s=root or rd.luks.options=%s=discard,no-read-workqueue,tpm2-device=auto: %s", in.UUID, in.UUID, in.CmdlinePath))
	}
	if rebootPending(in) {
		cmd := engine.ShellJoin(append([]string{"sudo"}, in.cfg.rootArgv()...))
		problems = append(problems, fmt.Sprintf("boot rebuild pending: %s has rebuild_pending set (a previous rebuild failed); run: %s", in.StatusPath, cmd))
	}

	if env.IsRoot {
		ts, err := inspectToken(ctx, env, in)
		if err != nil {
			return engine.VerifyResult{}, err
		}
		if !ts.OK {
			problems = append(problems, ts.Reason)
		}
	} else if !stampOK(in) && !rebootPending(in) {
		cmd := engine.ShellJoin(append([]string{"sudo"}, in.cfg.rootArgv()...))
		if in.Stamp == nil {
			problems = append(problems, fmt.Sprintf("TPM verification status missing: %s (run: %s)", in.StatusPath, cmd))
		} else {
			problems = append(problems, fmt.Sprintf("TPM verification status does not match configured LUKS/PCRs (stamp uuid %q pcrs %q verified %v); run: %s", in.Stamp.LuksUUID, in.Stamp.TPM2PCRs, in.Stamp.Verified, cmd))
		}
	}

	return engine.VerifyResult{
		StepID:   ID,
		OK:       len(problems) == 0,
		Problems: problems,
	}, nil
}
