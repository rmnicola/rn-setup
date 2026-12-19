# rn-setup

`rn-setup` is a single Go binary for post-install setup on Omarchy machines. It
has one shared, testable step engine and two frontends:

- **Human TUI** (Bubble Tea + Lip Gloss + Bubbles): choose steps, preview the
  plan, toggle dry-run, confirm destructive actions, watch progress, apply and
  verify.
- **Agent CLI** (non-interactive, JSON-capable): `list`, `plan`, `apply`,
  `verify`, `status` with deterministic exit codes, no prompts, and no silent
  privilege escalation.

The first implemented step is `cleanup` (remove selected Omarchy preinstalled
packages and desktop launchers). Future steps (`links`, `zsh`, `apps`, `git`,
etc.) plug into the same engine.

## Architecture

```text
cmd/rn-setup/              main: wires version, CLI and TUI
internal/
  engine/                  step interface, Plan/Action/Result types, engine
  system/                  real OS env: $HOME, ExecRunner, euid
  steps/
    steps.go               step registry (canonical execution order)
    cleanup/               cleanup step + tests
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
  It shows the exact command (e.g. `sudo pacman -Rns --noconfirm -- cliamp`)
  and, only after explicit `y`/`enter`, suspends itself via `tea.ExecProcess`
  and runs that command with `sudo` so sudo can ask for the password
  interactively. After it succeeds, the TUI resumes and finishes remaining
  non-root changes (launchers) and verifies. `pkexec` is never used.
- **Results**: per-step applied actions and verification result; `esc` returns
  to step selection and refreshes status, `v` re-verifies, `q` quits.

Non-TTY invocation of `tui` fails with exit code 2 and does not prompt.

## Agent CLI

Non-interactive, predictable, machine-readable. It never opens the TUI,
never prompts for input/password, and never invokes `sudo` or `pkexec`
automatically.

```sh
rn-setup list   [--json] [--only cleanup]
rn-setup plan   [--json] [--only cleanup]
rn-setup apply  [--json] [--only cleanup] [--dry-run] [--yes]
rn-setup verify [--json] [--only cleanup]
rn-setup status [--json] [--only cleanup]
rn-setup version [--json]
rn-setup help
```

Flags:

| Flag | Meaning |
| --- | --- |
| `--json` | One valid JSON document on stdout; progress logs are suppressed (stderr only for non-JSON errors). |
| `--only <step[,step]>` | Restrict to IDs; comma-separated and/or repeated. Unknown IDs -> `unknown_step` (exit 2). |
| `--dry-run` | For `apply`: report exactly what would change without modifying anything; never requires root. |
| `--yes`, `-y` | Required for non-dry-run destructive `apply` in the CLI (otherwise `confirmation_required`). |
| `-h`, `--help` | Help text. |

Examples:

```sh
# Read-only inspection
rn-setup list --json
rn-setup status --json
rn-setup plan --only cleanup --json
rn-setup verify --json

# Dry-run apply (read-only, no root needed)
rn-setup apply --only cleanup --dry-run --json

# Real apply by an agent/human with authorization
rn-setup apply --only cleanup --yes --json
```

On the real machine, `apply --only cleanup --yes --json` as a normal user with
packages installed returns `root_required` (exit 3) with the exact command to
run, because packages are removed before launchers. If only launchers remain,
no root is required and apply succeeds directly.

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
  has `step_id`, `title`, `status` (`applied`, `satisfied`, `dry_run`),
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

If earlier steps completed before an `apply` error, `results` contains their
partial results. Error codes:

| Code | Exit | Meaning |
| --- | --- | --- |
| `root_required` | 3 | Step needs root; includes `step`, `command`, `argv`. Run the command yourself (or via TUI) and retry. |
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
./bin/rn-setup apply --dry-run --json
./bin/rn-setup status --json
./bin/rn-setup verify --json

bash -n install.sh
```

Unit tests cover cleanup behavior (exact lists, plan/dry-run read-only, apply
with fake pacman runner, symlink launchers, launchers-only without root,
root-required no-touch, idempotent second run, failure verification), the
engine, CLI JSON/exit codes, and TUI view/state transitions. Tests never
touch the real system or run sudo.

## Releases

Push a `v*` tag (for example `v0.1.0`). `.github/workflows/release.yml` runs
vet/tests, builds static `CGO_ENABLED=0` binaries for `linux/amd64` and
`linux/arm64`, packages
`rn-setup_<tag>_linux_<arch>.tar.gz`, generates `checksums.txt` (sha256), and
publishes the GitHub Release with all assets. `install.sh` consumes those
assets.
