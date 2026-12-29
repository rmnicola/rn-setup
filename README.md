# rn-setup

`rn-setup` is a single Go binary for post-install setup on Omarchy machines. It
has one shared, testable step engine and two frontends:

- **Human TUI** (Bubble Tea + Lip Gloss + Bubbles): choose steps, preview the
  plan, toggle dry-run, confirm destructive actions, watch progress, apply and
  verify.
- **Agent CLI** (non-interactive, JSON-capable): `list`, `plan`, `apply`,
  `verify`, `status` with deterministic exit codes, no prompts, and no silent
  privilege escalation.

Implemented steps run in this order (hardware/devices first):

1. `tpm` — desktop TPM2 LUKS auto-unlock (PCR 7), idempotent,
   refreshing a stale/missing TPM2 token while preserving the password keyslot.
2. `openrgb` — ensure `openrgb` is installed and turn off the motherboard Aura
   LED controller (skips machines with no detected device).
3. `keyboard` — install the CIDOO QK61 wired VIA/QMK udev rule and reload
   hidraw rules.
4. `hardware` — install the udev rules, the Bluetooth dongle firmware and the
   keyd remap kept in the Dotfiles checkout, and enable keyd.
5. `cleanup` — remove selected Omarchy preinstalled packages and desktop
   launchers.
6. `links` — symlink every `links.manifest` entry of the Dotfiles checkout into
   `$HOME`, backing up anything already there.
7. `apps` — install the latest Superwhisper dictation, Firefox (and its
   theme), Kodi, Evolution, qBittorrent, Zsh, rn-pad, Yapfast, ZapFast and Quill.
8. `calendar` — add the `tmn73.calendar` shell plugin that the Dotfiles bar
   clock (`rn.clock`) is built on. Connecting Google is manual, with
   `rn-agenda-contas` from Dotfiles.
9. `bitwarden` — manual step: prompt hidden on the TTY and store the
   Bitwarden master password in the session keyring (service `rn-pad`,
   item `bitwarden`) for the rn-pad `LB+RB+R3` chord. Agent/JSON and TUI
   runs return `manual_required` with the exact command instead of
   prompting; the secret is never printed, logged or kept by rn-setup.
10. `aircon` — manual step: capture the LG ThinQ access token of the
   `rn.aircon` bar plugin in the browser. The helper comes from Dotfiles
   via `links`; the token stays in `$XDG_CONFIG_HOME/omarchy/aircon/token`
   (0600). Agent/JSON and TUI runs return `manual_required`.

Future steps (`system config`, `git`, etc.) plug into the same engine.

Machine profile: `RN_SETUP_PROFILE=laptop` selects the laptop profile
(empty/unset is the desktop default). On the laptop the `tpm` step is
skipped entirely (LUKS asks the password at every boot) and the
`hardware` step does not install the rule that disables the onboard
Bluetooth adapter. The profile is carried across the root re-exec of
`hardware`.

## Architecture

```text
cmd/rn-setup/              main: wires version, CLI and TUI
internal/
  engine/                  step interface, Plan/Action/Result types, engine
  system/                  real OS env: $HOME, ExecRunner, euid
  steps/
    steps.go               step registry: tpm, openrgb, keyboard, hardware, cleanup, links, apps, calendar, bitwarden, aircon
    tpm/                   TPM2 LUKS auto-unlock step + tests
    openrgb/               OpenRGB LED off step + tests
    keyboard/              CIDOO QK61 VIA/QMK udev rule step + tests
    hardware/              device files and keyd step + tests
    cleanup/               cleanup step + tests
    links/                 dotfiles symlink step + tests
    apps/                  applications step (releases, Firefox) + tests
    aircon/                manual LG ThinQ sign-in step (browser) + tests
    calendar/              calendar shell plugin step + tests
    bitwarden/             manual keyring secret step (hidden TTY prompt) + tests
  cli/                     non-interactive agent CLI + JSON contract + tests
  tui/                     Bubble Tea human interface + tests
  testutil/                shared test fake for pacman
install.sh                 checksum-verified release installer (no sudo)
.github/workflows/release.yml   tag v* -> static Linux binaries + checksums
Makefile                   build / test / vet / fmt / check
```

