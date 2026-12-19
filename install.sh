#!/usr/bin/env bash
# install.sh — download, verify (sha256), and install a released rn-setup binary.
# No sudo is ever used; the default destination is ${XDG_BIN_HOME:-$HOME/.local/bin}.

set -euo pipefail

REPO="${RN_SETUP_REPO:-rmnicola/rn-setup}"
BASE_URL="${RN_SETUP_BASE_URL:-https://github.com}"
RELEASES_URL="${BASE_URL%/}/${REPO}/releases"

version="${VERSION:-}"
install_dir="${XDG_BIN_HOME:-$HOME/.local/bin}"
tmp_dir=""

usage() {
  cat <<'EOF'
Usage: install.sh [--version <tag>] [--dir <directory>]

Download the rn-setup release binary for this Linux machine, verify its
sha256 checksum against checksums.txt, and install it without sudo.

Options:
  --version <tag>   Release tag to install (for example v0.1.0). Defaults to
                    the latest release; may also be set via the VERSION env var.
  --dir <dir>       Installation directory (default: ${XDG_BIN_HOME:-$HOME/.local/bin}).
  -h, --help        Show this help.

Environment:
  VERSION                Default release tag when --version is not given.
  XDG_BIN_HOME           Default installation directory when --dir is not given.
  RN_SETUP_REPO          GitHub repo owner/name (default: rmnicola/rn-setup).
  RN_SETUP_BASE_URL      Base URL for releases (default: https://github.com).

After installation the script prints the installed binary's version.
EOF
}

die() {
  printf 'install.sh: error: %s\n' "$*" >&2
  exit 1
}

log() {
  printf '==> %s\n' "$*" >&2
}

cleanup() {
  if [[ -n "$tmp_dir" && -d "$tmp_dir" ]]; then
    rm -rf -- "$tmp_dir"
  fi
}
trap cleanup EXIT

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      [[ $# -ge 2 ]] || die "--version requires a value"
      version="$2"
      shift 2
      ;;
    --version=*)
      version="${1#--version=}"
      shift
      ;;
    --dir)
      [[ $# -ge 2 ]] || die "--dir requires a value"
      install_dir="$2"
      shift 2
      ;;
    --dir=*)
      install_dir="${1#--dir=}"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      usage >&2
      die "unknown argument: $1"
      ;;
  esac
done

[[ -n "$install_dir" ]] || die "installation directory is empty"
[[ -n "${HOME:-}" ]] || die "HOME is not set"

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -- "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 -- "$1" | awk '{print $1}'
  else
    die "sha256sum or shasum is required"
  fi
}

os="$(uname -s)"
case "$os" in
  Linux) ;;
  *) die "unsupported operating system: $os (only Linux releases are published)" ;;
esac

machine="$(uname -m)"
case "$machine" in
  x86_64|amd64) arch="amd64" ;;
  aarch64|arm64) arch="arm64" ;;
  *) die "unsupported architecture: $machine (supported: amd64, arm64)" ;;
esac

resolve_latest_tag() {
  local effective
  effective="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "${RELEASES_URL}/latest")" ||
    die "failed to resolve latest release tag from ${RELEASES_URL}/latest"
  effective="${effective%/}"
  local tag="${effective##*/}"
  [[ -n "$tag" && "$tag" != "latest" ]] || die "could not determine latest release tag from ${effective}"
  printf '%s\n' "$tag"
}

if [[ -z "$version" ]]; then
  version="$(resolve_latest_tag)"
fi
version="${version#v}"
tag="v${version}"
[[ "$tag" =~ ^v[A-Za-z0-9._-]+$ ]] || die "invalid release tag: $tag (expected something like v0.1.0)"

asset="rn-setup_${tag}_linux_${arch}.tar.gz"
download_url="${RELEASES_URL}/download/${tag}"
tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/rn-setup-install.XXXXXX")"

log "downloading ${asset} (${tag}, linux/${arch})"
curl -fsSL --retry 3 -o "${tmp_dir}/${asset}" "${download_url}/${asset}" ||
  die "failed to download ${download_url}/${asset}"
curl -fsSL --retry 3 -o "${tmp_dir}/checksums.txt" "${download_url}/checksums.txt" ||
  die "failed to download ${download_url}/checksums.txt"

expected="$(awk -v file="$asset" '$2 == file || $2 == "*" file { print $1; exit }' "${tmp_dir}/checksums.txt")"
[[ -n "$expected" ]] || die "checksums.txt does not contain an entry for ${asset}"
[[ "$expected" =~ ^[0-9a-fA-F]{64}$ ]] || die "malformed sha256 checksum for ${asset} in checksums.txt"

actual="$(sha256_file "${tmp_dir}/${asset}")"
expected_lc="$(printf '%s' "$expected" | tr 'A-F' 'a-f')"
actual_lc="$(printf '%s' "$actual" | tr 'A-F' 'a-f')"
if [[ "$actual_lc" != "$expected_lc" ]]; then
  die "checksum mismatch for ${asset} (expected ${expected_lc}, got ${actual_lc}); refusing to install"
fi
log "checksum verified (${actual_lc})"

mkdir -p -- "${tmp_dir}/extract"
tar -xzf "${tmp_dir}/${asset}" -C "${tmp_dir}/extract"
binary="${tmp_dir}/extract/rn-setup"
[[ -f "$binary" ]] || die "archive ${asset} did not contain the rn-setup binary"

mkdir -p -- "$install_dir"
dest="${install_dir}/rn-setup"
install -m 0755 -- "$binary" "$dest"
chmod +x -- "$dest"
log "installed ${dest}"

"$dest" version