Key rules of the engine:

- `Plan` and `Verify` are strictly read-only.
- `Plan` returns concrete `changes` (machine-readable actions), whether root
  is required **for the current state**, and the exact `root_argv`/`root_command`.
- `Apply` is idempotent and re-inspects the machine before acting.
- A step whose package work already completed requires no root when only
  non-root changes remain (e.g. only launchers left).
- `HOME` is bound from `$HOME`; `OMARCHY_SETUP_APPLICATIONS_DIR` overrides the
  default `$HOME/.local/share/applications`; external commands go through an
  injectable `Runner`, so tests use a temp HOME and a fake package runner.
- Hardware steps inject their paths/config through step constructors
  (`tpm.NewWithConfig`, `keyboard.NewWithConfig`) so tests use temp root/status
  paths and never touch the real system. `links.NewWithConfig` injects the
  Dotfiles checkout and clock; `apps.NewWithConfig` injects the HTTP client and
  GitHub base URLs.
- Non-root Plan/Verify never prompt or invoke privileged commands. Steps that
  need root use the engine's `root_required` contract with the exact command;
  the TUI shows it and runs it with `sudo` only after explicit confirmation.

## Install from a release

Releases ship static Linux binaries (`CGO_ENABLED=0`) for `linux/amd64` and
`linux/arm64`:

- `rn-setup_<tag>_linux_<arch>.tar.gz`
- `checksums.txt` (sha256)

Install without sudo to `${XDG_BIN_HOME:-$HOME/.local/bin}/rn-setup`:

```sh
curl -fsSLO https://raw.githubusercontent.com/rmnicola/rn-setup/main/install.sh
bash install.sh                       # latest release
bash install.sh --version v0.1.0      # specific tag (or VERSION=v0.1.0)
bash install.sh --dir ~/bin           # override destination directory
```

`install.sh` downloads the asset and `checksums.txt`, verifies sha256 before
installing, refuses to install on mismatch, runs `install -m 0755`, and prints
the installed binary's version. It never invokes sudo. Overrides
`RN_SETUP_REPO` and `RN_SETUP_BASE_URL` exist for forks/testing.

## Human TUI

Run `rn-setup` with no arguments on a TTY (or `rn-setup tui`).

- **Step selection**: `↑/↓` or `j/k` move, `space` toggle step, `a` toggle all,
  `enter` preview plan, `d` toggle dry-run, `v` verify selected (read-only),
  `q` quit. Each row shows status (`pending`/`satisfied`), `destructive` and
  `needs root` tags, pending change count and description.
- **Plan preview**: shows exactly what would be removed/changed and any root
  command that would be needed. `d` toggles dry-run, `↑/↓` scroll, `enter`
  applies (or dry-runs with no changes), `esc` goes back.
- **Destructive confirmation**: when applying destructive changes (and not in
  dry-run), the TUI lists what will be removed and requires `y`/`enter` to
  confirm (`n`/`esc` cancels).
- **Applying**: spinner and live logs. Dry-run never modifies the machine.
- **Root confirmation**: if a step needs root, the TUI does **not** escalate.
  It shows the exact command (e.g. `sudo pacman -Rns --noconfirm -- cliamp`,
  `sudo pacman -S --noconfirm --needed openrgb`, or the self-exec commands
  `sudo /path/to/rn-setup apply --only tpm --yes` /
  `sudo /path/to/rn-setup apply --only keyboard --yes`) and, only after
  explicit `y`/`enter`, suspends itself via `tea.ExecProcess` and runs that
  command with `sudo` so sudo (and `systemd-cryptenroll`) can ask for the
  password interactively on the TTY. After it succeeds, the TUI resumes,
  re-runs the steps as the normal user, finishes remaining non-root changes
  and verifies; a step whose root work is done reports `satisfied` so there is
  no root loop. `pkexec` is never used.
- **Results**: per-step applied actions and verification result; `esc` returns
  to step selection and refreshes status, `v` re-verifies, `q` quits.

Non-TTY invocation of `tui` fails with exit code 2 and does not prompt.

## Agent CLI

Non-interactive, predictable, machine-readable. It never opens the TUI,
never prompts for input/password, and never invokes `sudo` or `pkexec`
automatically.

```sh
rn-setup list   [--json] [--only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon]
rn-setup plan   [--json] [--only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon]
rn-setup apply  [--json] [--only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon] [--dry-run] [--yes]
rn-setup verify [--json] [--only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon]
rn-setup status [--json] [--only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon]
rn-setup version [--json]
rn-setup help
```

Flags:

| Flag | Meaning |
| --- | --- |
| `--json` | One valid JSON document on stdout; progress logs are suppressed (stderr only for non-JSON errors). |
| `--only <step[,step]>` | Restrict to IDs; comma-separated and/or repeated. Unknown IDs -> `unknown_step`, an empty value -> `invalid_usage` (exit 2). |
| `--dry-run` | For `apply`: report exactly what would change without modifying anything; never requires root. |
| `--yes`, `-y` | Required for non-dry-run destructive `apply` in the CLI (otherwise `confirmation_required`). |
| `-h`, `--help` | Help text. |

Examples:

```sh
# Read-only inspection
rn-setup list --json
rn-setup status --json
rn-setup plan --only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon --json
rn-setup verify --json

# Dry-run apply (read-only, no root needed)
rn-setup apply --only tpm,openrgb,keyboard,hardware,cleanup,links,apps,calendar,bitwarden,aircon --dry-run --json
rn-setup apply --only cleanup --dry-run --json

# Real apply by an agent/human with authorization
rn-setup apply --only cleanup --yes --json
```

On the real machine, `apply --only cleanup --yes --json` as a normal user with
packages installed returns `root_required` (exit 3) with the exact command to
run, because packages are removed before launchers. If only launchers remain,
no root is required and apply succeeds directly. Likewise `tpm` and `keyboard`
return `root_required` with a self-exec command
(`sudo /path/to/rn-setup apply --only tpm --yes`,
`sudo /path/to/rn-setup apply --only keyboard --yes`), and `openrgb` returns
`sudo pacman -S --noconfirm --needed openrgb` when the package is missing.
`apps` groups its missing packages into a single `sudo pacman -S` command.
Agent mode never prompts or auto-escalates; running the `tpm` root command
interactively is what lets `systemd-cryptenroll` prompt for the current LUKS
passphrase when a token refresh is needed.

### JSON contract

`--json` stdout is always a single JSON document. In JSON mode, human/progress
logs do not go to stdout (they are suppressed; errors are structured JSON on
stdout).

Success outputs:

- `list`: `{"ok":true,"steps":[{"id","title","description","destructive","status","pending_changes","requires_root","root_command?","changes":[...],"error?"}]}`
  where `status` is `pending`, `satisfied` or `error`.
- `plan`: `{"ok":true,"summary":{"steps","pending_steps","pending_changes","requires_root","destructive"},"steps":[Plan...]}`
  where each plan has `step_id`, `title`, `description`, `destructive`,
  `status`, `summary`, `changes` (`[{kind,target,description}]`),
  `requires_root`, and when root is needed `root_argv` +
  `root_command` (e.g. `sudo pacman -Rns --noconfirm -- cliamp ...`).
- `apply`: `{"ok":true,"dry_run":bool,"results":[ApplyResult...]}`. Each result
  has `step_id`, `title`, `status` (`applied`, `satisfied`, `dry_run`, `root_required`, `manual_required`),
  `dry_run`, `destructive`, `requires_root`, `root_command?`, `changes`,
  `applied?`, `message?`, `verify?` (`{step_id,ok,problems?}`).
- `verify`: `{"ok":bool,"results":[{"step_id","ok","problems?"}]}`. `ok` is
  false and exit code is 1 if any step has remaining problems.
- `status`: `{"ok":true,"verified":bool,"steps":[StepStatus...]}` where each
  step has the `list` fields plus `verify_ok` and `problems`.
- `version`: `{"ok":true,"name":"rn-setup","version":"..."}`.

Error outputs (stdout in `--json` mode, stderr in human mode):

```json
{
  "ok": false,
  "error": {
    "code": "root_required",
    "message": "root privileges required for step cleanup: remove 1 package(s) and 1 launcher(s)",
    "step": "cleanup",
    "command": "sudo pacman -Rns --noconfirm -- cliamp",
    "argv": ["sudo", "pacman", "-Rns", "--noconfirm", "--", "cliamp"]
  }
}
```

A step that waits for a person (`root_required` or `manual_required`) does not
hold back the others: `apply` runs the rest, lists each waiting step in `results`
with its `command`, and exits with the error of the first one. Any other error
stops the run, and `results` holds the steps before it. Error codes:

| Code | Exit | Meaning |
| --- | --- | --- |
| `root_required` | 3 | Step needs root; includes `step`, `command`, `argv`. Run the command yourself (or via TUI) and retry. |
| `manual_required` | 5 | Step needs a human on a terminal (e.g. the `bitwarden` secret prompt); includes `step`, `command`, `argv`. Run the command in a terminal; nothing was prompted or changed. |
| `confirmation_required` | 4 | Destructive apply without `--yes`; `command` shows the exact follow-up command. |
| `unknown_step` | 2 | `--only` named an unknown step; `available` lists valid IDs. |
| `invalid_usage` | 2 | Unknown subcommand/flag/missing value. |
| `tui_requires_terminal` | 2 | `tui` invoked without a TTY. |
| `apply_failed` | 1 | Step apply failed (e.g. pacman error). |
| `inspect_failed` | 1 | Read-only inspection failed (e.g. pacman unavailable during plan/verify). |
| `verify_failed` | 1 | Post-apply or command verification failed. |
| `internal_error` / `tui_failed` / `tui_unavailable` | 1 | Environment/TUI setup failure. |

### Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success: `list`/`plan`/`status`, `apply` (including dry-run), or `verify` with all checks passing. |
| `1` | Operational failure: apply error, verify failure, internal error. |
| `2` | Usage error: invalid command/flag, unknown step, TUI requested without a TTY or with `--json`. |
| `3` | `root_required` (structured error, no escalation attempted). |
| `4` | `confirmation_required` (destructive apply needs `--yes`). |
| `5` | `manual_required` (step must be run by hand in a terminal; no prompt attempted). |

## Implemented step: `tpm` (TPM2 LUKS auto-unlock)

Desktop step for the root LUKS2 volume, found from `/proc/cmdline`:
`rd.luks.name=<UUID>=root`, `rd.luks.uuid=`, or `cryptdevice=` (`UUID=`,
`PARTUUID=` as in a fresh Omarchy, `PARTLABEL=`, `LABEL=` or a `/dev` path).
There is no default UUID: an encrypted root that cannot be identified is an
error, and a machine without one has nothing to do.
`Destructive` is false: refreshing replaces only the TPM2 token/keyslot.

- **Boot config** (root writes, backups to `*.rn-setup.bak` only when changing
  an existing file):
  - `/etc/mkinitcpio.conf.d/zz-tpm-systemd.conf` contains
    `HOOKS=(base systemd plymouth autodetect microcode modconf kms keyboard sd-vconsole block sd-encrypt filesystems fsck)`
    (accepts a file whose `HOOKS=` line matches, even without comments).
  - `/etc/kernel/cmdline` contains `rd.luks.name=<UUID>=root` and
    `rd.luks.options=<UUID>=discard,no-read-workqueue,tpm2-device=auto`,
    preserving all other tokens (`cryptdevice=...`, `root=/dev/mapper/root`,
    etc.).
  - When either config changes, root Apply runs
    `omarchy boot rebuild linux-omarchy` (injectable kernel package) and
    reports that a reboot is required.
- **TPM token** (root only): reads LUKS2 token metadata with
  `cryptsetup luksDump --dump-json-metadata <device>` and checks for a
  `systemd-tpm2` token bound to PCR `7`, then tests it with
  `cryptsetup open --test-passphrase --token-only <device>` (non-interactive,
  no passphrase prompt). If missing, stale or bound to the wrong PCRs, root
  Apply runs the interactive refresh
  `systemd-cryptenroll --wipe-slot=tpm2 --tpm2-device=auto --tpm2-pcrs=7 <device>`,
  which prompts for the existing LUKS passphrase on the TTY and preserves
  password keyslots. Without a terminal (or with `--json`) it returns
  `manual_required` before changing anything. PCR 12 (kernel command line) is
  left out too: its `initrd=` path carries a hash that changes on every
  kernel or initramfs update. PCR 9 (kernel/initrd measurements) is deliberately
  not bound on this desktop (sole physical access to the machine; Secure
  Boot still authenticates the kernel), so kernel updates and initramfs
  rebuilds do not invalidate the token. `--unlock` and plaintext
  passphrases are never used.
  After refreshing, the token metadata and `--test-passphrase` are verified
  again.
- **Status stamp**: only after success root Apply atomically writes
  `/var/lib/rn-setup/tpm-status.json` (mode 0644, world-readable, no secrets)
  containing `boot_id`, `luks_uuid`, `verified`, `tpm2_pcrs`, `verified_at`
  and optional `reboot_required`/`rebuild_pending`. The 0644 mode is
  deliberate and accepted: the stamp carries no secret (a boot id, a disk
  UUID, PCR numbers and booleans), and non-root Plan/Verify must be able
  to read it without sudo — restricting it to root would make the stamp
  unreadable for them and the plan permanently pending.
- **Non-root behavior**: Plan/Status/Verify read only world-readable files
  (`/etc/...`, `/proc/cmdline`, `/proc/sys/kernel/random/boot_id`, the status
  stamp) and never prompt or run `cryptsetup`. If configs are missing/wrong or
  the stamp is missing or does not match the configured LUKS UUID/PCRs,
  Plan reports pending root changes with the exact command
  `sudo <resolved-exe> apply --only tpm --yes` (root flow uses the actual
  executable path, not literal `/proc/self/exe`, so `sudo` does not re-exec
  itself). The stamp is a one-time verification record: its `boot_id` is
  informational and is **not** required to match the current boot, so
  Plan stays satisfied across reboots (desktop decision). After Omarchy
  updates that change the PCR 7 measurement, the password fallback still
  boots, and re-running `rn-setup` as root detects the stale token,
  refreshes it, verifies it and rewrites the stamp.
- **Verify**: root verifies boot config plus live token metadata and
  `--test-passphrase`; non-root verifies boot config plus a verified stamp
  matching the configured LUKS UUID and PCR binding (any boot). A refresh failure never writes
  the stamp. Injectable paths/config live in `tpm.Config` (`EtcDir`,
  `ProcDir`, `DevDir`, `StateDir`, `SelfExe`, `KernelPackage`,
  `PCRs`).

## Implemented step: `openrgb`

- **Package**: checked with `pacman -Q openrgb`. If missing, Plan shows a
  `package_install` change, `RequiresRoot: true`, and
  `root_argv ["pacman", "-S", "--noconfirm", "--needed", "openrgb"]` (engine
  prefixes `sudo`). The TUI root flow runs that install command, then re-runs
  the step as the normal user; agent mode returns `root_required`. Root Apply
  can also install and continue in one run. If the package was just
  installed, the TUI root flow finishes the LED change on the re-run; a
  direct root Apply installs then turns the device off and verifies.
- **Device detection**: with the package installed, runs read-only
  `openrgb --list-devices` and parses lines like
  `0: ASUS TUF GAMING B550M-PLUS WIFI II` (prefers device 0, otherwise the
  first detected device).
- **Turning off**: if a device exists and the per-user marker
  `~/.local/state/rn-setup/openrgb-off` is absent or names a different
  device/board, Plan includes `openrgb_off` ("Turn off <device> with
  `openrgb -d 0 -m Off`") and Apply runs `openrgb -d <id> -m Off`, requires
  exit 0, then atomically writes the marker (mode 0600, content
  `<id>\t<name>`). No root is needed after the package is installed (the
  package's udev rule grants access). Dry-run never runs the off command or
  writes the marker.
- **No device (e.g. laptop)**: satisfied/skipped without failure, with a
  summary explaining no RGB device was detected; Verify is OK.
- **Verify** checks the package is installed, the device is detected, and the
  marker matches the current device (or no device detected -> OK). Re-running
  is idempotent: once the marker matches, Plan has no changes and Apply is a
  no-op.

## Implemented step: `keyboard` (CIDOO QK61 VIA/QMK udev rule)

Step ID `keyboard`. Installs the exact udev rule
`/etc/udev/rules.d/60-cidoo-qk61.rules`:

```udev
# CIDOO QK61 wired — VIA/QMK raw HID (usage page 0xFF60)
KERNEL=="hidraw*", SUBSYSTEM=="hidraw", ATTRS{idVendor}=="36b0", ATTRS{idProduct}=="3035", TAG+="uaccess"
```

- **Plan/Verify** are read-only: compare file contents (trailing newline
  normalized). Missing or different content -> pending change; exact match ->
  satisfied/Verify OK.
- **Apply** (root) writes the rule atomically (backing up a different existing
  file to `*.rn-setup.bak`) and runs, in order:
  `udevadm control --reload-rules`,
  `udevadm trigger --action=change --subsystem-match=hidraw`, and
  `udevadm settle`. No package installs and no prompts besides sudo.
- **Non-root** returns `RootRequiredError` with the exact self-exec command
  `sudo <resolved-exe> apply --only keyboard --yes`, so the TUI root flow
  works and re-runs the step as the user afterwards (satisfied, no loop).
  Injectable `EtcDir`/`SelfExe` live in `keyboard.Config`.

## Implemented step: `cleanup`

Mirrors the decisions in `rmnicola/Dotfiles` `setup/modules/cleanup.sh`:

- **Packages** (removed only if installed, via
  `pacman -Rns --noconfirm -- <installed subset>`): `cliamp`,
  `libreoffice-fresh`, `flowtunes`. Absent packages are skipped; root is
  required only when at least one package is installed; after removal each
  package is checked to be gone.
- **Desktop launchers** removed from `$HOME/.local/share/applications`
  (override with `OMARCHY_SETUP_APPLICATIONS_DIR`): `Basecamp.desktop`,
  `ChatGPT.desktop`, `Discord.desktop`, `Google Contacts.desktop`,
  `Google Maps.desktop`, `Google Messages.desktop`, `Google Photos.desktop`,
  `HEY.desktop`, `Netflix.desktop`, `Spotify.desktop`, `WhatsApp.desktop`,
  `X.desktop`, `YouTube.desktop`, `Zoom.desktop`, `Game Vibes.desktop`.
  Symlinks are removed too.
- **Kept untouched**: `aether`, `pinta`, `obsidian`, `omacut`, `monologue`,
  `omacalc`, `omawrite`, `hype`, `signed`, `fantasi`, `Activity Monitor`
  (`btop`), `Herdr`, agents, and all other launchers/packages.
- The Omarchy marker `~/.local/state/omarchy/preinstalls-removed` is **not**
  created.

Order of operations matches the shell module: packages first, then launchers.
If root is needed and unavailable (agent CLI), nothing is touched and
`root_required` is returned.

## Implemented step: `links` (dotfiles symlinks)

Port of `setup/modules/links.sh` from `rmnicola/Dotfiles`. Never needs root.

- **Checkout**: `$DOTFILES_DIR`, or `~/Documents/Dotfiles` by default. A missing
  checkout, manifest or source file is an error.
- **Manifest**: each `links.manifest` line is `<source> <target>`, linking
  `$HOME/<target>` to `<checkout>/config/<source>`. Blank and `#` lines are
  skipped. Any other field count, paths escaping their root, and duplicate or
  nested targets are errors, reported before anything changes.
- **Per entry**: a symlink already pointing to the source is left alone; a
  missing target is linked; any other file, directory or symlink is first moved
  to `~/.local/state/dotfiles/backups/<YYYYmmdd-HHMMSS>/<target>`. An existing
  backup directory is never reused.
- A target whose parent directory is itself a link into the checkout is
  refused, because backing it up would move the versioned file.
- **Copy-seeds** (files whose live writers own the content) are copied from
  `config/` only when the live target is absent, never symlinked or restored:
  `omarchy/shell.json`, `omarchy-plume/settings.json`,
  `omarchy-plume/looks.json`, `omarchy-todoist/views.json` and
  `rn-pad-tv/config.json`. A regular live file verifies regardless of
  divergence; a legacy symlink is converted to a copy, and any other type is
  refused.
- **Verify** lists each missing or wrong link and each missing/wrong seed.

## Implemented step: `apps`

Port of `setup/modules/apps.sh` from `rmnicola/Dotfiles`. Versions are never
pinned.

- **Packages** (root): the missing ones of `superwhisper-bin`, `firefox`,
  `kodi-gles`, `kodi-addon-peripheral-joystick`, `evolution`, `qbittorrent`,
  `steam-devices` (controller and uinput access for rn-pad), `zsh`,
  `zsh-syntax-highlighting`, `zsh-completions` (the login shell set up in Dotfiles),
  `python-icalendar` and `python-recurring-ical-events` are installed by one `pacman -S --noconfirm --needed -- <missing>` command, so there is a
  single authorization. Everything below runs as the normal user; a root run
  installs the packages and then asks to re-run as the user.
- **Superwhisper dictation**: when `~/.config/omarchy/defaults/dictation` is
  not `superwhisper`, runs
  `omarchy install dictation superwhisper --background`. That installer
  configures the user's own session and owns the shortcuts, which is why it is
  not run with `sudo`.
- **Firefox theme**: sets `extensions.activeThemeID` to
  `default-theme@mozilla.org` in the default profile's `user.js`. Skipped, with
  a note, until Firefox has created a profile.
- **rn-pad**: compares `~/.local/bin/rn-pad` with the sha256 published in the
  latest `rmnicola/rn-pad` release and replaces it only when they differ. A local
  build whose `rn-pad --version` is not older than the release is kept, and the
  plan says so. If
  `~/.config/systemd/user/rn-pad.service` exists it is enabled, and restarted
  only when the binary changed.
- **Yapfast and ZapFast**: `yapfast-bin` and `zapfast-bin` from the AUR, with
  `omarchy pkg aur add`, which updates them along with the system. It runs as the
  user and asks for the sudo password, so it comes last and, without a terminal,
  returns `manual_required` with the command.
- **Network**: Plan reads release metadata only. If that lookup fails, the app
  is reported as pending with the reason, so planning works offline, and Apply
  fails. Verify is local only and does not report outdated versions.

## Adding a step

1. Create `internal/steps/<id>/<id>.go` implementing `engine.Step`:
   `ID`, `Title`, `Description`, `Destructive`, `Plan`, `Apply`, `Verify`.
2. `Plan` must only inspect (e.g. `env.Runner.Run`, `os.Lstat`) and return
   `Changes`, `Summary`, `RequiresRoot`, and `RootArgv` when privileged work is
   needed. `Verify` must only check postconditions.
3. `Apply` re-inspects, performs only non-root work when `env.IsRoot` is false,
   and returns `*engine.RootRequiredError` with `Argv` including `sudo` before
   touching anything if root is needed. Never call `sudo`/`pkexec` yourself.
   Use `env.Log` for progress logs.
4. Register the step in `internal/steps/steps.go` in execution order.
5. Add tests under the step package using temp `HOME` and
   `internal/testutil.FakeRunner` (or your own fake `Runner`), covering plan,
   dry-run non-mutation, apply, root-required, idempotency and verify.
6. Mark `Destructive()` true when the step deletes data so both TUI and CLI
   confirmation gates apply; update this README.
7. For steps needing root file writes plus commands, use the self-exec pattern
   (`sudo <resolved-exe> apply --only <step> --yes`) or a concrete command in
   `RootArgv`; keep paths/config injectable via step constructors and never
   call `sudo`/`pkexec` from step code.

## Development and tests

Requires Go (Go 1.27+; module declares `go 1.27.5`).

```sh
gofmt -w ./cmd ./internal
go vet ./...
go test ./...
make check                     # fmt-check + vet + test
make build                     # -> bin/rn-setup (version "dev")
make build VERSION=v0.1.0      # embeds version

# Safe read-only smoke tests on the real machine
./bin/rn-setup --help
./bin/rn-setup list --json
./bin/rn-setup plan --json
./bin/rn-setup plan --only tpm,openrgb,keyboard --json
./bin/rn-setup apply --only tpm,openrgb,keyboard --dry-run --json
./bin/rn-setup apply --dry-run --json
./bin/rn-setup status --json
./bin/rn-setup verify --json

bash -n install.sh
```

Unit tests cover step registry order (`tpm`, `openrgb`, `keyboard`, `cleanup`,
`links`, `apps`, `bitwarden`),
bitwarden plan/apply/verify with injected prompt/store fakes (manual-required
outside a human TTY run, nothing stored on prompt error, secret never in
outcomes),
TPM plan/apply/verify with fake runner and temp Etc/Proc/Dev/State paths
(config backup/rebuild, stale-token refresh, status stamp, dry-run, root
re-exec flow without loops), OpenRGB package install / device off / marker /
no-device laptop skip / dry-run / idempotency, keyboard udev rule plan/apply/
verify/udevadm failures/dry-run, cleanup behavior (exact lists, plan/dry-run
read-only, apply with fake runner, symlink launchers, launchers-only without
root, root-required no-touch, idempotent second run, failure verification),
links (fresh, idempotent, backups, wrong symlinks, invalid manifests), apps
(against a local HTTP server faking GitHub: checksums, markers, rn-pad service,
grouped root command, Firefox theme, offline behavior),
the engine, CLI JSON/exit codes, and TUI view/state transitions. Tests never
touch the real system or run sudo.

## Implemented step: `bitwarden` (manual, session-keyring secret)

Stores the Bitwarden master password in the session keyring (GNOME Keyring
via `secret-tool store`, service `rn-pad`, item `bitwarden`) so the rn-pad
`LB+RB+R3` chord can type it on demand. Rules:

- The secret is typed only by a human at a hidden `/dev/tty` prompt (echo
  off, confirmation twice) in a human CLI run (`rn-setup apply --only
  bitwarden --yes` in a terminal) and piped over stdin to `secret-tool`.
  It is never accepted via argv/flags/environment, and never printed,
  logged or persisted by rn-setup; the keyring owns it (persistent across
  reboots, unlocked automatically at graphical login).
- Agent/`--json` runs, piped runs and the TUI never prompt: `apply`
  returns `manual_required` (exit 5) with the exact command to run by hand.
- `plan`/`list`/`status`/`verify` only check whether the item resolves
  (5s lookup timeout); they report presence, never the value.
- Satisfied once the item resolves, so re-runs are no-ops. The keyring
  coordinates can be overridden with `RN_SETUP_BITWARDEN_SERVICE` /
  `RN_SETUP_BITWARDEN_ITEM` (testing against a scratch item).
- Remove the secret with `secret-tool clear service rn-pad item bitwarden`
  (or the Dotfiles helper `rn-pad-bitwarden-set --clear`).

## Releases

Push a `v*` tag (for example `v0.1.0`). `.github/workflows/release.yml` runs
vet/tests, builds static `CGO_ENABLED=0` binaries for `linux/amd64` and
`linux/arm64`, packages
`rn-setup_<tag>_linux_<arch>.tar.gz`, generates `checksums.txt` (sha256), and
publishes the GitHub Release with all assets. `install.sh` consumes those
assets.
