#!/usr/bin/env bash
# hstun installer and manager (Debian/Ubuntu first; dnf/yum/pacman for the packages it needs).
#
#   bash <(curl -Ls https://raw.githubusercontent.com/OWNER/hstun/main/install.sh)
#
# While the repository is private both the script and the release need a token with read access:
#   export GITHUB_TOKEN=...   # fine-grained token, Contents: read
#   bash <(curl -Ls -H "Authorization: Bearer $GITHUB_TOKEN" https://raw.githubusercontent.com/OWNER/hstun/main/install.sh)
#
# One command, two roles (one role per instance, any number of instances with --name):
#   install.sh exit   [flags]   the server side: listens, is the exit (the outside host)
#   install.sh entry  [flags]   the client side: owns the client-facing ports (the restricted host)
#   hstun-ctl status|logs|restart|update|show-join|show-secret|uninstall   after installing
# Run it with no arguments for a menu. Every question has a flag or an HSTUN_* environment variable,
# so it runs unattended with --yes. See README.md ("Install").
set -Eeuo pipefail
ORIG_PWD="${PWD:-}" # where the user's shell is, to warn when we delete that directory
# run from a directory that was just deleted (uninstall --purge from inside /etc/hstun): move out of it, quietly
pwd >/dev/null 2>&1 || cd / 2>/dev/null || true

INSTALLER_VERSION="0.12.5"
REPO="${HSTUN_REPO:-HamidrezaTg/hstun}"
WANT_VERSION="${HSTUN_VERSION:-}"
TOKEN="${GITHUB_TOKEN:-${GH_TOKEN:-}}"

# Directories can be moved for staging and tests (HSTUN_TEST=1 also skips users, packages, systemd and the firewall).
TEST="${HSTUN_TEST:-0}"
ETC_BASE="${HSTUN_ETC_BASE:-/etc}"
BIN_DIR="${HSTUN_BIN_DIR:-/usr/local/bin}"
SHARE_DIR="${HSTUN_SHARE_DIR:-/usr/share/hstun}"
WWW_DIR="${HSTUN_WWW_DIR:-/var/www}"
SYSTEMD_DIR="${HSTUN_SYSTEMD_DIR:-/etc/systemd/system}"
STATE_BASE="${HSTUN_STATE_BASE:-/var/lib}"
SVC_USER="${HSTUN_USER:-hstunsvc}"

# ---------- output ----------
if [ -t 1 ]; then R=$'\e[31m'; G=$'\e[32m'; Y=$'\e[33m'; B=$'\e[1m'; D=$'\e[2m'; N=$'\e[0m'; else R=; G=; Y=; B=; D=; N=; fi
info() { printf '%s\n' "${G}[hstun]${N} $*"; }
warn() { printf '%s\n' "${Y}[hstun] warning:${N} $*" >&2; }
die() { printf '%s\n' "${R}[hstun] error:${N} $*" >&2; exit 1; }
# shellcheck disable=SC2154  # rc is set inside the trap string
# a failed first install removes what it wrote (rollback_fresh); the menu runs actions in a subshell and sets this trap again there
EXIT_TRAP='rc=$?; [ "$rc" = 0 ] || rollback_fresh; [ -n "${STAGE:-}" ] && rm -rf "$STAGE"; exit $rc'
# shellcheck disable=SC2064  # EXIT_TRAP is a single-quoted body; it is meant to be expanded when the trap fires
trap "$EXIT_TRAP" EXIT
trap 'exit 130' INT # Ctrl+C, hang-up or kill end the script normally, so the EXIT trap (rollback, temp files) always runs
trap 'exit 143' TERM HUP

# ---------- input ----------
YES=0
TTY=""
if [ -t 0 ]; then TTY=/dev/stdin; elif [ -r /dev/tty ] && (: </dev/tty) 2>/dev/null; then TTY=/dev/tty; fi
if [ -n "${HSTUN_TTY:-}" ]; then TTY=$HSTUN_TTY; fi # tests feed answers from a file
if [ -n "$TTY" ]; then exec 9<"$TTY"; fi # one descriptor for every prompt, so a file of answers is read in order

# ask VAR "prompt" [default] [optional]: keeps a value that is already set (flag, env, saved config).
ask() {
  local name=$1 prompt=$2 def=${3-} opt=${4-} ans dv="DEF_$1"
  if [ -n "${!name-}" ]; then return 0; fi
  if [ -n "${!dv-}" ]; then def=${!dv}; fi # the value this instance had before "Change settings"
  if [ "$YES" = 1 ] || [ -z "$TTY" ]; then
    if [ -z "$def" ] && [ -z "$opt" ]; then die "missing value: $prompt (pass the matching flag, see: install.sh help)"; fi
    printf -v "$name" '%s' "$def"
    return 0
  fi
  read -r -p "$prompt${def:+ [$def]}: " ans <&9 || true
  printf -v "$name" '%s' "${ans:-$def}"
  if [ -z "${!name}" ] && [ -z "$opt" ]; then die "a value is required: $prompt"; fi
}
ask_secret() { # VAR "prompt": hidden input
  local name=$1 prompt=$2 ans
  [ -z "$TTY" ] && die "no terminal to read the secret from; use --secret-file or --secret-from"
  read -r -s -p "$prompt: " ans <&9 || true
  echo
  printf -v "$name" '%s' "$ans"
}
confirm() { # "question" [y|n default]
  local q=$1 def=${2:-n} ans
  if [ "$YES" = 1 ]; then return 0; fi
  if [ -z "$TTY" ]; then [ "$def" = y ]; return; fi
  read -r -p "$q [$([ "$def" = y ] && echo Y/n || echo y/N)]: " ans <&9 || true
  ans=${ans:-$def}
  case "$ans" in y | Y | yes) return 0 ;; *) return 1 ;; esac
}

# ---------- system helpers ----------
is_root() { [ "$(id -u)" = 0 ]; }
need_root() { [ "$TEST" = 1 ] || is_root || die "run as root (sudo -i, then run this again)"; }
have() { command -v "$1" >/dev/null 2>&1; }
rand_hex() { openssl rand -hex "$1"; }
rand_path() { printf '/%s/%s' "$(rand_hex 6)" "$(rand_hex 4)"; }
own() { [ "$TEST" = 1 ] && return 0; chown "$@"; }
# a port counts as busy when something listens on it or another (maybe stopped) instance has reserved it
reserved_port() {
  local f
  for f in "$ETC_BASE"/hstun/install.conf "$ETC_BASE"/hstun-*/install.conf; do
    [ -f "$f" ] || continue
    [ "$f" = "$ETC/install.conf" ] && continue
    grep -qE "^(PORT|BACKEND_PORT|ADMIN_PORT)=$1\$" "$f" && return 0
  done
  return 1
}
port_busy() { ss -ltnH "( sport = :$1 )" 2>/dev/null | grep -q . || reserved_port "$1"; }
free_port() { local p=$1; while port_busy "$p"; do p=$((p + 1)); done; echo "$p"; }

PM=""
detect_pm() {
  if have apt-get; then PM=apt; elif have dnf; then PM=dnf; elif have yum; then PM=yum; elif have pacman; then PM=pacman; fi
}
APT_UPDATED=0
pkg_install() {
  [ "$TEST" = 1 ] && return 0
  [ "${HSTUN_SKIP_PKG:-0}" = 1 ] && return 0
  detect_pm
  case "$PM" in
    apt)
      local log; log=$(mktemp)
      if [ "$APT_UPDATED" = 0 ]; then apt-get update -qq >"$log" 2>&1 || { cat "$log" >&2; rm -f "$log"; die "apt-get update failed"; }; APT_UPDATED=1; fi
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@" >"$log" 2>&1 || { cat "$log" >&2; rm -f "$log"; die "could not install: $*"; }
      rm -f "$log" ;;
    dnf) dnf install -y -q "$@" >/dev/null ;;
    yum) yum install -y -q "$@" >/dev/null ;;
    pacman) pacman -S --noconfirm --needed "$@" >/dev/null ;;
    *) die "no supported package manager; install these yourself: $*" ;;
  esac
}
ensure_cmds() { # command[:package] ...
  local spec cmd pkg missing=()
  for spec in "$@"; do
    cmd=${spec%%:*}; pkg=${spec#*:}
    have "$cmd" || missing+=("$pkg")
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    [ "$TEST" = 1 ] && { warn "test mode: not installing ${missing[*]}"; return 0; }
    info "installing requirements: ${missing[*]}"
    pkg_install "${missing[@]}"
  fi
}
detect_arch() {
  case "$(uname -m)" in
    x86_64 | amd64) echo amd64 ;;
    aarch64 | arm64) echo arm64 ;;
    *) die "unsupported CPU: $(uname -m) (amd64 and arm64 are built; build from source with HSTUN_BUILD=1)" ;;
  esac
}
have_systemd() { [ "$TEST" != 1 ] && [ "${HSTUN_SKIP_SYSTEMD:-0}" != 1 ] && [ -d /run/systemd/system ]; }
sysd() { have_systemd || return 0; systemctl "$@"; }

# ---------- release download ----------
STAGE=""
gh_curl() {
  local a=()
  [ -n "$TOKEN" ] && a=(-H "Authorization: Bearer $TOKEN")
  curl -fsSL ${a[@]+"${a[@]}"} "$@"
}
# The Go toolchain for HSTUN_BUILD=1 is checked against the sha256 pinned here for the pinned version and against the one
# go.dev publishes (https://go.dev/dl/?mode=json&include=all) before it is unpacked.
GO_NEED=1.26.11
go_pinned_sha() { case "$1" in amd64) echo 9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec ;; arm64) echo 6c2f29b458b5add0835f18b776f69c8881a6d88428f1484a6da55755e620757e ;; esac; }
ensure_go() {
  local need=$GO_NEED have_v
  have_v=$(go env GOVERSION 2>/dev/null | sed 's/^go//' || true)
  if [ -n "$have_v" ] && [ "$(printf '%s\n%s\n' "$have_v" "$need" | sort -V | head -1)" = "$need" ]; then return 0; fi
  info "Go >= $need is needed to build from source; fetching the official toolchain from go.dev"
  ensure_cmds jq sha256sum
  local arch dir file want pub got; arch=$(detect_arch); dir="$SHARE_DIR/go-toolchain"; file="go${need}.linux-${arch}.tar.gz"
  curl -fsSL -o "$STAGE/$file" "https://go.dev/dl/$file" || die "cannot download $file from go.dev"
  pub=$(curl -fsSL 'https://go.dev/dl/?mode=json&include=all' | jq -r --arg f "$file" '[.[].files[] | select(.filename == $f) | .sha256][0] // empty') || pub=""
  want=$(go_pinned_sha "$arch")
  got=$(sha256sum "$STAGE/$file" | cut -d' ' -f1)
  [ -n "$pub" ] || die "go.dev publishes no sha256 for $file (could not read https://go.dev/dl/?mode=json&include=all); not using it"
  [ "$got" = "$pub" ] || die "$file does not match the sha256 go.dev publishes ($got, want $pub); not using it"
  [ -z "$want" ] || [ "$got" = "$want" ] || die "$file does not match the sha256 pinned in this installer ($got, want $want); not using it"
  info "Go toolchain $file verified (sha256 $got)"
  rm -rf "$dir"; mkdir -p "$dir"
  tar -xzf "$STAGE/$file" -C "$dir" --strip-components=1
  rm -f "$STAGE/$file"
  export PATH="$dir/bin:$PATH"
}
build_from_source() {
  ensure_cmds curl tar
  local ref=${WANT_VERSION:+v${WANT_VERSION#v}}; ref=${ref:-main}
  info "building from source ($REPO@$ref)"
  if [ "$ref" = main ]; then
    warn "UNVERIFIED: a build of the main branch is whatever was pushed last; no checksum, signature or attestation covers it. Prefer a release (unset HSTUN_BUILD), or HSTUN_VERSION=X.Y.Z for a tagged version"
  else
    warn "unverified: GitHub's source tarball of $ref carries no signature; only release assets are checked"
  fi
  gh_curl -o "$STAGE/src.tgz" "https://api.github.com/repos/$REPO/tarball/$ref" || die "cannot download the source (private repository? set GITHUB_TOKEN)"
  mkdir "$STAGE/src"; tar -xzf "$STAGE/src.tgz" -C "$STAGE/src" --strip-components=1
  ensure_go
  local ver; ver=$(sed -n 's/^var version = "\(.*\)"$/\1/p' "$STAGE/src/cmd/hstun/main.go")
  (cd "$STAGE/src" && CGO_ENABLED=0 go build -trimpath -mod=vendor -ldflags "-s -w -X main.version=${ver}" -o "$STAGE/hstun" ./cmd/hstun)
  mkdir -p "$STAGE/share"
  cp "$STAGE/src/install.sh" "$STAGE/share/install.sh"
  cp -r "$STAGE/src/deploy" "$STAGE/share/deploy"
  cp -r "$STAGE/src/deploy/decoy-example" "$STAGE/share/decoy-example"
}
# Release signature (ssh-keygen -Y, namespace hstun-release): the release workflow signs SHA256SUMS into SHA256SUMS.sig when
# the repository secret HSTUN_RELEASE_SIGNING_KEY exists (docs/operations.md). RELEASE_PUBKEY is its public half; once it is
# set, every release from RELEASE_SIGNED_SINCE on must carry a valid signature. Empty: not set up yet.
RELEASE_PUBKEY="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFMCLJPbORC3rq+gKH4OqVwbSq4wZ0sD1f2IcIO8CEFX"
RELEASE_SIGNED_SINCE="0.9.2"
verify_release() { # DIR NAME VERSION [local]: SHA256SUMS (and SHA256SUMS.sig) in DIR; dies when something does not match
  local d=$1 name=$2 ver=$3 key=$RELEASE_PUBKEY since=$RELEASE_SIGNED_SINCE
  if [ "$TEST" = 1 ]; then key=${HSTUN_TEST_RELEASE_PUBKEY:-}; since=${HSTUN_TEST_SIGNED_SINCE:-0}; fi
  # A local file (HSTUN_TARBALL) is the admin's own choice, e.g. a build of their own: a signature is checked when
  # there is one, but its absence is only a warning. A downloaded release must carry a valid signature whenever a key is pinned:
  # the version number comes from the (untrusted) release page, so it cannot decide that a release needs no signature. The one exception
  # is a version the admin asked for by number (--version, HSTUN_VERSION) that is older than the first signed release.
  if [ "${4:-}" = local ] && [ ! -s "$d/SHA256SUMS.sig" ]; then
    [ -n "$key" ] && warn "local release file $name has no SHA256SUMS.sig: checked against its SHA256SUMS only"
    since=""
  fi
  (cd "$d" && grep " ${name}\$" SHA256SUMS | sha256sum -c - >/dev/null 2>&1) || die "checksum mismatch for $name"
  if [ -n "$key" ]; then
    if [ -s "$d/SHA256SUMS.sig" ]; then
      have ssh-keygen || die "ssh-keygen is needed to check the release signature (install openssh-client)"
      local signers; signers=$(mktemp)
      printf 'hstun-release %s\n' "$key" >"$signers"
      if ssh-keygen -Y verify -f "$signers" -I hstun-release -n hstun-release -s "$d/SHA256SUMS.sig" <"$d/SHA256SUMS" >/dev/null 2>&1; then rm -f "$signers"
      else rm -f "$signers"; die "the release signature of $ver does not verify with the key pinned in this installer: not installing it"; fi
      VERIFIED="${VERIFIED:+$VERIFIED, }signature"
    elif [ -n "$since" ]; then
      if [ "${VERIFY_EXPLICIT:-0}" = 1 ] && [ "$(printf '%s\n%s\n' "$ver" "$since" | sort -V | head -1)" = "$ver" ] && [ "$ver" != "$since" ]; then
        warn "release $ver is older than the first signed release ($since) and has no signature: installing it because you asked for that version by number"
      else
        die "release $ver has no SHA256SUMS.sig, and a downloaded release must be signed (a version number from the release page does not exempt it): not installing it"
      fi
    fi
  fi
}
attest_release() { # FILE: verify the build provenance with gh when it can; dies on a mismatch
  [ "${HSTUN_NO_ATTESTATION:-0}" = 1 ] && { warn "HSTUN_NO_ATTESTATION=1: build provenance not checked"; return 0; }
  have gh && gh attestation verify --help >/dev/null 2>&1 && gh auth status >/dev/null 2>&1 || return 0
  local out
  if out=$(gh attestation verify "$1" --repo "$REPO" --signer-workflow "$REPO/.github/workflows/release.yml" 2>&1); then
    VERIFIED="${VERIFIED:+$VERIFIED, }build provenance"
  else
    die "the build provenance of $(basename "$1") does not verify (gh attestation verify: $(printf '%s' "$out" | tail -n1)). Not installing it. If gh cannot reach GitHub's attestation API from here, run again with HSTUN_NO_ATTESTATION=1"
  fi
}
fetch_release() {
  STAGE=$(mktemp -d)
  if [ -n "${HSTUN_TARBALL:-}" ]; then
    info "using local release file $HSTUN_TARBALL"
    local tdir; tdir=$(dirname "$HSTUN_TARBALL")
    if [ -f "$tdir/SHA256SUMS" ]; then
      VERIFIED=""
      verify_release "$tdir" "$(basename "$HSTUN_TARBALL")" "$(basename "$HSTUN_TARBALL" | sed -n 's/^hstun_\([0-9][0-9.]*\)_linux_.*/\1/p')" local
      info "local release file checked against $tdir/SHA256SUMS${VERIFIED:+ ($VERIFIED)}"
    fi
    tar -xzf "$HSTUN_TARBALL" -C "$STAGE"; return 0
  fi
  if [ "${HSTUN_BUILD:-0}" = 1 ]; then build_from_source; return 0; fi
  ensure_cmds curl tar jq openssl:openssl
  if [ -z "$TOKEN" ] && have gh && gh auth status >/dev/null 2>&1; then TOKEN=$(gh auth token 2>/dev/null || true); fi
  local arch api json tag ver name url surl sigurl
  arch=$(detect_arch)
  VERIFY_EXPLICIT=0; [ -z "$WANT_VERSION" ] || VERIFY_EXPLICIT=1
  if [ -n "$WANT_VERSION" ]; then api="https://api.github.com/repos/$REPO/releases/tags/v${WANT_VERSION#v}"; else api="https://api.github.com/repos/$REPO/releases/latest"; fi
  json=$(gh_curl -H "Accept: application/vnd.github+json" "$api") || die "cannot read the release at $api. For a private repository export GITHUB_TOKEN (Contents: read)."
  tag=$(jq -r .tag_name <<<"$json"); ver=${tag#v}
  # the newest release must not be older than what is installed (a hostile or mistaken release page could name an old one)
  if [ -z "$WANT_VERSION" ] && [ "$FORCE" != 1 ] && [ -x "$BIN_DIR/hstun" ]; then
    local have_v; have_v=$("$BIN_DIR/hstun" version 2>/dev/null | sed 's/^hstun //')
    if [ -n "$have_v" ] && [ "$(printf '%s\n%s\n' "$have_v" "$ver" | sort -V | tail -n1)" = "$have_v" ] && [ "$have_v" != "$ver" ]; then
      die "the newest release ($ver) is older than the installed hstun ($have_v): refusing to go back. To install an older version on purpose use --version $ver"
    fi
  fi
  # this script is newer than the newest release (main branch, or a release that was not published yet): the binary it
  # downloads then lacks the features the script talks about
  if [ -z "$WANT_VERSION" ] && [ "$ver" != "$INSTALLER_VERSION" ] && [ "$(printf '%s\n%s\n' "$ver" "$INSTALLER_VERSION" | sort -V | tail -n1)" = "$INSTALLER_VERSION" ]; then
    warn "this installer is $INSTALLER_VERSION but the newest published release is $ver, so you get hstun $ver. For $INSTALLER_VERSION wait for its release, or build from source: HSTUN_BUILD=1"
  fi
  name="hstun_${ver}_linux_${arch}.tar.gz"
  url=$(jq -r --arg n "$name" '.assets[] | select(.name==$n) | .url' <<<"$json")
  surl=$(jq -r '.assets[] | select(.name=="SHA256SUMS") | .url' <<<"$json")
  sigurl=$(jq -r '.assets[] | select(.name=="SHA256SUMS.sig") | .url' <<<"$json")
  [ -n "$url" ] && [ -n "$surl" ] || die "release $tag has no $name or no SHA256SUMS; try HSTUN_BUILD=1"
  info "downloading hstun $ver ($arch)"
  gh_curl -H "Accept: application/octet-stream" -o "$STAGE/$name" "$url"
  gh_curl -H "Accept: application/octet-stream" -o "$STAGE/SHA256SUMS" "$surl"
  if [ -n "$sigurl" ]; then gh_curl -H "Accept: application/octet-stream" -o "$STAGE/SHA256SUMS.sig" "$sigurl"; fi
  VERIFIED=""
  verify_release "$STAGE" "$name" "$ver"
  attest_release "$STAGE/$name"
  if [ -n "$VERIFIED" ]; then info "hstun $ver verified: checksum, $VERIFIED"
  else warn "hstun $ver checked against the SHA256SUMS of the same release only (no gh for the build provenance, no signing key pinned yet): that catches a broken download, not a forged release"; fi
  tar -xzf "$STAGE/$name" -C "$STAGE"
}
install_files() {
  [ -x "$STAGE/hstun" ] || die "the release has no hstun binary"
  install -d "$BIN_DIR" "$SHARE_DIR"
  # keep the previous binary as .prev, but never overwrite a rollback copy with an identical binary
  if [ -x "$BIN_DIR/hstun" ] && ! cmp -s "$BIN_DIR/hstun" "$STAGE/hstun"; then cp -p "$BIN_DIR/hstun" "$BIN_DIR/hstun.prev"; fi
  install -m 0755 "$STAGE/hstun" "$BIN_DIR/hstun"
  rm -rf "$SHARE_DIR/deploy" "$SHARE_DIR/decoy-example" "$SHARE_DIR/licenses"
  cp -r "$STAGE/share/." "$SHARE_DIR/"
  install -m 0755 "$STAGE/share/install.sh" "$BIN_DIR/hstun-ctl"
  info "installed $("$BIN_DIR/hstun" version) to $BIN_DIR"
}

# ---------- instance state ----------
NAME=""
ROLE="" MODE="" FORWARD_TARGET="" PORT="" DOMAIN="" CERT="" KEY="" ACME="" EMAIL="" ALLOW_FROM="" DECOY_DIR="" BACKEND_PORT=""
JOIN="" JOIN_SECRET="" NO_SECRET=0 SERVER="" CARRIER="" WS_PATH="" HTTP_PATH="" SECRET_FILE="" SECRET_FROM="" TLS_VERIFY="" SPKI="" CONNECT="" SNI=""
FORWARD_LISTEN="" FORWARD_NAME="" CONNS="" CHUNK_PARALLEL="" CHUNK_REUSE="" SOCKS_LISTEN="" NO_FW="" ADMIN_PORT="" SELF_SIGNED="" PUBLIC_ADDR=""
MAX_MBIT="" MAX_NEW_STREAMS="" DRAIN_TIMEOUT="" TLS_FINGERPRINT="" PADDING="" TLS_FRAGMENT="" SESSION_AGE="" MATRIX=0 QUICK=0
SOCKS_EXIT="" UDP="" USERS="" USER_TOKEN="" HELLO_KEY="" MIN_PROTOCOL="" USER_SUB="" USER_LABEL="" EXPIRES="" USER_MBIT=""
USER_QUOTA="" USER_RESET="" USER_ANCHOR="" USAGE_ENABLE=0
SCAN_TRIES="" DOCTOR_RUNNING="" SCAN_ARGS=()
FOLLOW=0 PURGE=0 ALL=0 IPV6="" FINISH=0 SECRET_OVERRIDE="" EDIT_MODE=0 FILE="" FILE_TEST=0 FORCE=0 RECONFIGURE=0 REINSTALL=0 NEW_CERT=0 CUSTOMIZE=0 SKIP_LOAD="" DRY_RUN=0 ADOPT_ONLY=""
ADOPTED="" ADOPT_UNITS="" ADOPT_BIN="" UMASTER="" UREVOKED=""
NO_WATCH=0 WATCH_ACT="" WATCH_FAILS="" QUIET=0
ARG_CONNECT="" SHARE_PATHS="" PATH_SUB="" PATH_ID="" PATH_ADDR="" PATH_CARS="" PATH_TLS="" PATH_LABEL="" PATH_ECH="" LABEL_ARG="" LINE_PATH="" LINE_CARRIER="" JSON=0 WITH_LINES=0
CLEAN="" DECOY_KIND="" DECOY_SEED="" DECOY_SUB="" CLEAN_HTTP_PORT="${HSTUN_CLEAN_HTTP_PORT:-80}"
SUBSCRIPTION="" FORWARD_SPEC="" SUB_ACT="" # entry from a subscription (the agent)

set_paths() {
  ETC="$ETC_BASE/hstun${NAME:+-$NAME}"
  UNIT="hstun${NAME:+-$NAME}"
  DECOY_TARGET="$WWW_DIR/hstun${NAME:+-$NAME}-decoy"
}
CONF_KEYS=(ROLE MODE FORWARD_TARGET PORT DOMAIN CERT KEY BACKEND_PORT ADMIN_PORT WS_PATH HTTP_PATH SERVER CARRIER TLS_VERIFY SPKI CONNECT SNI
  FORWARD_LISTEN FORWARD_NAME CONNS CHUNK_PARALLEL CHUNK_REUSE SOCKS_LISTEN ALLOW_FROM PUBLIC_ADDR FW_PORTS CONNLIMIT_PORT SELF_SIGNED
  ADOPTED ADOPT_UNITS ADOPT_BIN IPV6 MAX_MBIT MAX_NEW_STREAMS DRAIN_TIMEOUT TLS_FINGERPRINT PADDING TLS_FRAGMENT SESSION_AGE
  SOCKS_EXIT USERS USER_TOKEN HELLO_KEY MIN_PROTOCOL UDP CLEAN SHARE_PATHS SUBSCRIPTION FORWARD_SPEC)
FW_PORTS="" CONNLIMIT_PORT=""
load_conf() { # saved values only fill what is still empty (flags win)
  [ -f "$ETC/install.conf" ] || return 0
  local k v line
  while IFS= read -r line; do
    k=${line%%=*}; v=${line#*=}
    case " $SKIP_LOAD " in *" $k "*) continue ;; esac
    case " ${CONF_KEYS[*]} " in *" $k "*) [ -n "${!k-}" ] || printf -v "$k" '%s' "$(eval "printf '%s' $v")" ;; esac
  done <"$ETC/install.conf"
}
save_conf() {
  local k
  FRESH=0 # from here on the instance is managed: a later failure is resumed with hstun-ctl, not rolled back
  { for k in "${CONF_KEYS[@]}"; do printf '%s=%q\n' "$k" "${!k-}"; done; } >"$ETC/install.conf"
  chmod 0600 "$ETC/install.conf"
}
reset_conf() { local k; for k in "${CONF_KEYS[@]}"; do printf -v "$k" '%s' ""; done; }
put_file() { # SRC DST: replace a binary that may be running (copy beside it, then rename; cp onto a running binary fails with "Text file busy")
  local t="$2.new.$$"
  cp -p "$1" "$t" && mv -f "$t" "$2"
}
inst_bin() { echo "${ADOPT_BIN:-$BIN_DIR/hstun}"; }
# an existing hstun that this script did not create must never be overwritten by an install
guard_existing() { # ROLE-WANTED
  if [ -n "$ROLE" ] && [ "$ROLE" != "${1:-$ROLE}" ]; then die "instance ${NAME:-default} is an $ROLE; use --name to install an ${1} next to it"; fi
  if [ -n "$ADOPTED" ]; then die "instance ${NAME:-default} was adopted from a hand-made setup; install would rewrite its files. Use update, restart or uninstall, or pick another --name."; fi
  if [ ! -f "$ETC/install.conf" ] && { [ -f "$ETC/server.toml" ] || [ -f "$ETC/client.toml" ]; }; then
    if is_orphan "$ETC"; then offer_clean "$ETC"
    else die "found an hstun setup in $ETC with a service that was not installed by hstun-ctl. To manage it run: hstun-ctl adopt   (or choose another --name)"; fi
  fi
}
# ---------- per-user keys (device apps) ----------
# Each user gets a key derived from $ETC/user-master plus a token with its id, expiry and speed limit
# (hstun userkey). The exit needs no table to check them; users.tsv is only for listing, and
# users-revoked holds the ids the exit refuses (it re-reads the file when it changes).
users_on() { # switch on per-user keys and the SOCKS exit for this exit; restarts it the first time
  local changed=0
  if [ ! -s "$ETC/user-master" ]; then
    "$BIN_DIR/hstun" keygen -out "$ETC/user-master" >/dev/null
    own "$SVC_USER:$SVC_USER" "$ETC/user-master"; chmod 0600 "$ETC/user-master"
  fi
  if [ ! -e "$ETC/users-revoked" ]; then
    printf '# revoked user ids (hstun-ctl user revoke); the exit re-reads this file when it changes\n' >"$ETC/users-revoked"
    own "$SVC_USER:$SVC_USER" "$ETC/users-revoked"; chmod 0600 "$ETC/users-revoked"
  fi
  [ "$USERS" = 1 ] || { USERS=1; changed=1; }
  if [ "$SOCKS_EXIT" != 1 ]; then
    SOCKS_EXIT=1; changed=1
    info "turning on the SOCKS exit: a device app sends each connection to its own destination (private addresses and port 25 stay refused)"
  fi
  if [ "$changed" = 1 ]; then
    render_server_toml; own "root:$SVC_USER" "$ETC/server.toml"; chmod 0640 "$ETC/server.toml"
    check_conf "$ETC/server.toml" server
    save_conf
    sysd restart "$UNIT-server.service"
    info "per-user keys are on (restarted $UNIT-server; entries reconnect by themselves)"
  fi
}
user_paths() { # UMASTER and UREVOKED: the files this exit's server.toml names (a hand-made exit may keep them elsewhere), else the defaults
  UMASTER="$ETC/user-master"; UREVOKED="$ETC/users-revoked"
  [ -f "$ETC/server.toml" ] || return 0
  local m r
  if toml_has "$ETC/server.toml" server user_master_files; then
    m=$(toml_val "$ETC/server.toml" user_master_files server | tr -d '[] ' | cut -d, -f1 | tr -d '"')
    [ -n "$m" ] || die "cannot read user_master_files in $ETC/server.toml (a one-line array is expected); add users by hand there"
    UMASTER=$m
  fi
  r=$(toml_val "$ETC/server.toml" users_revoked_file server)
  if [ -n "$r" ]; then UREVOKED=$r; fi
}
toml_has() { # FILE SECTION KEY: true when KEY is set inside [SECTION]
  awk -v want="$2" -v k="$3" '
    /^[ \t]*\[/ { sec=$0; sub(/#.*$/, "", sec); gsub(/[][ \t]/, "", sec); next }
    sec == want && $0 ~ "^[ \t]*" k "[ \t]*=" { found=1; exit }
    END { exit !found }' "$1"
}
unit_user() { # the account the instance's hstun unit runs as (root when the unit names none)
  local f u; f="$SYSTEMD_DIR/$(daemon_units | head -1)"
  [ -n "$ADOPTED" ] || { echo "$SVC_USER"; return 0; }
  u=$(sed -n 's/^User=//p' "$f" 2>/dev/null | head -1)
  echo "${u:-root}"
}
# users_on for an adopted exit: its server.toml is never re-rendered, only edited in place (user key lines in
# [server], [socks_exit] enabled), checked with the instance's own binary, restarted, and put back if anything fails
users_on_adopted() {
  local cfg="$ETC/server.toml" bin owner tmp bak made="" f msg u
  bin=$(inst_bin); owner=$(unit_user)
  user_paths
  grep -Eq '^[[:space:]]*\[server\]' "$cfg" || die "$cfg has no [server] section; add the user key lines by hand"
  if [ ! -s "$UMASTER" ]; then
    "$bin" keygen -out "$UMASTER" >/dev/null || die "could not make $UMASTER"
    own "$owner:$owner" "$UMASTER"; chmod 0600 "$UMASTER"; made="$made $UMASTER"
  fi
  if [ ! -e "$UREVOKED" ]; then
    printf '# revoked user ids (hstun-ctl user revoke); the exit re-reads this file when it changes\n' >"$UREVOKED"
    own "$owner:$owner" "$UREVOKED"; chmod 0600 "$UREVOKED"; made="$made $UREVOKED"
  fi
  tmp=$(mktemp)
  # pass 1 (NR == FNR) notes what is there, pass 2 prints the file with the missing lines added after the section headers
  awk -v m="$UMASTER" -v r="$UREVOKED" '
    function hdr(l) { sub(/#.*$/, "", l); gsub(/[ \t]/, "", l); return l }
    NR == FNR {
      if ($0 ~ /^[ \t]*\[/) { sec=hdr($0); if (sec == "[socks_exit]") have_se=1; next }
      if (sec == "[server]" && $0 ~ /^[ \t]*user_master_files[ \t]*=/) have_m=1
      if (sec == "[server]" && $0 ~ /^[ \t]*users_revoked_file[ \t]*=/) have_r=1
      if (sec == "[socks_exit]" && $0 ~ /^[ \t]*enabled[ \t]*=/) have_en=1
      if (sec == "[socks_exit]" && $0 ~ /^[ \t]*udp[ \t]*=/) have_udp=1
      next
    }
    /^[ \t]*\[/ {
      sec=hdr($0); print
      if (sec == "[server]") {
        if (!have_m) print "user_master_files = [\"" m "\"]   # added by hstun-ctl user add"
        if (!have_r) print "users_revoked_file = \"" r "\""
      }
      if (sec == "[socks_exit]") {
        if (!have_en) print "enabled = true   # added by hstun-ctl user add (device apps)"
        if (!have_udp) print "udp = \"dns\""
      }
      next
    }
    sec == "[socks_exit]" && /^[ \t]*enabled[ \t]*=/ && $0 !~ /=[ \t]*true([ \t]|#|$)/ { print "enabled = true   # was: " $0 " (hstun-ctl user add)"; next }
    { print }
    END {
      if (!have_se) {
        print ""
        print "# added by hstun-ctl user add: device apps send each connection to its own destination;"
        print "# private and loopback addresses and port 25 stay refused"
        print "[socks_exit]"
        print "enabled = true"
        print "deny_private = true"
        print "allow_ports = []"
        print "udp = \"dns\""
      }
    }' "$cfg" "$cfg" >"$tmp" || { rm -f "$tmp"; die "could not read $cfg"; }
  if [ "${HSTUN_TEST_FAIL_AT:-}" = user-edit ]; then echo 'bogus_key = 1' >>"$tmp"; fi # test hook: an edit the binary rejects
  if cmp -s "$tmp" "$cfg"; then rm -f "$tmp"; USERS=1; SOCKS_EXIT=1; save_conf; return 0; fi
  bak="$cfg.bak-$(date +%Y%m%d-%H%M%S)"
  cp -p "$cfg" "$bak"
  cat "$tmp" >"$cfg" # in place: owner and mode of the hand-made file stay
  rm -f "$tmp"
  info "edited $cfg for per-user keys (user_master_files, users_revoked_file, [socks_exit] enabled; backup: $bak)"
  if ! msg=$("$bin" check -config "$cfg" -mode server 2>&1); then
    cat "$bak" >"$cfg"
    for f in $made; do rm -f "$f"; done
    die "$bin check rejected the edited config ($(printf '%s' "$msg" | tail -1)); the previous $cfg is back and nothing was restarted"
  fi
  for u in $(daemon_units); do sysd restart "$u"; done
  if ! health_ok; then
    warn "the exit did not come back healthy with per-user keys: putting the previous config back"
    cat "$bak" >"$cfg"
    for f in $made; do rm -f "$f"; done
    for u in $(daemon_units); do sysd restart "$u"; done
    die "previous $cfg restored and restarted (the edited one was checked fine; see hstun-ctl logs)"
  fi
  USERS=1; SOCKS_EXIT=1; save_conf
  info "per-user keys are on (restarted $(daemon_units | xargs); entries reconnect by themselves; backup: $bak)"
}
user_state() { # ID EXPIRES: active, expired or revoked
  if grep -qs "^$1" "$UREVOKED"; then echo revoked; return; fi
  if [ "$2" != never ] && [ "$(date -u -d "$2" +%s 2>/dev/null || echo 0)" -le "$(date -u +%s)" ]; then echo expired; return; fi
  echo active
}

# ---------- per-user quota: users.tsv columns 6-10, the usage file, hstun usage ----------
# users.tsv: id, name, created, expires, mbit, then (optional, "-" = unset) quota bytes, reset period (daily|weekly|monthly),
# anchor date YYYY-MM-DD, expiry override (Unix seconds, 0 = never; replaces the expiry inside the key), usage reset mark (Unix seconds).
# The exit reads the file itself (users_file) and counts bytes in usage_file; hstun usage prints both.
usage_path() { echo "$STATE_BASE/hstun${NAME:+-$NAME}/usage.json"; }
parse_quota() { # 50GB, 1.5TB, 200MiB, 12345 (bytes), none|0 -> bytes (0 = none)
  case "$1" in none | off | 0) echo 0; return 0 ;; esac
  [[ "$1" =~ ^([0-9]+(\.[0-9]+)?)([KMGT]i?B|[kmgt]i?[bB]?|B)?$ ]] || return 1
  awk -v n="${BASH_REMATCH[1]}" -v u="${BASH_REMATCH[3]}" 'BEGIN {
    u = toupper(u); sub(/B$/, "", u); k = 1000
    if (u ~ /I$/) { k = 1024; sub(/I$/, "", u) }
    m = 1; if (u == "K") m = k; else if (u == "M") m = k * k; else if (u == "G") m = k * k * k; else if (u == "T") m = k * k * k * k
    printf "%.0f\n", n * m }'
}
exp_to_unix() { # 30d, 12h, YYYY-MM-DD, never -> Unix seconds (0 = never)
  local v=$1 n
  case "$v" in
    never | none) echo 0 ;;
    *d) n=${v%d}; [[ "$n" =~ ^[0-9]+$ ]] && [ "$n" -gt 0 ] || return 1; echo $(($(date -u +%s) + n * 86400)) ;;
    *h) n=${v%h}; [[ "$n" =~ ^[0-9]+$ ]] && [ "$n" -gt 0 ] || return 1; echo $(($(date -u +%s) + n * 3600)) ;;
    [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) date -u -d "$v 00:00:00" +%s 2>/dev/null || return 1 ;;
    *) return 1 ;;
  esac
}
eff_exp() { # EXPIRES-COLUMN OVERRIDE-COLUMN -> the expiry that counts (RFC 3339 or never)
  case "${2:--}" in
    - | "") echo "$1" ;;
    0) echo never ;;
    *) date -u -d "@$2" +%Y-%m-%dT%H:%M:%SZ ;;
  esac
}
db_setcols() { # ID COL=VALUE...: set columns 6-10 of one users.tsv row (missing columns become "-"); the file is rewritten in place
  local db="$ETC/users.tsv" id=$1 tmp; shift
  tmp=$(mktemp)
  awk -F'\t' -v OFS='\t' -v id="$id" -v sets="$*" '
    BEGIN { n = split(sets, a, " ") }
    $1 == id {
      for (i = 1; i <= 10; i++) if (i > NF || $i == "") $i = "-"
      for (j = 1; j <= n; j++) { split(a[j], kv, "="); $(kv[1]) = kv[2] }
      NF = 10
    }
    { print }' "$db" >"$tmp" || { rm -f "$tmp"; die "could not rewrite $db"; }
  cat "$tmp" >"$db"; rm -f "$tmp"
}
# user_pick NAME|ID: sets U_ID U_NAME U_QUOTA U_RESET U_ANCHOR from users.tsv (the active row; else the last one)
U_ID="" U_NAME="" U_QUOTA="" U_RESET="" U_ANCHOR="" U_STATE=""
user_pick() {
  local db="$ETC/users.tsv" id label created exp mbit q rs an eo um st found=0
  U_ID=""
  [ -s "$db" ] || die "no users yet (hstun-ctl user add NAME)"
  while IFS=$'\t' read -r id label created exp mbit q rs an eo um; do
    case "$id" in "" | \#*) continue ;; esac
    { [ "$label" = "$1" ] || [ "$id" = "$1" ]; } || continue
    st=$(user_state "$id" "$(eff_exp "$exp" "$eo")")
    if [ "$found" = 0 ] || [ "$st" = active ]; then
      found=1; U_ID=$id; U_NAME=$label; U_QUOTA=$q; U_RESET=$rs; U_ANCHOR=$an; U_STATE=$st
    fi
    [ "$st" = active ] && break
  done <"$db"
  [ -n "$U_ID" ] || die "no user named $1 (hstun-ctl user list)"
}
# usage_on: the exit's server.toml names users_file and usage_file and its unit may write the state directory.
# New installs render both; an exit installed before this edits [server] in place (backup, hstun check with the
# instance's own binary, restart, health check, undo on failure) and adds a systemd drop-in for the state directory.
usage_on() {
  local cfg="$ETC/server.toml" db="$ETC/users.tsv" owner tmp bak msg u unit dropin changed=0 uf
  owner=$(unit_user); uf=$(usage_path)
  if [ ! -e "$db" ]; then : >"$db"; fi
  own "$owner:$owner" "$db"; chmod 0600 "$db"
  if toml_has "$cfg" server usage_file && toml_has "$cfg" server users_file; then
    uf=$(toml_val "$cfg" usage_file server)
    [ -n "$uf" ] || die "cannot read usage_file in $cfg"
  else
    changed=1
  fi
  unit=$(daemon_units | head -1); dropin=""
  if have_systemd && [ -n "$unit" ] && ! grep -qs '^StateDirectory=' "$SYSTEMD_DIR/$unit" "$SYSTEMD_DIR/$unit.d/"*.conf 2>/dev/null; then
    dropin="$SYSTEMD_DIR/$unit.d/hstun-state.conf"; changed=1
  fi
  if [ "$changed" = 0 ]; then return 0; fi
  if ! toml_has "$cfg" server usage_file || ! toml_has "$cfg" server users_file; then
    grep -Eq '^[[:space:]]*\[server\]' "$cfg" || die "$cfg has no [server] section; add users_file and usage_file by hand"
    tmp=$(mktemp)
    awk -v u="$db" -v f="$uf" '
      function hdr(l) { sub(/#.*$/, "", l); gsub(/[ \t]/, "", l); return l }
      NR == FNR {
        if ($0 ~ /^[ \t]*\[/) { sec=hdr($0); next }
        if (sec == "[server]" && $0 ~ /^[ \t]*users_file[ \t]*=/) have_u=1
        if (sec == "[server]" && $0 ~ /^[ \t]*usage_file[ \t]*=/) have_f=1
        next
      }
      /^[ \t]*\[/ { sec=hdr($0); print
        if (sec == "[server]") {
          if (!have_u) print "users_file = \"" u "\"   # added by hstun-ctl (quotas, expiry overrides)"
          if (!have_f) print "usage_file = \"" f "\"   # bytes per user, saved every minute"
        }
        next }
      { print }' "$cfg" "$cfg" >"$tmp" || { rm -f "$tmp"; die "could not read $cfg"; }
    bak="$cfg.bak-$(date +%Y%m%d-%H%M%S)"
    cp -p "$cfg" "$bak"; cat "$tmp" >"$cfg"; rm -f "$tmp"
    if ! msg=$("$(inst_bin)" check -config "$cfg" -mode server 2>&1); then
      cat "$bak" >"$cfg"
      die "$(inst_bin) check rejected users_file/usage_file ($(printf '%s' "$msg" | tail -1)); this hstun is older than the quota feature: run hstun-ctl update first. The previous $cfg is back."
    fi
    info "edited $cfg: users_file and usage_file (backup: $bak)"
  fi
  if [ -n "$dropin" ]; then
    install -d "$(dirname "$dropin")"
    printf '[Service]\nStateDirectory=hstun%s\nStateDirectoryMode=0700\n' "${NAME:+-$NAME}" >"$dropin"
    sysd daemon-reload
  fi
  for u in $(daemon_units); do sysd restart "$u"; done
  if ! health_ok; then
    [ -z "${bak:-}" ] || cat "$bak" >"$cfg"
    [ -z "$dropin" ] || rm -f "$dropin"
    sysd daemon-reload
    for u in $(daemon_units); do sysd restart "$u"; done
    die "the exit did not come back healthy with byte counting; the previous config is back (see hstun-ctl logs)"
  fi
  info "byte counting and quotas are on (restarted $(daemon_units | xargs); entries reconnect by themselves)"
}
usage_label() { echo "${LABEL_ARG:-${NAME:-$(hostname -s 2>/dev/null || echo exit)}}"; }
usage_tsv() { # id<TAB>name<TAB>used<TAB>quota<TAB>last_seen<TAB>expires<TAB>period_end<TAB>over_quota per user; nothing when counting is off
  "$(inst_bin)" usage -config "$ETC/server.toml" -tsv 2>/dev/null || true
}
fmt_bytes() { awk -v b="$1" 'BEGIN { if (b >= 1e12) printf "%.2f TB", b / 1e12; else if (b >= 1e9) printf "%.2f GB", b / 1e9; else if (b >= 1e6) printf "%.1f MB", b / 1e6; else if (b >= 1e3) printf "%.1f kB", b / 1e3; else printf "%d B", b }'; }
fmt_when() { if [ "${1:-0}" -gt 0 ] 2>/dev/null; then date -u -d "@$1" '+%Y-%m-%d %H:%M'; else echo -; fi; }
quota_args() { # names of three variables: bytes, reset period, anchor from --quota/--reset/--anchor of user add ("-" = unset)
  local -n _qb=$1 _qr=$2 _qa=$3
  _qb=0; _qr="-"; _qa="-"
  [ -n "$USER_QUOTA$USER_RESET$USER_ANCHOR" ] || return 0
  if [ -n "$USER_QUOTA" ]; then _qb=$(parse_quota "$USER_QUOTA") || die "--quota wants a size such as 50GB, 1.5TB, 200MiB or none"; fi
  case "${USER_RESET:-none}" in
    none | off) _qr="-" ;;
    daily | weekly | monthly) _qr=$USER_RESET; _qa=$(date -u +%Y-%m-%d) ;;
    *) die "--reset must be none, daily, weekly or monthly" ;;
  esac
  if [ -n "$USER_ANCHOR" ]; then
    [[ "$USER_ANCHOR" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] && date -u -d "$USER_ANCHOR" +%s >/dev/null 2>&1 || die "--anchor must be a date YYYY-MM-DD"
    [ "$_qr" != "-" ] || die "--anchor needs --reset daily|weekly|monthly"
    _qa=$USER_ANCHOR
  fi
  [ "$_qr" = "-" ] || [ "$_qb" != 0 ] || die "--reset without --quota does nothing"
}
cmd_user() {
  local argc=$ARG_CONNECT
  CONNECT="" # on an exit --connect only goes into the code; save_conf must not keep it
  need_root; set_paths; need_installed
  [ "$ROLE" = exit ] || die "users are added on an exit"
  user_paths # an adopted exit may name other files; users.tsv, user-master and users-revoked made by hand are used as they are
  local db="$ETC/users.tsv" line id label created exp mbit uid lexp
  case "$USER_SUB" in
    add)
      [ -n "$USER_LABEL" ] || die "usage: hstun-ctl user add NAME [--expires 30d|YYYY-MM-DD] [--mbit N] [--connect IP:443,IP:443]"
      [[ "$USER_LABEL" =~ ^[A-Za-z0-9._-]{1,32}$ ]] || die "a user name is 1-32 letters, digits, dot, dash or underscore"
      if [ -f "$db" ]; then
        local dq drs dan deo
      # shellcheck disable=SC2034 # columns read only to keep the rest out of the last variable
        while IFS=$'\t' read -r id label created exp mbit dq drs dan deo _rest; do
          case "$id" in "" | \#*) continue ;; esac
          [ "$label" = "$USER_LABEL" ] && [ "$(user_state "$id" "$(eff_exp "$exp" "$deo")")" = active ] && die "user $USER_LABEL exists (revoke it first, or pick another name)"
        done <"$db"
      fi
      [ -z "$USER_MBIT" ] || [[ "$USER_MBIT" =~ ^[0-9]+$ ]] || die "--mbit must be a whole number"
      local qb=0 qreset="-" qanchor="-"
      quota_args qb qreset qanchor
      if [ -n "$ADOPTED" ]; then users_on_adopted; else users_on; fi
      [ "$qb" = 0 ] && [ "$qreset" = "-" ] || usage_on
      local out tok sec hk
      out=$("$(inst_bin)" userkey -master "$UMASTER" ${EXPIRES:+-expires "$EXPIRES"} ${USER_MBIT:+-mbit "$USER_MBIT"}) || die "could not make the user key"
      id=$(sed -n 's/^id=//p' <<<"$out"); tok=$(sed -n 's/^token=//p' <<<"$out"); sec=$(sed -n 's/^secret=//p' <<<"$out"); exp=$(sed -n 's/^expires=//p' <<<"$out"); hk=$(sed -n 's/^hello_key=//p' <<<"$out")
      [ -f "$db" ] || { : >"$db"; chmod 0600 "$db"; }
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t-\t-\n' "$id" "$USER_LABEL" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$exp" "${USER_MBIT:-0}" "$([ "$qb" = 0 ] && echo - || echo "$qb")" "$qreset" "$qanchor" >>"$db"
      own "$(unit_user):$(unit_user)" "$db"; chmod 0600 "$db" # the exit reads it (quotas)
      # --connect a:443,b:443 puts clean CDN edge addresses into the code (the app dials them instead of resolving the name)
      local edges=${argc//[[:space:]]/}
      [ "$WITH_LINES" != 1 ] || [ -z "$edges" ] || die "--connect and --lines do not mix: the edges belong to a path (hstun-ctl path add ID HOST:PORT --connect IP:PORT,...)"
      if [ -n "$edges" ]; then
        local e; for e in ${edges//,/ }; do case "$e" in *:[0-9]*) ;; *) die "--connect wants ip:port[,ip:port...] (for example 104.16.0.1:443)" ;; esac; done
      fi
      if [ "$WITH_LINES" = 1 ]; then # stdout carries only the lines (or the JSON), so it can be piped
        info "user $USER_LABEL added (id $id, expires $exp${USER_MBIT:+, ${USER_MBIT} Mbit/s}$([ "$qb" = 0 ] || echo ", quota $(fmt_bytes "$qb")${qreset/#-/ no reset}"))" >&2
        emit_lines "$USER_LABEL" "$tok" "$sec" "$hk"; return 0
      fi
      info "user $USER_LABEL added (id $id, expires $exp${USER_MBIT:+, ${USER_MBIT} Mbit/s}$([ "$qb" = 0 ] || echo ", quota $(fmt_bytes "$qb")${qreset/#-/ no reset}"))"
      local code; code=$(USER_SECRET_HEX=$sec USER_TOKEN_OUT=$tok USER_HELLO_KEY_OUT=$hk USER_CONNECT_OUT=$edges make_join secret)
      warn "this code contains the user's key: give it only to that person, over a private channel"
      echo; echo "$code"; echo
      if have qrencode; then qrencode -t ANSIUTF8 "$code"; else info "install qrencode to show it as a QR code for the phone app"; fi
      ;;
    list | "")
      [ -s "$db" ] || { info "no users yet (hstun-ctl user add NAME)"; return 0; }
      local -A uused=() uquota=() useen=() ures=()
      local tid tname tused tquota tseen _a _b _c
      # shellcheck disable=SC2034 # columns read only to keep the rest out of the last variable
      while IFS=$'\t' read -r tid tname tused tquota tseen _a _b _c; do
        [ -n "$tid" ] || continue
        uused[$tid]=$tused; uquota[$tid]=$tquota; useen[$tid]=$tseen
      done < <(usage_tsv)
      local q rs an eo um qshow
      printf '%-14s %-20s %-22s %-22s %-6s %-8s %-22s %-8s %s\n' ID NAME CREATED EXPIRES MBIT STATE USED/QUOTA RESET "LAST SEEN"
      while IFS=$'\t' read -r id label created exp mbit q rs an eo um; do
        case "$id" in "" | \#*) continue ;; esac
        exp=$(eff_exp "$exp" "$eo")
        if [ -n "${uused[$id]:-}" ]; then
          qshow=$(fmt_bytes "${uused[$id]}")
          if [ "${uquota[$id]:-0}" -gt 0 ]; then qshow="$qshow / $(fmt_bytes "${uquota[$id]}") ($((${uused[$id]} * 100 / ${uquota[$id]}))%)"; fi
        elif [ "${q:--}" != "-" ] && [ "${q:-0}" -gt 0 ]; then qshow="- / $(fmt_bytes "$q")"
        else qshow=-; fi
        printf '%-14s %-20s %-22s %-22s %-6s %-8s %-22s %-8s %s\n' "$id" "$label" "$created" "$exp" "$mbit" "$(user_state "$id" "$exp")" "$qshow" "${rs:--}" "$(fmt_when "${useen[$id]:-0}")"
      done <"$db"
      ;;
    lines)
      [ -n "$USER_LABEL" ] || die "usage: hstun-ctl user lines NAME [--path P[,P]] [--carrier ws|http|chunk] [--label TEXT] [--json]"
      [ -s "$db" ] || die "no users"
      local state="" st lmbit
      id=""
      local lq lrs lan leo
      # shellcheck disable=SC2034 # columns read only to keep the rest out of the last variable
      while IFS=$'\t' read -r uid label created exp mbit lq lrs lan leo _rest; do
        case "$uid" in "" | \#*) continue ;; esac
        { [ "$label" = "$USER_LABEL" ] || [ "$uid" = "$USER_LABEL" ]; } || continue
        st=$(user_state "$uid" "$(eff_exp "$exp" "$leo")"); state=$st
        if [ "$st" = active ]; then id=$uid; lexp=$exp; lmbit=$mbit; break; fi
      done <"$db"
      [ -n "$id" ] || die "no active user named $USER_LABEL${state:+ (it is $state)}; hstun-ctl user list"
      local lout ltok lsec lhk
      lout=$("$(inst_bin)" userkey -master "$UMASTER" -id "$id" -expires "$lexp" -mbit "${lmbit:-0}" 2>&1) || die "could not derive the key of $USER_LABEL again (an hstun binary older than this installer cannot: run hstun-ctl update): $(printf '%s' "$lout" | tail -1)"
      ltok=$(sed -n 's/^token=//p' <<<"$lout"); lsec=$(sed -n 's/^secret=//p' <<<"$lout"); lhk=$(sed -n 's/^hello_key=//p' <<<"$lout")
      [ -n "$ltok" ] && [ -n "$lsec" ] || die "the hstun binary printed no key for $USER_LABEL"
      emit_lines "$USER_LABEL" "$ltok" "$lsec" "$lhk"
      ;;
    set)
      [ -n "$USER_LABEL" ] || die "usage: hstun-ctl user set NAME [--quota 50GB|none] [--reset none|daily|weekly|monthly] [--anchor YYYY-MM-DD] [--expires 30d|YYYY-MM-DD|never]"
      [ -n "$USER_QUOTA$USER_RESET$USER_ANCHOR$EXPIRES" ] || die "nothing to set: give --quota, --reset, --anchor or --expires"
      user_pick "$USER_LABEL"
      [ "$U_STATE" = active ] || die "user $USER_LABEL is $U_STATE; add it again instead"
      local sets="" nq=${U_QUOTA:--} nr=${U_RESET:--} na=${U_ANCHOR:--} nbytes
      if [ -n "$USER_QUOTA" ]; then
        nbytes=$(parse_quota "$USER_QUOTA") || die "--quota wants a size such as 50GB, 1.5TB, 200MiB or none"
        if [ "$nbytes" = 0 ]; then nq=-; else nq=$nbytes; fi
      fi
      if [ -n "$USER_RESET" ]; then
        case "$USER_RESET" in
          none | off) nr=-; na=- ;;
          daily | weekly | monthly) nr=$USER_RESET; [ "$na" != "-" ] || na=$(date -u +%Y-%m-%d) ;;
          *) die "--reset must be none, daily, weekly or monthly" ;;
        esac
      fi
      if [ -n "$USER_ANCHOR" ]; then
        [[ "$USER_ANCHOR" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] && date -u -d "$USER_ANCHOR" +%s >/dev/null 2>&1 || die "--anchor must be a date YYYY-MM-DD"
        [ "$nr" = weekly ] || [ "$nr" = monthly ] || [ "$nr" = daily ] || die "--anchor needs a reset period (--reset weekly|monthly)"
        na=$USER_ANCHOR
      fi
      sets="6=$nq 7=$nr 8=$na"
      if [ -n "$EXPIRES" ]; then
        local ue; ue=$(exp_to_unix "$EXPIRES") || die "--expires wants 30d, 12h, a date YYYY-MM-DD or never"
        sets="$sets 9=$ue"
      fi
      usage_on
      db_setcols "$U_ID" $sets
      info "user $U_NAME (id $U_ID): quota $([ "$nq" = - ] && echo none || fmt_bytes "$nq"), reset $([ "$nr" = - ] && echo none || echo "$nr${na:+ from $na}")${EXPIRES:+, expires $(eff_exp x "$ue")}; the exit reads users.tsv within seconds, no restart"
      ;;
    usage)
      if [ "$USAGE_ENABLE" = 1 ]; then usage_on; return 0; fi
      toml_has "$ETC/server.toml" server usage_file || die "byte counting is off on this exit; turn it on with: hstun-ctl$([ -n "$NAME" ] && echo " --name $NAME") user usage --enable   (restarts the exit once)"
      local uarg=()
      if [ -n "$USER_LABEL" ]; then user_pick "$USER_LABEL"; uarg=(-user "$U_ID"); fi
      if [ "$JSON" = 1 ]; then
        "$(inst_bin)" usage -config "$ETC/server.toml" ${uarg[@]+"${uarg[@]}"} -json -exit "$(usage_label)"
      else
        "$(inst_bin)" usage -config "$ETC/server.toml" ${uarg[@]+"${uarg[@]}"}
      fi
      ;;
    reset-usage)
      [ -n "$USER_LABEL" ] || die "usage: hstun-ctl user reset-usage NAME"
      user_pick "$USER_LABEL"
      db_setcols "$U_ID" "10=$(date -u +%s)"
      info "usage of $U_NAME (id $U_ID) reset; a user cut off for its quota can connect again within seconds"
      ;;
    revoke)
      [ -n "$USER_LABEL" ] || die "usage: hstun-ctl user revoke NAME|ID"
      [ -s "$db" ] || die "no users"
      local hit=""
      local rq rrs ran reo
      # shellcheck disable=SC2034 # columns read only to keep the rest out of the last variable
      while IFS=$'\t' read -r id label created exp mbit rq rrs ran reo _rest; do
        case "$id" in "" | \#*) continue ;; esac
        { [ "$label" = "$USER_LABEL" ] || [ "$id" = "$USER_LABEL" ]; } && [ "$(user_state "$id" "$(eff_exp "$exp" "$reo")")" != revoked ] && hit="$hit $id"
      done <"$db"
      [ -n "$hit" ] || die "no active user named $USER_LABEL"
      toml_has "$ETC/server.toml" server users_revoked_file || die "$ETC/server.toml names no users_revoked_file, so a revocation would not reach the exit (user add turns per-user keys on)"
      for id in $hit; do printf '%s  # %s, revoked %s\n' "$id" "$USER_LABEL" "$(date -u +%Y-%m-%d)" >>"$UREVOKED"; done
      info "revoked $USER_LABEL ($(echo "$hit" | xargs)); the exit closes its sessions within a few seconds"
      ;;
    *) die "usage: hstun-ctl user add NAME [--expires 30d] [--mbit N] [--quota 50GB --reset monthly] [--lines] | user list | user lines NAME | user set NAME [--quota|--reset|--expires] | user usage [NAME] [--json] | user reset-usage NAME | user revoke NAME" ;;
  esac
}

# ---------- share paths: every public way to reach this exit, listed in one subscription ----------
# SHARE_PATHS in install.conf (empty = the defaults below) holds entries "id|host:port|edges|tls|carriers|label[|ech]"
# separated by ";". edges = comma list of ip:port the app dials instead of resolving the host (CDN edges), tls =
# system|spki, carriers = comma list of ws, http, chunk (chunk = the http carrier in chunk mode, for paths that
# cut long connections such as a CDN). ech (optional, last) = cloudflare or a base64 ECHConfigList: the lines of that path
# carry ech=..., so a client hides the real hostname from the network (Encrypted Client Hello); only for a path through
# Cloudflare. hstun-ctl user lines prints one hstun:// line per path and carrier.
SP_LIST=() SP_SAVED=0 P_ID="" P_ADDR="" P_EDGES="" P_TLS="" P_CARS="" P_LABEL="" P_ECH=""
sp_fields() { P_ECH=""; IFS='|' read -r P_ID P_ADDR P_EDGES P_TLS P_CARS P_LABEL P_ECH <<<"$1"; }
sp_check_ech() { # cloudflare, or a base64 ECHConfigList (an old entry has none)
  [ "$1" = cloudflare ] || [[ "$1" =~ ^[A-Za-z0-9+/]{8,4000}={0,2}$ ]]
}
sp_server_carriers() { # the carriers server.toml enables (ws, http); a hand-made file without the key counts as both
  local c=""
  if [ -f "$ETC/server.toml" ]; then c=$(toml_val "$ETC/server.toml" carriers server | tr -d '[]" '); fi
  echo "${c:-ws,http}"
}
sp_defaults() { # one entry per line: what this install is reached by without any saved paths
  local host tls=system c cars=""
  if [ "$MODE" = cloudflared ]; then
    [ -n "$DOMAIN" ] || die "this cloudflared exit has no Cloudflare hostname (--domain); add the path by hand: hstun-ctl path add cf HOST:443 --carriers chunk"
    printf 'cf|%s:443||system|chunk|CF\n' "$(bracket "$DOMAIN")"; return 0
  fi
  host=${DOMAIN:-${PUBLIC_ADDR:-$(detect_addr)}}
  if [ "$MODE" = direct ] && { [ -z "$DOMAIN" ] || [ -n "$SELF_SIGNED" ]; }; then tls=spki; fi
  for c in ws http; do case ",$(sp_server_carriers)," in *",$c,"*) cars="$cars${cars:+,}$c" ;; esac; done
  printf 'direct|%s:%s||%s|%s|direct\n' "$(bracket "$host")" "${PORT:-443}" "$tls" "${cars:-http}"
}
sp_load() {
  SP_LIST=(); SP_SAVED=0
  local e
  if [ -n "$SHARE_PATHS" ]; then SP_SAVED=1; IFS=';' read -ra SP_LIST <<<"$SHARE_PATHS"
  else while IFS= read -r e; do [ -n "$e" ] && SP_LIST+=("$e"); done < <(sp_defaults); fi
}
sp_save() { # SP_LIST -> install.conf (private backup of the old file first); the exit needs no restart
  local bak IFS=';'
  bak="$ETC/install.conf.bak-$(date +%Y%m%d-%H%M%S)"
  cp -p "$ETC/install.conf" "$bak"
  SHARE_PATHS="${SP_LIST[*]}"
  IFS=$' \t\n'
  save_conf
  info "saved in $ETC/install.conf (backup: $bak); no restart needed" >&2
}
sp_check_addr() { # host:port or ip:port, IPv6 in brackets
  [[ "$1" =~ ^(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9._-]+):([0-9]{1,5})$ ]] && [ "${BASH_REMATCH[2]}" -ge 1 ] && [ "${BASH_REMATCH[2]}" -le 65535 ]
}
sp_check_edge() { [[ "$1" =~ ^(\[[0-9a-fA-F:.]+\]|[0-9.]+):([0-9]{1,5})$ ]] && [ "${BASH_REMATCH[2]}" -ge 1 ] && [ "${BASH_REMATCH[2]}" -le 65535 ]; }
sp_ech_show() { case "$1" in "") printf -- '-' ;; cloudflare) printf cloudflare ;; *) printf custom ;; esac; }
sp_show() {
  local e
  printf '%-10s %-34s %-7s %-16s %-30s %-14s %s\n' ID ADDRESS TLS CARRIERS EDGES LABEL ECH
  for e in "${SP_LIST[@]}"; do
    sp_fields "$e"
    printf '%-10s %-34s %-7s %-16s %-30s %-14s %s\n' "$P_ID" "$P_ADDR" "$P_TLS" "$P_CARS" "${P_EDGES:--}" "$P_LABEL" "$(sp_ech_show "$P_ECH")"
  done
}
cmd_path() {
  local argc=$ARG_CONNECT
  CONNECT="" # the edges belong to the path, not to install.conf's CONNECT (an entry setting)
  need_root; set_paths; need_installed
  [ "$ROLE" = exit ] || die "share paths are for an exit"
  PATH_LABEL=${PATH_LABEL:-$LABEL_ARG}
  sp_load
  local e keep=() found=0 cars c edges tls label sc bak ech
  case "$PATH_SUB" in
    list | "")
      [ "$SP_SAVED" = 1 ] || info "no saved paths: these are the defaults derived from this install (path add saves them together with the new one)"
      sp_show ;;
    add)
      [ -n "$PATH_ID" ] && [ -n "$PATH_ADDR" ] || die "usage: hstun-ctl path add ID HOST:PORT [--carriers ws,http,chunk] [--connect IP:PORT,...] [--tls system|spki] [--label TEXT] [--ech cloudflare|BASE64]"
      [[ "$PATH_ID" =~ ^[a-z0-9_-]{1,16}$ ]] || die "a path id is 1-16 lowercase letters, digits, dash or underscore"
      sp_check_addr "$PATH_ADDR" || die "the address must be HOST:PORT (IPv6 in brackets), got: $PATH_ADDR"
      cars=${PATH_CARS:-chunk}; cars=${cars//[[:space:]]/}
      sc=$(sp_server_carriers)
      for c in ${cars//,/ }; do
        case "$c" in
          ws) case ",$sc," in *",ws,"*) ;; *) die "this exit's server.toml does not enable the ws carrier (carriers = $sc)" ;; esac ;;
          http | chunk) case ",$sc," in *",http,"*) ;; *) die "this exit's server.toml does not enable the http carrier, which http and chunk need (carriers = $sc)" ;; esac ;;
          *) die "--carriers takes ws, http and chunk (comma list), got: $c" ;;
        esac
      done
      [ -n "$cars" ] || die "--carriers needs at least one carrier"
      edges=${argc//[[:space:]]/}
      for e in ${edges//,/ }; do sp_check_edge "$e" || die "--connect wants ip:port[,ip:port...] (for example 104.16.0.1:443), got: $e"; done
      tls=${PATH_TLS:-system}
      case "$tls" in
        system) ;;
        spki) { [ "$MODE" != cloudflared ] && [ -s "$ETC/cert.pem" ]; } || die "--tls spki needs a direct exit with its own certificate ($ETC/cert.pem)" ;;
        *) die "--tls must be system or spki" ;;
      esac
      label=${PATH_LABEL:-$PATH_ID}
      [[ "$label" =~ ^[A-Za-z0-9._+\ -]{1,24}$ ]] || die "--label is 1-24 letters, digits, space, dot, dash, plus or underscore"
      for e in "${SP_LIST[@]}"; do sp_fields "$e"; [ "$P_ID" != "$PATH_ID" ] || die "path $PATH_ID exists (hstun-ctl path remove $PATH_ID first)"; done
      ech=${PATH_ECH//[[:space:]]/}; [ "$ech" != off ] || ech=""
      [ -z "$ech" ] || sp_check_ech "$ech" || die "--ech is cloudflare or a base64 ECHConfigList"
      [ -z "$ech" ] || [ "$MODE" = cloudflared ] || [[ "$PATH_ADDR" != *.* ]] || info "note: ECH only works for a path through Cloudflare (a direct server refuses the hello)"
      SP_LIST+=("$PATH_ID|$PATH_ADDR|$edges|$tls|$cars|$label${ech:+|$ech}")
      sp_save
      sp_show ;;
    set)
      # change the ECH setting of a saved path: hstun-ctl path set ID --ech cloudflare|BASE64|off
      [ -n "$PATH_ID" ] && [ -n "$PATH_ECH" ] || die "usage: hstun-ctl path set ID --ech cloudflare|BASE64|off"
      ech=${PATH_ECH//[[:space:]]/}; [ "$ech" != off ] || ech=""
      [ -z "$ech" ] || sp_check_ech "$ech" || die "--ech is cloudflare, a base64 ECHConfigList or off"
      for e in "${SP_LIST[@]}"; do
        sp_fields "$e"
        if [ "$P_ID" = "$PATH_ID" ]; then found=1; keep+=("$P_ID|$P_ADDR|$P_EDGES|$P_TLS|$P_CARS|$P_LABEL${ech:+|$ech}"); else keep+=("$e"); fi
      done
      [ "$found" = 1 ] || die "no path $PATH_ID (hstun-ctl path list)"
      SP_LIST=("${keep[@]}")
      sp_save
      sp_show ;;
    remove)
      [ -n "$PATH_ID" ] || die "usage: hstun-ctl path remove ID"
      for e in "${SP_LIST[@]}"; do sp_fields "$e"; if [ "$P_ID" = "$PATH_ID" ]; then found=1; else keep+=("$e"); fi; done
      [ "$found" = 1 ] || die "no path $PATH_ID (hstun-ctl path list)"
      [ "${#keep[@]}" -gt 0 ] || die "that is the last path; an exit needs one (hstun-ctl path reset goes back to the default)"
      SP_LIST=("${keep[@]}")
      sp_save
      sp_show ;;
    reset)
      [ "$SP_SAVED" = 1 ] || { info "no saved paths: already the defaults"; return 0; }
      bak="$ETC/install.conf.bak-$(date +%Y%m%d-%H%M%S)"
      cp -p "$ETC/install.conf" "$bak"; SHARE_PATHS=""; save_conf
      info "saved paths removed; the defaults apply again (backup: $bak)"
      sp_load; sp_show ;;
    *) die "usage: hstun-ctl path list | add ID HOST:PORT [flags] | set ID --ech VALUE | remove ID | reset" ;;
  esac
}
urlenc() { # percent-encode like Go's url.PathEscape for the share line name
  local LC_ALL=C s=$1 i c out=""
  for ((i = 0; i < ${#s}; i++)); do
    c=${s:i:1}
    case "$c" in [A-Za-z0-9._~-]) out+=$c ;; *) out+=$(printf '%%%02X' "'$c") ;; esac
  done
  printf '%s' "$out"
}
json_esc() { local s=${1//\\/\\\\}; printf '%s' "${s//\"/\\\"}"; }
# emit_lines NAME TOKEN SECRET HELLO_KEY: one share line per selected path and carrier for one user's key
emit_lines() {
  local name=$1 tok=$2 sec=$3 hk=$4 dot prefix e c code lname body n=0 first=1 line
  dot=$(printf '\xc2\xb7'); prefix=${LABEL_ARG:-${NAME:-$(hostname -s 2>/dev/null || echo exit)}}
  [[ "$prefix" =~ ^[A-Za-z0-9._+\ -]{1,32}$ ]] || die "--label is 1-32 letters, digits, space, dot, dash, plus or underscore"
  sp_load
  [ "$JSON" != 1 ] || printf '{"private":true,"user":"%s","exit":"%s","lines":[' "$(json_esc "$name")" "$(json_esc "$prefix")"
  for e in "${SP_LIST[@]}"; do
    sp_fields "$e"
    if [ -n "$LINE_PATH" ]; then case ",$LINE_PATH," in *",$P_ID,"*) ;; *) continue ;; esac; fi
    for c in ${P_CARS//,/ }; do
      if [ -n "$LINE_CARRIER" ] && [ "$LINE_CARRIER" != "$c" ]; then continue; fi
      code=$(PATH_SRV=$P_ADDR PATH_CAR=$c PATH_TLS=$P_TLS USER_SECRET_HEX=$sec USER_TOKEN_OUT=$tok USER_HELLO_KEY_OUT=$hk USER_CONNECT_OUT=$P_EDGES USER_ECH_OUT=$P_ECH make_join secret)
      lname="$prefix $dot $c $P_LABEL"; body=${code#hstun-pair:}
      line="hstun://$body#$(urlenc "$lname")"
      if [ "$JSON" = 1 ]; then
        [ "$first" = 1 ] || printf ','
        printf '{"name":"%s","path":"%s","carrier":"%s","server":"%s","connect":"%s","tls":"%s","ech":"%s","line":"%s"}' "$(json_esc "$lname")" "$P_ID" "$c" "$P_ADDR" "$P_EDGES" "$P_TLS" "$(sp_ech_show "$P_ECH" | sed 's/^-$//')" "$line"
      else printf '%s\n' "$line"; fi
      first=0; n=$((n + 1))
    done
  done
  [ "$JSON" != 1 ] || printf ']}\n'
  [ "$n" -gt 0 ] || die "no path and carrier matches (hstun-ctl path list shows what is defined)"
  warn "these lines contain ${name}'s key: private, give them only to that person (or put them in the subscription with hsub user set-hstun)"
}

# ---------- failed installs and leftovers ----------
# Test hook: HSTUN_TEST_FAIL_AT=check|units|firewall makes the install fail at that step, check-int|units-int sends it Ctrl+C there (staging tests only).
fail_at() {
  if [ "${HSTUN_TEST_FAIL_AT:-}" = "$1" ]; then die "test hook: forced failure at $1"; fi
  if [ "${HSTUN_TEST_FAIL_AT:-}" = "$1-int" ]; then kill -INT $$; sleep 1; fi # Ctrl+C at that step
  return 0
}
# A first install that stops half-way must not leave config files without install.conf (hstun-ctl would neither manage
# nor remove them, and the next install would refuse). FRESH is set when this run creates the instance and cleared
# by the first save_conf; the EXIT trap then calls rollback_fresh.
FRESH=0 FRESH_ETC_EXISTED=0 FRESH_SNAPSHOT="" DECOY_CREATED=0
begin_fresh() {
  [ -f "$ETC/install.conf" ] && return 0
  FRESH=1
  if [ -d "$ETC" ]; then FRESH_ETC_EXISTED=1; FRESH_SNAPSHOT=$(ls -A "$ETC" 2>/dev/null || true); else FRESH_ETC_EXISTED=0; FRESH_SNAPSHOT=""; fi
}
remove_instance_files() { # units, firewall rules and the certificate hook of the current instance (NAME/UNIT set)
  local u
  for u in $(units_of_instance); do
    sysd disable --now "$u" >/dev/null 2>&1 || true
    rm -f "${SYSTEMD_DIR:?}/${u:?}"
  done
  sysd daemon-reload
  fw_remove
  rm -f "/etc/letsencrypt/renewal-hooks/deploy/${UNIT:?}.sh" "/etc/letsencrypt/renewal-hooks/pre/$UNIT.sh" "/etc/letsencrypt/renewal-hooks/post/$UNIT.sh"
}
rollback_fresh() {
  [ "$FRESH" = 1 ] || return 0
  FRESH=0; set +e
  warn "the install did not finish; removing what it wrote so that the next run starts clean"
  remove_instance_files
  local f
  if [ -n "${ETC:-}" ] && [ -d "$ETC" ]; then
    # only what this run added: files that were there before (for example a certificate you pointed --cert at) stay
    for f in "$ETC"/* "$ETC"/.[!.]*; do
      [ -e "$f" ] || continue
      case $'\n'"$FRESH_SNAPSHOT"$'\n' in *$'\n'"${f##*/}"$'\n'*) continue ;; esac
      rm -rf "${f:?}"
    done
    [ "$FRESH_ETC_EXISTED" = 1 ] || rmdir "$ETC" 2>/dev/null
  fi
  [ "$DECOY_CREATED" = 1 ] && [ -z "$DECOY_DIR" ] && [ -n "${DECOY_TARGET:-}" ] && rm -rf "${DECOY_TARGET:?}"
  info "nothing of this install was left behind. Fix the problem shown above and run the install again."
}
unit_references() { # DIR: true when an hstun unit file runs a config inside DIR
  local line
  while IFS= read -r line; do
    case "${line##*|}" in "$1"/*) return 0 ;; esac
  done < <(adopt_candidates)
  return 1
}
is_orphan() { # DIR: config files, no install.conf, and no service that uses them (what a stopped install leaves)
  [ -f "$1/install.conf" ] && return 1
  [ -f "$1/server.toml" ] || [ -f "$1/client.toml" ] || return 1
  unit_references "$1" && return 1
  return 0
}
orphan_dirs() {
  local d
  for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do [ -d "$d" ] && is_orphan "$d" && echo "$d"; done
  return 0
}
clean_dir() { # DIR: private backup, then remove
  local d=$1 out
  out="${HSTUN_BACKUP_DIR:-/root}/hstun-leftover-${d##*/}-$(date +%Y%m%d-%H%M%S).tar.gz"
  ( umask 077; tar -czf "$out" -C "${d%/*}" "${d##*/}" 2>/dev/null ) || die "could not write the backup $out; nothing was removed"
  rm -rf "${d:?}"
  info "removed $d (private backup with its secret and certificate: $out)"
  case "$ORIG_PWD/" in "$d"/*) warn "your shell was inside $d, which no longer exists. Run: cd /" ;; esac
}
offer_clean() { # DIR: leftovers of an unfinished install block a new install; remove them, or say how
  local d=$1
  info "found leftovers of an unfinished install in $d: config files that no service uses and hstun-ctl does not manage"
  if [ "$YES" != 1 ] && [ -z "$TTY" ]; then die "remove them with: hstun-ctl clean${NAME:+ --name $NAME}   (a private backup is written first), or choose another --name"; fi
  confirm "Back them up and remove them, then continue?" n || die "left in place. Remove them with: hstun-ctl clean${NAME:+ --name $NAME}, or choose another --name"
  clean_dir "$d"
}
cmd_clean() {
  need_root
  local d list=()
  if [ -n "$NAME" ]; then set_paths; if is_orphan "$ETC"; then list=("$ETC"); fi
  else while IFS= read -r d; do [ -n "$d" ] && list+=("$d"); done < <(orphan_dirs); fi
  if [ "${#list[@]}" = 0 ]; then info "no leftovers of unfinished installs found"; return 0; fi
  for d in "${list[@]}"; do
    info "leftovers in $d: $(ls -A "$d" | tr '\n' ' ')"
    if confirm "Back up and remove $d?" y; then clean_dir "$d"; else info "left $d in place"; fi
  done
}

# An instance of this name exists: say what it is and let the user keep, change or reinstall it.
# Returns 1 when the user chose to keep it unchanged.
existing_prompt() {
  [ -f "$ETC/install.conf" ] || return 0
  grep -q '^ADOPTED=1' "$ETC/install.conf" && return 0 # guard_existing explains that one
  local sum c k dump=""
  sum=$( (reset_conf; load_conf
    if [ "$ROLE" = exit ]; then printf 'exit, mode %s, port %s%s, forwards to %s' "$MODE" "${PORT:-$BACKEND_PORT}" "${DOMAIN:+, domain $DOMAIN}" "$FORWARD_TARGET"
    else printf 'entry, %s via %s, listens on %s' "$SERVER" "${CARRIER:-ws}" "$FORWARD_LISTEN"; fi) )
  info "instance ${NAME:-default} is already installed: $sum"
  if [ "$REINSTALL" = 1 ]; then reinstall_wipe; return 0; fi
  if [ "$RECONFIGURE" = 1 ] && { [ "$EDIT_MODE" != 1 ] || [ "$YES" = 1 ] || [ -z "$TTY" ]; }; then return 0; fi
  if [ "$YES" = 1 ] || [ -z "$TTY" ]; then return 0; fi
  if [ "$EDIT_MODE" = 1 ]; then c=2
  else
    echo "  1) Keep it as it is (nothing changes)"
    echo "  2) Change settings (the certificate, secret and paths are kept, so paired entries keep working)"
    echo "  3) Reinstall from scratch (new certificate, secret and paths: every entry must be paired again)"
    c=""; ask c "Choose" 1
  fi
  case "$c" in
    1) info "nothing changed"; return 1 ;;
    2) for k in MODE FORWARD_TARGET PORT DOMAIN ALLOW_FROM SERVER CARRIER FORWARD_LISTEN FORWARD_NAME CONNECT SNI; do
         dump=$(reset_conf; load_conf; printf 'DEF_%s=%q\n' "$k" "${!k-}")
         eval "$dump"; SKIP_LOAD="$SKIP_LOAD $k"
       done ;;
    3) reinstall_wipe ;;
    *) die "choose 1, 2 or 3" ;;
  esac
}
reinstall_wipe() {
  # stop the running instance first, otherwise its own listener makes the new port check fail
  ( reset_conf; load_conf; for u in $(service_units); do sysd stop "$u"; done ) || true
  rm -f "${ETC:?}/cert.pem" "${ETC:?}/key.pem" "${ETC:?}/secret" "${ETC:?}/install.conf" "${ETC:?}/server.toml" "${ETC:?}/client.toml"
  info "starting from scratch: new certificate, secret and paths"
}
need_installed() {
  if [ ! -f "$ETC/install.conf" ]; then
    if is_orphan "$ETC"; then die "$ETC holds leftovers of an unfinished install, not a working instance. Remove them with: hstun-ctl clean${NAME:+ --name $NAME}   (a private backup is written first)"; fi
    die "no hstun instance${NAME:+ named $NAME} found in $ETC (install it first)"
  fi
  load_conf
}

# ---------- certificates ----------
spki_of() { openssl x509 -in "$1" -pubkey -noout | openssl pkey -pubin -outform der | openssl dgst -sha256 -hex | sed 's/^.*= //'; }
cert_selfsigned() { # dir
  local san=()
  [ -n "$DOMAIN" ] && san=(-addext "subjectAltName=DNS:$DOMAIN")
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout "$1/key.pem" -out "$1/cert.pem" \
    -days 3650 -subj "/CN=${DOMAIN:-localhost}" ${san[@]+"${san[@]}"} 2>/dev/null
  chmod 0600 "$1/key.pem"; chmod 0644 "$1/cert.pem"
}
cert_acme() {
  [ -n "$DOMAIN" ] || die "--acme needs --domain"
  info "requesting a Let's Encrypt certificate for $DOMAIN (port 80 must be free and the name must point at this host)"
  ensure_cmds certbot
  local em=(--register-unsafely-without-email)
  [ -n "$EMAIL" ] && em=(-m "$EMAIL")
  certbot certonly --standalone --non-interactive --agree-tos "${em[@]}" -d "$DOMAIN" >/dev/null || die "certbot failed (is port 80 free and $DOMAIN pointing here?)"
  CERT="/etc/letsencrypt/live/$DOMAIN/fullchain.pem"; KEY="/etc/letsencrypt/live/$DOMAIN/privkey.pem"
}

# ---------- firewall ----------
# HSTUN_UFW_DIR (with HSTUN_UFW_DEFAULT and HSTUN_UFW_CMD, a stub) lets the staging tests run these against files of their
# own; in test mode without it the firewall is never touched.
UFW_DIR="${HSTUN_UFW_DIR:-/etc/ufw}" UFW_DEFAULT="${HSTUN_UFW_DEFAULT:-/etc/default/ufw}" UFW_CMD="${HSTUN_UFW_CMD:-ufw}"
fw_skip() { { [ "$TEST" = 1 ] && [ -z "${HSTUN_UFW_DIR:-}" ]; } || [ -n "$NO_FW" ]; }
ufwc() { "$UFW_CMD" "$@"; }
ufw_active() { have "$UFW_CMD" && ufwc status 2>/dev/null | grep -q '^Status: active'; }
fw_allow() { # port [from]
  fail_at firewall
  fw_skip && return 0
  if ! ufw_active; then warn "ufw is not active: open $1/tcp in your firewall yourself"; return 0; fi
  if [ -n "${2:-}" ]; then
    if ! ufwc allow from "$2" to any port "$1" proto tcp comment "$UNIT" >/dev/null; then
      warn "ufw refused 'allow from $2 to any port $1' (an IPv6 source with IPV6=no in ufw?): open it yourself"; return 0
    fi
    FW_PORTS="$FW_PORTS $1@$2"
  else
    ufwc allow "$1/tcp" comment "$UNIT" >/dev/null
    FW_PORTS="$FW_PORTS $1"
  fi
  info "ufw: allowed $1/tcp${2:+ from $2}"
}
connlimit_edit() { # FILE CHAIN MASK PORT: add the per-source cap after the loopback accept line (idempotent)
  local f=$1 chain=$2 mask=$3 port=$4
  [ -f "$f" ] || return 1
  grep -q "hstun-connlimit $UNIT begin" "$f" && return 0
  cp -p "$f" "$f.pre-$UNIT"
  awk -v u="$UNIT" -v p="$port" -v ch="$chain" -v m="$mask" '{print} $0 ~ ("^-A " ch " -i lo -j ACCEPT") && !d {
    print "# hstun-connlimit " u " begin"
    print "-A " ch " -p tcp --dport " p " --syn -m connlimit --connlimit-above 64 --connlimit-mask " m " -j REJECT --reject-with tcp-reset"
    print "# hstun-connlimit " u " end"; d=1 }' "$f" >"$f.new" && mv "$f.new" "$f"
  grep -q "hstun-connlimit $UNIT begin" "$f" || { warn "$f has no '-A $chain -i lo -j ACCEPT' line: no per-source cap added there"; return 1; }
}
fw_connlimit() { # port: at most 64 concurrent connections per source IP (nginx limit_conn does not count silent connections)
  fw_skip && return 0
  if ufw_active && [ -f "$UFW_DIR/before.rules" ]; then
    connlimit_edit "$UFW_DIR/before.rules" ufw-before-input 32 "$1" || true
    # IPv6: per /64, when this exit listens on IPv6
    if [ "$IPV6" = 1 ]; then
      if ! grep -qi '^IPV6=yes' "$UFW_DEFAULT" 2>/dev/null; then
        warn "ufw does not manage IPv6 (IPV6=yes is not set in $UFW_DEFAULT): IPv6 connections to $1/tcp get no firewall cap (hstun's own per-/64 limits still apply)"
      elif [ -f "$UFW_DIR/before6.rules" ]; then
        connlimit_edit "$UFW_DIR/before6.rules" ufw6-before-input 64 "$1" || true
      else
        warn "$UFW_DIR/before6.rules is missing: no IPv6 per-/64 cap on $1/tcp"
      fi
    fi
    ufwc reload >/dev/null
    # shellcheck disable=SC2034  # saved to install.conf through CONF_KEYS
    CONNLIMIT_PORT=$1
    local v6note=""; [ "$IPV6" = 1 ] && v6note=" (IPv6: per /64)"
    info "ufw: per-source cap of 64 concurrent connections on $1/tcp$v6note"
  else
    warn "ufw is not active: add a per-source connection cap on $1/tcp yourself (iptables -m connlimit --connlimit-above 64)"
  fi
}
fw_clear_allows() { # delete the allow rules this instance made (a re-run adds them again, maybe with other sources)
  fw_skip && return 0
  local p
  if ufw_active; then
    for p in $FW_PORTS; do
      case "$p" in
        *@*) ufwc --force delete allow from "${p#*@}" to any port "${p%%@*}" proto tcp >/dev/null 2>&1 || true ;;
        *) ufwc --force delete allow "$p/tcp" >/dev/null 2>&1 || true ;;
      esac
    done
  fi
  FW_PORTS=""
}
fw_remove() {
  fw_skip && return 0
  local f
  if ufw_active; then
    fw_clear_allows
    for f in "$UFW_DIR/before.rules" "$UFW_DIR/before6.rules"; do
      if grep -q "hstun-connlimit $UNIT begin" "$f" 2>/dev/null; then
        sed -i "/# hstun-connlimit $UNIT begin/,/# hstun-connlimit $UNIT end/d" "$f"
        ufwc reload >/dev/null
      fi
    done
  fi
}

# ---------- rendering ----------
render_units() { # prints nothing; writes unit files
  local cap=""
  if [ "$ROLE" = exit ] && [ "$MODE" = direct ] && [ "$PORT" -lt 1024 ] 2>/dev/null; then
    cap=$'AmbientCapabilities=CAP_NET_BIND_SERVICE\nCapabilityBoundingSet=CAP_NET_BIND_SERVICE'
  else
    cap=$'AmbientCapabilities=\nCapabilityBoundingSet='
  fi
  local sub=server statedir=""; [ "$ROLE" = entry ] && sub=client
  [ "$sub" = server ] && statedir="StateDirectory=hstun${NAME:+-$NAME}"$'\n'"StateDirectoryMode=0700" # usage.json lives there
  cat >"$SYSTEMD_DIR/$UNIT-$sub.service" <<EOF
[Unit]
Description=hstun $sub ($ROLE${NAME:+, $NAME})
After=network-online.target
Wants=network-online.target

[Service]
User=$SVC_USER
Group=$SVC_USER
ExecStart=$BIN_DIR/hstun $sub -config $ETC/$sub.toml
$statedir
Restart=always
RestartSec=3
LimitNOFILE=8192
MemoryMax=512M
TasksMax=4096
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectControlGroups=true
$([ "$ROLE" = entry ] && [ -n "$SUBSCRIPTION" ] && echo "StateDirectory=hstun${NAME:+-$NAME}")
$cap
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectClock=true
ProtectHostname=true
ProcSubset=pid
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources
UMask=0077

[Install]
WantedBy=multi-user.target
EOF
}
render_nginx_units() {
  local nb; nb=$(command -v nginx || echo /usr/sbin/nginx)
  cat >"$SYSTEMD_DIR/$UNIT-nginx.service" <<EOF
[Unit]
Description=nginx in front of hstun ($UNIT)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
RuntimeDirectory=$UNIT-nginx
RuntimeDirectoryMode=0755
ExecStartPre=$nb -t -c $ETC/nginx.conf
ExecStart=$nb -c $ETC/nginx.conf -g 'daemon off;'
ExecReload=/bin/kill -HUP \$MAINPID
Restart=always
RestartSec=3
LimitNOFILE=8192
NoNewPrivileges=yes
ProtectSystem=full
ProtectHome=yes
PrivateTmp=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
ProtectKernelModules=yes
LockPersonality=yes
RestrictRealtime=yes

[Install]
WantedBy=multi-user.target
EOF
  cat >"$SYSTEMD_DIR/$UNIT-nginx-reload.service" <<EOF
[Unit]
Description=Reload the hstun nginx ($UNIT) so it picks up a renewed certificate

[Service]
Type=oneshot
ExecStart=/bin/systemctl reload $UNIT-nginx.service
EOF
  cat >"$SYSTEMD_DIR/$UNIT-nginx-reload.path" <<EOF
[Unit]
Description=Reload the hstun nginx ($UNIT) when its certificate changes

[Path]
PathChanged=$CERT
Unit=$UNIT-nginx-reload.service

[Install]
WantedBy=multi-user.target
EOF
  cat >"$SYSTEMD_DIR/$UNIT-nginx-reload.timer" <<EOF
[Unit]
Description=Weekly safety reload of the hstun nginx ($UNIT)

[Timer]
OnCalendar=weekly
RandomizedDelaySec=6h
Persistent=true
Unit=$UNIT-nginx-reload.service

[Install]
WantedBy=timers.target
EOF
}
render_nginx_conf() {
  local ngu=nobody
  getent passwd www-data >/dev/null 2>&1 && ngu=www-data
  [ "$ngu" = nobody ] && getent passwd nginx >/dev/null 2>&1 && ngu=nginx
  cat >"$ETC/nginx.conf" <<EOF
# nginx in front of hstun ($UNIT): ordinary TLS termination, a static decoy site, and a reverse proxy for exactly two paths.
user $ngu;
worker_processes 1;
worker_rlimit_nofile 8192;
pid /run/$UNIT-nginx/nginx.pid;
error_log stderr warn;
# each proxied connection needs two (client and hstun): room for 64 per source from many sources, above hstun's max_conns
events { worker_connections 4096; }

http {
    access_log off;
    server_tokens off;
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    client_body_temp_path /run/$UNIT-nginx/body;
    proxy_temp_path /run/$UNIT-nginx/proxy;
    fastcgi_temp_path /run/$UNIT-nginx/fastcgi;
    uwsgi_temp_path /run/$UNIT-nginx/uwsgi;
    scgi_temp_path /run/$UNIT-nginx/scgi;

    # per-source key for limit_conn: an IPv4 address, or the /64 of an IPv6 one (one host can rotate through a
    # whole /64). \$remote_addr is in RFC 5952 form; the first match wins. A /64 whose prefix has zero groups can
    # appear under up to three keys (written with or without "::"), so such a source gets at most three times the cap.
    map \$remote_addr \$hstun_src {
        "~\\."                                                        \$binary_remote_addr;
        "~^(?<p4>[0-9a-f]+:[0-9a-f]+:[0-9a-f]+:[0-9a-f]+):"          \$p4;
        "~^::(?<q1>[0-9a-f]+):(?<q2>[0-9a-f]+)(:[0-9a-f]+){4}\$"    ::\$q1:\$q2;
        "~^(?<r0>[0-9a-f]*)::(?<r1>[0-9a-f]+)(:[0-9a-f]+){4}\$"     \$r0::\$r1;
        "~^(?<z0>[0-9a-f:]*)::"                                      \$z0::;
        default                                                     \$binary_remote_addr;
    }
    limit_conn_zone \$hstun_src zone=perip:2m;
    ssl_session_cache shared:SSL:2m;
    ssl_session_timeout 10m;
$(nginx_clean_http)
    sendfile on;
    keepalive_timeout 75s;
    client_header_timeout 10s;   # also bounds the TLS handshake
    client_body_timeout 20s;
    send_timeout 20s;

    server {
        listen 0.0.0.0:$PORT ssl http2;
$([ "$IPV6" = 1 ] && echo "        listen [::]:$PORT ssl http2;")
        server_name $DOMAIN;
        ssl_certificate     $CERT;
        ssl_certificate_key $KEY;
        ssl_protocols TLSv1.2 TLSv1.3;
        limit_conn perip 64;
        client_max_body_size 16m;
$(nginx_clean_main)

        root $DECOY_TARGET;
        index index.html;

        proxy_intercept_errors on;
        proxy_buffer_size 64k;
        proxy_buffers 4 64k;
        proxy_busy_buffers_size 64k;
        client_body_buffer_size 128k;
$(nginx_error_page "        ")

        location / {
            try_files \$uri \$uri/ =404;
$(nginx_static "            ")
        }

        # WebSocket carrier: only a real upgrade request reaches hstun.
        location = $WS_PATH {
            if (\$http_upgrade != "websocket") { return 404; }
            proxy_pass http://127.0.0.1:$BACKEND_PORT;
            proxy_http_version 1.1;
            proxy_set_header Upgrade \$http_upgrade;
            proxy_set_header Connection "upgrade";
            proxy_set_header Host \$host;
            proxy_set_header X-Real-IP \$remote_addr;
            proxy_buffering off;
            proxy_read_timeout 3600s;
            proxy_send_timeout 3600s;
        }

        # HTTP and chunk carriers: POST only, streamed without buffering.
        location ^~ $HTTP_PATH/ {
            if (\$request_method != POST) { return 404; }
            proxy_pass http://127.0.0.1:$BACKEND_PORT;
            proxy_http_version 1.1;
            proxy_set_header Connection "";
            proxy_set_header Host \$host;
            proxy_set_header X-Real-IP \$remote_addr;
            proxy_buffering off;
            proxy_request_buffering off;
            proxy_read_timeout 120s;
            proxy_send_timeout 120s;
        }
    }
$(nginx_clean_servers)
}
EOF
}
check_limits() { # --max-mbit, --max-new-streams and --drain-timeout, whichever were given
  case "$MAX_MBIT" in "") ;; *[!0-9.]* | . | *.*.*) die "--max-mbit must be a number (megabits per second, 0 = no limit)" ;; esac
  case "$MAX_NEW_STREAMS" in "") ;; *[!0-9]*) die "--max-new-streams must be a whole number (new streams per second, 0 = no limit)" ;; esac
  case "$DRAIN_TIMEOUT" in "" | [0-9]*s | [0-9]*m) ;; *) die "--drain-timeout must look like 10s or 1m (0s = stop at once)" ;; esac
  case "$PADDING" in "" | off | light | strong) ;; *) die "--padding must be off, light or strong" ;; esac
  case "$MIN_PROTOCOL" in "" | 2 | 3) ;; *) die "--min-protocol must be 2 or 3" ;; esac
  case "$UDP" in "" | off | dns | on) ;; *) die "--udp must be off, dns or on" ;; esac
  case "$TLS_FRAGMENT" in
    "" | off | tcp) ;;
    record | both) warn "tls_fragment=$TLS_FRAGMENT broke a real path (the session came up, then no data moved); kept from the existing settings, but use --tls-fragment tcp or off" ;;
    *) die "--tls-fragment must be off or tcp" ;;
  esac
  check_connect
  case "$CHUNK_REUSE" in "" | on | off) ;; *) die "--chunk-reuse must be on or off" ;; esac
  case "$SESSION_AGE" in "" | auto | off | [0-9]*m | [0-9]*h) ;; *) die "--session-age must be auto, off, or a duration like 30m or 2h (at least 1m)" ;; esac
  case "$TLS_FINGERPRINT" in "" | go | chrome | chrome_nopq | firefox | safari | ios | android) ;; *) die "--tls-fingerprint must be chrome, chrome_nopq, firefox, safari, ios, android or go" ;; esac
}
check_connect() { # --connect: one IP:PORT or a comma-separated list of them
  local a
  [ -n "$CONNECT" ] || return 0
  CONNECT=${CONNECT// /}
  for a in ${CONNECT//,/ }; do
    case "$a" in *:[0-9]*) ;; *) die "--connect must be IP:PORT or a comma-separated list of them (got $a)" ;; esac
  done
}
connect_toml() { # the connect line: a string for one address (as before), an array for several
  local a items=""
  case "$CONNECT" in
    *,*) for a in ${CONNECT//,/ }; do items="$items\"$a\", "; done; echo "connect     = [${items%, }]" ;;
    *) echo "connect     = \"$CONNECT\"" ;;
  esac
}
render_server_toml() {
  local listen tls="" trust="" allow="" lim="" users=""
  if [ "$UDP" = on ] && [ "$SOCKS_EXIT" != 1 ]; then # UDP goes through the SOCKS exit
    SOCKS_EXIT=1
    info "turning on the SOCKS exit: --udp on carries UDP to the destinations device apps and SOCKS clients name"
  fi
  [ "$USERS" = 1 ] && users="user_master_files = [\"$ETC/user-master\"]
users_revoked_file = \"$ETC/users-revoked\"
users_file = \"$ETC/users.tsv\"
usage_file = \"$(usage_path)\""
  check_limits
  [ -n "$MAX_MBIT" ] && lim="${lim}max_mbit_per_key = $MAX_MBIT
"
  [ -n "$MAX_NEW_STREAMS" ] && lim="${lim}max_new_streams_per_sec_per_key = $MAX_NEW_STREAMS
"
  [ -n "$DRAIN_TIMEOUT" ] && lim="${lim}drain_timeout = \"$DRAIN_TIMEOUT\"
"
  [ -n "$PADDING" ] && lim="${lim}padding = \"$PADDING\"
"
  [ -n "$MIN_PROTOCOL" ] && lim="${lim}min_protocol = $MIN_PROTOCOL
"
  case "$MODE" in
    nginx) listen="127.0.0.1:$BACKEND_PORT"; trust='trust_proxy  = "loopback"' ;;
    cloudflared) listen="127.0.0.1:$BACKEND_PORT"; trust='trust_proxy  = "cloudflared"' ;;
    direct)
      if [ "$IPV6" = 1 ]; then listen="[::]:$PORT"; else listen="0.0.0.0:$PORT"; fi # [::] is dual-stack (bindv6only=0 is checked)
      tls="tls_cert     = \"$ETC/cert.pem\"
tls_key      = \"$ETC/key.pem\""
      if [ -n "$ALLOW_FROM" ]; then
        local items="" c
        for c in ${ALLOW_FROM//,/ }; do items="$items\"$c\", "; done
        allow="allow_from    = [${items%, }]"
      fi ;;
  esac
  cat >"$ETC/server.toml" <<EOF
# hstun exit, generated by install.sh (mode: $MODE). Edit and run: systemctl restart $UNIT-server
[server]
role         = "exit"
listen       = "$listen"
$trust
$tls
$allow
carriers     = ["ws", "http"]
ws_path      = "$WS_PATH"
http_path    = "$HTTP_PATH"
decoy_dir    = "$DECOY_TARGET"
secret_files = ["$ETC/secret"]
$users

max_conns       = 512
max_conns_per_ip = 64
max_sessions_per_key    = 16
max_streams_per_session = 256
auth_fail_per_min_per_ip = 10
idle_timeout    = "10m"
admin_listen    = "127.0.0.1:$ADMIN_PORT"
${lim}
[[forward]]
name   = "x1"
target = "$FORWARD_TARGET"

[socks_exit]
# on for device apps (hstun-ctl user add, --socks-exit): each connection goes to its own destination;
# private and loopback addresses and port 25 stay refused
enabled      = $([ "$SOCKS_EXIT" = 1 ] && echo true || echo false)
deny_private = true
allow_ports  = []
# UDP through the SOCKS exit: off, dns (port 53 only, the default) or on (calls, games, QUIC; hstun-ctl edit --udp on)
udp          = "${UDP:-dns}"
EOF
}
render_client_toml() {
  local verify="tls_verify  = \"system\"" conn="" sni="" socks="" ch="" drain="" fp="" conns=$CONNS
  check_limits
  [ -n "$TLS_FINGERPRINT" ] && fp="tls_fingerprint = \"$TLS_FINGERPRINT\""
  [ -n "$TLS_FRAGMENT" ] && fp="${fp}
tls_fragment = \"$TLS_FRAGMENT\""
  [ -n "$PADDING" ] && fp="${fp}
padding = \"$PADDING\""
  [ -n "$MIN_PROTOCOL" ] && fp="${fp}
min_protocol = $MIN_PROTOCOL"
  [ -n "$SESSION_AGE" ] && fp="${fp}
session_age = \"$SESSION_AGE\""
  [ -n "$DRAIN_TIMEOUT" ] && drain="drain_timeout = \"$DRAIN_TIMEOUT\""
  [ "$TLS_VERIFY" = spki ] && verify="tls_verify  = \"spki\"
spki_sha256 = \"$SPKI\""
  [ -n "$CONNECT" ] && conn=$(connect_toml)
  [ -n "$SNI" ] && sni="sni         = \"$SNI\""
  [ "$CARRIER" = chunk ] && ch="chunk_parallel = $CHUNK_PARALLEL"
  [ -n "$CHUNK_REUSE" ] && ch="${ch:+$ch
}chunk_reuse = \"$CHUNK_REUSE\""
  [ -n "$SOCKS_LISTEN" ] && socks="
[socks]
enabled = true
listen  = \"$SOCKS_LISTEN\""
  cat >"$ETC/client.toml" <<EOF
# hstun entry, generated by install.sh. Edit and run: systemctl restart $UNIT-client
[client]
role        = "entry"
server      = "$SERVER"
$conn
$sni
carrier     = "$CARRIER"
ws_path     = "$WS_PATH"
http_path   = "$HTTP_PATH"
conns       = $conns
$ch
secret_file = "$ETC/secret"
$([ -n "$USER_TOKEN" ] && echo "user_token  = \"$USER_TOKEN\"")
$([ -n "$HELLO_KEY" ] && echo "hello_key   = \"$HELLO_KEY\"")
name        = "$(hostname -s 2>/dev/null || echo entry)${NAME:+-$NAME}"
$verify
$fp
ping        = "25s"
idle_timeout = "10m"
max_streams_per_session = 256
forward_max_conns_per_ip = 64
admin_listen = "127.0.0.1:$ADMIN_PORT"
$drain

[[forward]]
name   = "$FORWARD_NAME"
listen = "$FORWARD_LISTEN"
$socks
EOF
}
check_conf() { # file mode
  fail_at check
  "$BIN_DIR/hstun" check -config "$1" -mode "$2" >/dev/null || die "generated config is invalid: $1"
}
install_decoy() {
  if [ -n "$DECOY_DIR" ]; then DECOY_TARGET="$DECOY_DIR"; return 0; fi
  [ -d "$DECOY_TARGET" ] && return 0
  DECOY_CREATED=1
  decoy_generate "$DECOY_TARGET" "${DECOY_SEED:-$(decoy_host_seed)}" || decoy_copy_example
}

# ---------- decoy site (generated) and clean exit ----------
decoy_host_seed() { # the default seed: this host and instance, so every host (and every instance on it) has its own site
  printf '%s/%s%s' "$(hostname 2>/dev/null || echo host)" "$(cat /etc/machine-id 2>/dev/null || true)" "${NAME:+/$NAME}"
}
decoy_find_bin() { # [fetch]: sets DECOY_BIN to an hstun that has the decoy command: the installed one, the instance's, or the release's
  local b
  DECOY_BIN=""
  for b in "$BIN_DIR/hstun" "$(inst_bin)"; do
    # -mark: a generator that writes the .hstun-decoy marker and refuses foreign directories (0.9.1 and later)
    if [ -x "$b" ] && "$b" decoy -h 2>&1 | grep -q -- '-mark'; then DECOY_BIN=$b; return 0; fi
  done
  [ "${1:-}" = fetch ] || return 1
  info "the installed hstun has no (current) decoy generator; using the one in the release (the binary your units run is not replaced)"
  fetch_release
  [ -x "$STAGE/hstun" ] && "$STAGE/hstun" decoy -h 2>&1 | grep -q -- '-mark' || return 1
  DECOY_BIN="$STAGE/hstun"
}
decoy_generate() { # DIR SEED [replace]: write a generated site to DIR
  local dir=$1 seed=$2 args=()
  case "$DECOY_KIND" in "" | blog | docs | portfolio | smallbiz) ;; *) die "--kind must be blog, docs, portfolio or smallbiz" ;; esac
  decoy_find_bin "${3:+fetch}" || return 1
  [ -n "$DECOY_KIND" ] && args+=(-kind "$DECOY_KIND")
  case "$DOMAIN" in "" | *[!A-Za-z0-9.-]*) ;; *) args+=(-domain "$DOMAIN") ;; esac
  [ -n "${3:-}" ] && args+=(-replace)
  [ -n "${DECOY_FORCE:-}" ] && args+=(-force)
  install -d -m 0755 "${dir%/*}"
  "$DECOY_BIN" decoy -out "$dir" -seed "$seed" "${args[@]}" >/dev/null || return 1
  chmod -R u=rwX,go=rX "$dir"
}
decoy_copy_example() { # the old static example, for a release without the generator
  install -d -m 0755 "$DECOY_TARGET"
  cp "$SHARE_DIR/decoy-example/"* "$DECOY_TARGET/"
  # a decoy identical on every host is itself a fingerprint: give each host its own title
  local titles=("Workshop notes" "Garden log" "Bench notes" "Study notes" "Trail journal" "Kitchen notes") t
  t=${titles[$((RANDOM % ${#titles[@]}))]}
  sed -i "s/Field notes/$t/g" "$DECOY_TARGET/index.html" "$DECOY_TARGET/notes.html" "$DECOY_TARGET/about.html" 2>/dev/null || true
  chmod 0644 "$DECOY_TARGET"/*
}
# hstun-ctl decoy regenerate [--kind K] [--seed S]: write the site again into the instance's decoy_dir, swapped in at once, the old one kept as DIR.prev
cmd_decoy() {
  case "$DECOY_SUB" in
    regenerate) ;;
    *) die "usage: hstun-ctl [--name NAME] decoy regenerate [--kind blog|docs|portfolio|smallbiz] [--seed TEXT] [--force]" ;;
  esac
  need_root; set_paths; need_installed
  [ "$ROLE" = exit ] || die "the decoy site belongs to an exit; ${NAME:-default} is an entry"
  local dir prev
  dir=$(toml_val "$ETC/server.toml" decoy_dir server)
  if [ -z "$dir" ]; then
    die "$ETC/server.toml has no decoy_dir: this exit serves the site hstun generates in memory (hstun 0.9 and later; older binaries show a one-page site, so 'hstun-ctl${NAME:+ --name $NAME} update' is all it needs). To serve files instead, write them with '$BIN_DIR/hstun decoy -out $WWW_DIR/hstun${NAME:+-$NAME}-decoy${DOMAIN:+ -domain $DOMAIN}', set decoy_dir in $ETC/server.toml yourself and restart; hstun-ctl does not edit that file here."
  fi
  # never: system directories, whatever --force says
  dir=${dir%/}
  case "$dir" in
    "" | / | /etc | /etc/* | /usr | /usr/* | /bin | /bin/* | /sbin | /sbin/* | /lib | /lib/* | /lib64 | /lib64/* | /boot | /boot/* | /proc | /proc/* | /sys | /sys/* | /dev | /dev/* | \
      /root | /root/* | /home | /var | /var/lib | /var/lib/* | /var/log | /var/log/* | /opt | /srv | /run | /run/* | /tmp | "$WWW_DIR" | "$ETC_BASE" | "$ETC_BASE"/*)
      die "decoy_dir $dir is not a directory hstun-ctl will replace" ;;
  esac
  # only the sites hstun-ctl made (under $WWW_DIR/hstun-*, with the marker hstun decoy writes) unless --force
  local ours=0 force=""
  case "$dir" in "$WWW_DIR"/hstun-* | "$WWW_DIR"/hstun) ours=1 ;; esac
  case "$dir" in /var/www/html | /srv/www | /srv/http | /var/www/*/htdocs | /var/www/*/public_html) ours=0 ;; esac
  if [ ! -d "$dir" ]; then
    [ -n "$ADOPTED" ] && die "decoy_dir $dir does not exist; for an adopted exit hstun-ctl only regenerates into an existing directory"
    [ "$ours" = 1 ] || [ "$FORCE" = 1 ] || die "decoy_dir $dir is outside $WWW_DIR/hstun-*; hstun-ctl creates sites only there (--force to create it anyway)"
    install -d -m 0755 "$dir"
  fi
  decoy_find_bin fetch || die "no hstun with the decoy generator found"
  local marked=0 empty=0
  [ -f "$dir/.hstun-decoy" ] && [ ! -L "$dir/.hstun-decoy" ] && marked=1
  [ -z "$(ls -A "$dir" 2>/dev/null)" ] && empty=1
  if [ "$marked" = 0 ] && [ "$empty" = 0 ] && [ "$ours" = 1 ] && [ -z "$ADOPTED" ] && [ "$dir" = "$WWW_DIR/hstun${NAME:+-$NAME}-decoy" ]; then
    # the site this instance's install generated with hstun 0.9.0, before sites carried the marker
    "$DECOY_BIN" decoy -out "$dir" -mark || die "could not mark $dir as generated"
    marked=1
  fi
  if [ "$ours" = 0 ] || { [ "$marked" = 0 ] && [ "$empty" = 0 ]; }; then
    [ "$FORCE" = 1 ] || die "decoy_dir $dir is not a site hstun-ctl generated (outside $WWW_DIR/hstun-* or without the .hstun-decoy file); nothing was changed. To replace it anyway: hstun-ctl${NAME:+ --name $NAME} decoy regenerate --force (its content is kept in $dir.prev)"
    confirm "Replace $dir, which hstun-ctl did not make, with a generated site? Its content moves to $dir.prev (an older $dir.prev that hstun did not write is moved aside, never deleted)" n || die "nothing was changed"
    force=1
  fi
  # the host's seed by default: the same site with newer articles (a maintained site); --seed TEXT for a different one
  DECOY_FORCE=$force decoy_generate "$dir" "${DECOY_SEED:-$(decoy_host_seed)}" replace || die "could not generate the site"
  prev="$dir.prev"
  info "new ${DECOY_KIND:-generated} site in $dir$([ -d "$prev" ] && echo " (the previous one is in $prev)"); it is served at once, no restart needed"
  if [ -z "$DOMAIN" ]; then info "no domain is known for this exit, so the site has no sitemap.xml"; fi
  # a managed nginx front written before the site had a 404 page: give it the site's 404 page too
  # (or one that serves dot files: the marker would be visible)
  if [ -z "$ADOPTED" ] && [ "$MODE" = nginx ] && [ -f "$ETC/nginx.conf" ] && [ -f "$dir/404.html" ] && { ! grep -q 'error_page 404 /404.html' "$ETC/nginx.conf" || ! grep -qF 'location ~ /\. { return 404; }' "$ETC/nginx.conf"; }; then
    DECOY_TARGET=$dir
    cp -p "$ETC/nginx.conf" "$ETC/nginx.conf.prev"
    render_nginx_conf
    if [ "$TEST" != 1 ] && have nginx && ! nginx -t -c "$ETC/nginx.conf" >/dev/null 2>&1; then
      mv -f "$ETC/nginx.conf.prev" "$ETC/nginx.conf"; warn "the new nginx configuration was rejected; kept the old one (nginx shows its own 404 page)"
    else
      sysd reload "$UNIT-nginx.service" || true
      info "nginx now answers missing paths with the site's 404 page (old configuration: $ETC/nginx.conf.prev)"
    fi
  fi
}
clean_check_flags() { # --clean: nginx mode on 443 with its own domain, port 80 for the redirect
  [ "$CLEAN" = 1 ] || return 0
  [ "$MODE" = nginx ] || die "--clean needs --mode nginx (nginx answers every name and port 80 like an ordinary web server)"
  [ -n "$DOMAIN" ] || die "--clean needs --domain"
  [ "$PORT" = 443 ] || warn "--clean on port $PORT: a website lives on 443; anything else stands out (see docs/clean-exit.md)"
  if port_busy "$CLEAN_HTTP_PORT" && ! [ -f "$ETC/install.conf" ]; then die "--clean serves port $CLEAN_HTTP_PORT (redirect to https), but it is in use; free it first"; fi
}
clean_default_cert() { # the certificate for names other than DOMAIN: self-made, names nothing
  [ "$CLEAN" = 1 ] || return 0
  if [ -s "$ETC/default-cert.pem" ] && [ -s "$ETC/default-key.pem" ]; then return 0; fi
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -keyout "$ETC/default-key.pem" -out "$ETC/default-cert.pem" \
    -days 3650 -subj "/CN=localhost" 2>/dev/null
  chmod 0600 "$ETC/default-key.pem"; chmod 0644 "$ETC/default-cert.pem"
}
clean_acme_hooks() { # certbot --standalone needs port 80, which nginx holds in a clean exit: stop it around a renewal
  [ "$CLEAN" = 1 ] && [ -n "$ACME" ] && [ -d /etc/letsencrypt ] && [ "$TEST" != 1 ] || return 0
  install -d /etc/letsencrypt/renewal-hooks/pre /etc/letsencrypt/renewal-hooks/post
  printf '#!/bin/sh\n# hstun clean exit: free port 80 for certbot --standalone\nsystemctl stop %s-nginx.service\n' "$UNIT" >"/etc/letsencrypt/renewal-hooks/pre/$UNIT.sh"
  printf '#!/bin/sh\nsystemctl start %s-nginx.service\n' "$UNIT" >"/etc/letsencrypt/renewal-hooks/post/$UNIT.sh"
  chmod 0755 "/etc/letsencrypt/renewal-hooks/pre/$UNIT.sh" "/etc/letsencrypt/renewal-hooks/post/$UNIT.sh"
}
nginx_static() { # INDENT: how nginx serves the decoy files (charset and gzip as the Go server's decoy does)
  local i=$1
  printf '%slocation ~ /\\. { return 404; }   # dot files (the .hstun-decoy marker) are never served, as in the Go decoy\n' "$i"
  printf '%scharset utf-8;\n%sgzip on;\n%sgzip_vary on;\n%sgzip_min_length 256;\n%sgzip_comp_level 1;\n%sgzip_types text/css text/plain text/xml image/svg+xml application/javascript application/json;\n' "$i" "$i" "$i" "$i" "$i" "$i"
}
nginx_error_page() { # INDENT: the site's own 404 page for every missing path and every refused tunnel request
  local i=$1
  if [ -f "$DECOY_TARGET/404.html" ]; then
    printf '%serror_page 404 /404.html;\n%slocation = /404.html { internal; charset utf-8; }\n' "$i" "$i"
  else
    printf '%serror_page 404 @nf;\n%slocation @nf { return 404; }\n' "$i" "$i"
  fi
}
nginx_clean_http() { if [ "$CLEAN" = 1 ]; then printf '    ssl_session_tickets on;\n'; fi; }
nginx_clean_main() { if [ "$CLEAN" = 1 ]; then printf '        add_header Strict-Transport-Security "max-age=31536000" always;\n'; fi; }
nginx_clean_servers() { # the default server (unknown or no SNI) and port 80, both the decoy
  [ "$CLEAN" = 1 ] || return 0
  local v6="" v680="" v6r="" redir="https://$DOMAIN"
  if [ "$IPV6" = 1 ]; then
    v6="        listen [::]:$PORT ssl http2 default_server;"
    v680="        listen [::]:$CLEAN_HTTP_PORT default_server;"
    v6r="        listen [::]:$CLEAN_HTTP_PORT;"
  fi
  [ "$PORT" = 443 ] || redir="$redir:$PORT"
  cat <<NGX

    # clean exit: a client that does not name $DOMAIN (a scanner that only knows the IP) gets the same decoy
    # with a self-made certificate, so the real name is never shown to it
    server {
        listen 0.0.0.0:$PORT ssl http2 default_server;
$v6
        server_name _;
        ssl_certificate     $ETC/default-cert.pem;
        ssl_certificate_key $ETC/default-key.pem;
        ssl_protocols TLSv1.2 TLSv1.3;
        limit_conn perip 64;
        root $DECOY_TARGET;
        index index.html;
$(nginx_error_page "        ")
        location / {
            try_files \$uri \$uri/ =404;
$(nginx_static "            ")
        }
    }

    # port $CLEAN_HTTP_PORT: the domain is redirected to https, anything else sees the decoy over plain http
    server {
        listen 0.0.0.0:$CLEAN_HTTP_PORT default_server;
$v680
        server_name _;
        root $DECOY_TARGET;
        index index.html;
$(nginx_error_page "        ")
        location / {
            try_files \$uri \$uri/ =404;
$(nginx_static "            ")
        }
    }
    server {
        listen 0.0.0.0:$CLEAN_HTTP_PORT;
$v6r
        server_name $DOMAIN;
        location / { return 301 $redir\$request_uri; }
    }
NGX
}
ss_listeners() { # "address port" of every listening TCP socket (HSTUN_TEST_SS: a file with ss -ltnH output, for tests)
  local out
  if [ -n "${HSTUN_TEST_SS:-}" ]; then out=$(cat "$HSTUN_TEST_SS"); else out=$(ss -ltnH 2>/dev/null || true); fi
  awk '{ la=$4; n=split(la, a, ":"); port=a[n]; addr=substr(la, 1, length(la) - length(port) - 1); gsub(/[][]/, "", addr); sub(/%.*/, "", addr); print addr, port }' <<<"$out"
}
private_addr() { # true for loopback, private, CGNAT/Tailscale and link-local addresses
  case "$1" in
    127.* | 10.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].* | 169.254.* | ::1 | fe80:* | fc* | fd*) return 0 ;;
    100.6[4-9].* | 100.[7-9][0-9].* | 100.1[01][0-9].* | 100.12[0-7].*) return 0 ;;
  esac
  return 1
}
doctor_clean_exit() { # hstun-ctl doctor --clean (always for an exit installed with --clean)
  echo "Clean exit (docs/clean-exit.md):"
  local addr port others="" seen=" " p
  if [ "${PORT:-}" = 443 ]; then chk ok "clean exit: the public port is 443"; else chk warn "clean exit: the public port is ${PORT:-unknown}, not 443" "a website lives on 443; another port is easy to single out"; fi
  while read -r addr port; do
    [ -n "$port" ] || continue
    if private_addr "$addr"; then continue; fi
    case " $port " in " ${PORT:-x} " | " 22 ") continue ;; esac
    if [ "$CLEAN" = 1 ] && [ "$MODE" = nginx ] && [ "$port" = "$CLEAN_HTTP_PORT" ]; then continue; fi
    p="$(bracket "${addr:-*}"):$port"
    case "$seen" in *" $p "*) continue ;; esac
    seen="$seen$p "; others="$others $p"
  done < <(ss_listeners)
  if [ -z "$others" ]; then chk ok "clean exit: no other public listeners (ssh on 22 aside)"
  else chk warn "clean exit: other public listeners:$others" "an address that also answers on proxy-like ports is easy to classify; move them to another host or bind them to loopback or Tailscale"; fi
  local cert=${CERT:-$ETC/cert.pem}
  if [ -r "$cert" ]; then
    if openssl verify -untrusted "$cert" "$cert" >/dev/null 2>&1; then chk ok "clean exit: the certificate is from a CA"
    else chk warn "clean exit: the certificate is not from a CA (self-signed or incomplete chain)" "use --acme (Let's Encrypt) or a CA-issued certificate for the domain"; fi
  else chk warn "clean exit: cannot read the certificate $cert" "run as root"; fi
  if [ -z "$DOMAIN" ]; then chk warn "clean exit: no domain" "a clean exit is a website under its own name"
  else
    local ips mine ip bad=""
    ips=$(getent ahostsv4 "$DOMAIN" 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ')
    mine=" ${HSTUN_TEST_ADDRS:-$(ip -4 -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | tr '\n' ' ') $(detect_addr)} "
    if [ -z "$ips" ]; then chk warn "clean exit: $DOMAIN does not resolve" "create its A record"
    else
      for ip in $ips; do [[ "$mine" == *" $ip "* ]] || bad="$bad $ip"; done
      if [ -z "$bad" ]; then chk ok "clean exit: $DOMAIN resolves to this host"; else chk warn "clean exit: $DOMAIN resolves to$bad, not to this host" "point the A record at this host (no CDN in front of a clean exit)"; fi
    fi
  fi
  if [ "$MODE" = nginx ] && [ -r "$ETC/nginx.conf" ]; then
    if grep -q 'default_server' "$ETC/nginx.conf" && grep -q 'ssl_session_tickets on' "$ETC/nginx.conf"; then chk ok "clean exit: nginx answers unknown names with the decoy (own certificate), session tickets on"
    else chk warn "clean exit: nginx is not set up as a clean exit" "install.sh exit --reconfigure --mode nginx --port 443 --domain D --clean"; fi
  fi
}

# ---------- roles ----------
prepare_dirs() {
  install -d -m 0750 "$ETC"
  own "root:$SVC_USER" "$ETC"
}
make_secret() {
  if [ -s "$ETC/secret" ]; then info "keeping the existing secret"; return 0; fi
  "$BIN_DIR/hstun" keygen -out "$ETC/secret" >/dev/null
  own "$SVC_USER:$SVC_USER" "$ETC/secret"; chmod 0600 "$ETC/secret"
}
detect_addr() {
  local a
  a=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -1)
  [ -n "$a" ] || a=$(ip -6 route get 2606:4700:4700::1111 2>/dev/null | sed -n 's/.* src \([0-9a-f:]*\).*/\1/p' | head -1)
  echo "${a:-YOUR.SERVER.IP}"
}
# the host part of host:port with brackets for an IPv6 literal
bracket() { case "$1" in \[*) echo "$1" ;; *:*) echo "[$1]" ;; *) echo "$1" ;; esac; }
unbracket() { local h=$1; h=${h#[}; echo "${h%]}"; }
# true when this host can serve IPv6 on a dual-stack socket: IPv6 enabled, a global address, bindv6only=0
ipv6_ok() {
  [ -d /proc/sys/net/ipv6 ] || return 1
  [ "$(cat /proc/sys/net/ipv6/conf/all/disable_ipv6 2>/dev/null || echo 1)" = 0 ] || return 1
  [ "$(cat /proc/sys/net/ipv6/bindv6only 2>/dev/null || echo 0)" = 0 ] || return 1
  ip -6 addr show scope global 2>/dev/null | grep -q 'inet6 '
}
want_ipv6() { # sets IPV6 to 1 or 0 once (flag, saved value, or detection)
  [ -n "$IPV6" ] && return 0
  if [ "$TEST" = 1 ]; then IPV6=0; elif ipv6_ok; then IPV6=1; else IPV6=0; fi
}
make_join() { # [secret]: prints the join string (everything the entry needs, secret only when asked) or, with "secret", the pair code
  local host=${DOMAIN:-${PUBLIC_ADDR:-$(detect_addr)}} srv port=$PORT tls=system spki="" car=${CARRIER:-ws}
  [ "$MODE" = cloudflared ] && { port=443; car=chunk; }
  srv="$(bracket "$host"):$port"
  local forced_tls=""
  if [ -n "${PATH_SRV:-}" ]; then srv=$PATH_SRV; car=${PATH_CAR:-$car}; forced_tls=${PATH_TLS:-}; fi # share paths: one line per public path and carrier
  if [ "$forced_tls" = system ]; then :
  elif [ "$forced_tls" = spki ]; then tls=spki; spki=$(spki_of "$ETC/cert.pem")
  elif [ "$MODE" = direct ] && [ -z "$DOMAIN" ] || { [ "$MODE" = direct ] && [ -n "$SELF_SIGNED" ]; }; then tls=spki; spki=$(spki_of "$ETC/cert.pem"); fi
  local text kind=join
  text=$(printf 'server=%s\ncarrier=%s\nws_path=%s\nhttp_path=%s\ntls=%s\nspki=%s\n' "$srv" "$car" "$WS_PATH" "$HTTP_PATH" "$tls" "$spki")
  if [ "${1:-}" = secret ]; then
    local sf=${SECRET_OVERRIDE:-$ETC/secret} sv=${USER_SECRET_HEX:-}
    if [ -z "$sv" ]; then [ -r "$sf" ] || die "cannot read $sf (run as root)"; sv=$(tr -d '\n' <"$sf"); fi
    text=$(printf '%s\nsecret=%s\n' "$text" "$sv"); kind=pair
    if [ -n "${USER_TOKEN_OUT:-}" ]; then text=$(printf '%s\nuser=%s\n' "$text" "$USER_TOKEN_OUT"); fi
    if [ -n "${USER_HELLO_KEY_OUT:-}" ]; then text=$(printf '%s\nhello_key=%s\n' "$text" "$USER_HELLO_KEY_OUT"); fi
    if [ -n "${USER_CONNECT_OUT:-}" ]; then text=$(printf '%s\nconnect=%s\n' "$text" "$USER_CONNECT_OUT"); fi
    if [ -n "${USER_ECH_OUT:-}" ]; then text=$(printf '%s\nech=%s\n' "$text" "$USER_ECH_OUT"); fi
  fi
  printf 'hstun-%s:%s' "$kind" "$(printf '%s\n' "$text" | base64 -w0)"
}
start_unit() { # unit
  sysd daemon-reload
  sysd enable --now "$1" >/dev/null 2>&1 || sysd restart "$1"
  sysd restart "$1"
}

install_exit() {
  need_root
  set_paths; watch_was "$ETC"; existing_prompt || return 0; load_conf; guard_existing exit; begin_fresh
  ROLE="exit"
  if [ -z "$MODE" ]; then
    if [ "$YES" != 1 ] && [ -n "$TTY" ]; then
      echo "How should the exit be reached?"
      echo "  1) nginx   public TLS port with your domain and a real certificate, nginx answers like a website (recommended)"
      echo "  2) direct  hstun itself listens publicly (self-signed certificate pinned by the entry, or your own certificate)"
      echo "  3) cloudflared  hstun listens on loopback behind a local Cloudflare Tunnel"
      local c=""; ask c "Choose 1, 2 or 3" 1
      case "$c" in 1) MODE=nginx ;; 2) MODE=direct ;; 3) MODE=cloudflared ;; *) die "choose 1, 2 or 3" ;; esac
    else MODE=nginx; fi
  fi
  case "$MODE" in nginx | direct | cloudflared) ;; *) die "--mode must be nginx, direct or cloudflared" ;; esac
  ask FORWARD_TARGET "Where should tunnelled traffic go on this host? Your proxy's address, for example a VLESS inbound on 127.0.0.1:19990" ""
  case "$FORWARD_TARGET" in *:*) ;; *) die "--forward-target must look like 127.0.0.1:19990" ;; esac
  ADMIN_PORT=${ADMIN_PORT:-$(free_port 9109)}

  case "$MODE" in
    nginx)
      ask DOMAIN "Domain that points at this host (for the certificate)" ""
      if [ "$CLEAN" = 1 ]; then PORT=${PORT:-443}; fi
      ask PORT "Public TLS port" "$(port_busy 443 && echo 2083 || echo 443)"
      BACKEND_PORT=${BACKEND_PORT:-$(free_port 24083)}
      ensure_cmds nginx openssl ;;
    direct)
      ask PORT "Public TLS port" "$(port_busy 443 && echo 2083 || echo 443)"
      ask DOMAIN "Domain that points at this host (empty = self-signed certificate, pinned by the entry)" "" opt
      if [ -z "$ALLOW_FROM" ] && [ "$YES" != 1 ] && [ -n "$TTY" ] && ! confirm "Only accept connections from specific IP addresses?" n; then :
      else ask ALLOW_FROM "Allowed addresses as CIDRs, comma separated (empty = anyone)" "" opt; fi
      ensure_cmds openssl ;;
    cloudflared)
      ask BACKEND_PORT "Loopback port for the cloudflared ingress" "$(free_port 18444)"
      ask DOMAIN "Cloudflare hostname that will reach this exit (for the printed snippet)" "" opt
      PORT=${PORT:-$BACKEND_PORT}
      ensure_cmds openssl ;;
  esac
  [ "$MODE" != cloudflared ] && port_busy "$PORT" && ! [ -f "$ETC/install.conf" ] && die "port $PORT is already in use; pick another with --port"
  clean_check_flags

  fetch_release; install_files; ensure_user_account
  prepare_dirs
  WS_PATH=${WS_PATH:-$(rand_path)}; HTTP_PATH=${HTTP_PATH:-$(rand_path)}
  make_secret
  clean_default_cert
  ADMIN_PORT=${ADMIN_PORT:-9109}

  case "$MODE" in
    nginx)
      if [ -z "$CERT" ] || [ -z "$KEY" ]; then
        if [ -n "$ACME" ] || { [ "$YES" != 1 ] && [ -n "$TTY" ] && confirm "Get a Let's Encrypt certificate for $DOMAIN now (certbot, needs port 80 free)?" y; }; then cert_acme
        else die "give --cert and --key (existing certificate files) or use --acme"; fi
      fi
      [ -r "$CERT" ] && [ -r "$KEY" ] || die "certificate files not readable: $CERT / $KEY" ;;
    direct)
      if [ -n "$CERT" ] && [ -n "$KEY" ]; then cp "$CERT" "$ETC/cert.pem"; cp "$KEY" "$ETC/key.pem"
      elif [ -n "$DOMAIN" ] && [ -n "$ACME" ]; then cert_acme; cp "$CERT" "$ETC/cert.pem"; cp "$KEY" "$ETC/key.pem"
      elif [ -s "$ETC/cert.pem" ] && [ -s "$ETC/key.pem" ] && [ -n "$SELF_SIGNED" ] && [ "$NEW_CERT" != 1 ]; then
        info "keeping the existing certificate (entries that pinned it keep working)"
      else SELF_SIGNED=1; cert_selfsigned "$ETC"; fi
      own "$SVC_USER:$SVC_USER" "$ETC/cert.pem" "$ETC/key.pem"; chmod 0600 "$ETC/key.pem" ;;
  esac

  want_ipv6
  install_decoy
  render_server_toml
  own "root:$SVC_USER" "$ETC/server.toml"; chmod 0640 "$ETC/server.toml"
  check_conf "$ETC/server.toml" server
  render_units; fail_at units
  if [ "$MODE" = nginx ]; then
    render_nginx_conf; own "root:root" "$ETC/nginx.conf"; chmod 0644 "$ETC/nginx.conf"
    render_nginx_units
  fi
  if [ "$MODE" = direct ] && [ -n "$DOMAIN" ] && [ -n "$ACME" ] && [ -d /etc/letsencrypt ] && ! [ "$TEST" = 1 ]; then
    install -d /etc/letsencrypt/renewal-hooks/deploy
    cat >"/etc/letsencrypt/renewal-hooks/deploy/$UNIT.sh" <<EOF
#!/bin/sh
# copy the renewed certificate for hstun and restart it (hstun reads the certificate at start)
cp /etc/letsencrypt/live/$DOMAIN/fullchain.pem $ETC/cert.pem && cp /etc/letsencrypt/live/$DOMAIN/privkey.pem $ETC/key.pem
chown $SVC_USER:$SVC_USER $ETC/cert.pem $ETC/key.pem && chmod 0600 $ETC/key.pem
systemctl restart $UNIT-server.service
EOF
    chmod 0755 "/etc/letsencrypt/renewal-hooks/deploy/$UNIT.sh"
  fi
  clean_acme_hooks

  fw_clear_allows
  case "$MODE" in
    nginx) fw_allow "$PORT"; fw_connlimit "$PORT"; if [ "$CLEAN" = 1 ]; then fw_allow "$CLEAN_HTTP_PORT"; fi ;;
    direct)
      if [ -n "$ALLOW_FROM" ]; then
        # only the allowed sources reach the port (hstun's own allow_from check stays as the second layer)
        local c
        for c in ${ALLOW_FROM//,/ }; do fw_allow "$PORT" "$c"; done
      else
        fw_allow "$PORT"; fw_connlimit "$PORT"
      fi ;;
  esac
  save_conf
  start_unit "$UNIT-server.service"
  if [ "$MODE" = nginx ]; then
    sysd daemon-reload
    sysd enable --now "$UNIT-nginx.service" >/dev/null 2>&1 || true
    sysd restart "$UNIT-nginx.service"
    sysd enable --now "$UNIT-nginx-reload.path" "$UNIT-nginx-reload.timer" >/dev/null 2>&1 || true
    if have_systemd; then
      sleep 2
      port_busy "$PORT" || warn "nothing is listening on $PORT yet: check 'systemctl status $UNIT-nginx' and 'journalctl -u $UNIT-nginx'"
    fi
  fi
  save_conf
  print_exit_summary
  watch_after_install "$W_NEW" "$W_OTHERS"
}
print_exit_summary() {
  local pair; pair=$(make_join secret)
  echo
  info "${B}exit installed${N} (mode $MODE${NAME:+, instance $NAME})"
  echo "  config   $ETC/server.toml    secret $ETC/secret    forward x1 -> $FORWARD_TARGET"
  local ft=$FORWARD_TARGET
  tcp_ok "$(unbracket "${ft%:*}")" "${ft##*:}" 2 || warn "nothing accepts connections on $ft yet: the tunnel will come up, but traffic needs your proxy (for example a VLESS inbound) listening there"
  echo "  manage   hstun-ctl${NAME:+ --name $NAME} status | logs | restart | update | show-join | uninstall"
  if [ "$MODE" = cloudflared ]; then
    echo
    echo "  Point your cloudflared ingress at hstun (plain HTTP on loopback), then restart cloudflared:"
    echo "    - hostname: ${DOMAIN:-tunnel.example.org}"
    echo "      service: http://127.0.0.1:$BACKEND_PORT"
    echo "  Clients on a path that cuts long connections should use --carrier chunk."
  fi
  echo
  echo "  On the entry host run this one command (the code contains the secret: send it only over a private channel):"
  echo
  echo "    hstun-ctl entry --join '$pair'"
  echo
  echo "  If hstun-ctl is not installed there yet, use the installer of this exact version (same release on both hosts):"
  echo "    bash <(curl -Ls https://raw.githubusercontent.com/$REPO/v$INSTALLER_VERSION/install.sh) entry --join '...'"
  echo "  Print it again any time:  hstun-ctl${NAME:+ --name $NAME} show-join      (without the secret: show-join --no-secret)"
  echo "  Next: make sure your proxy (for example a VLESS inbound) is listening on $FORWARD_TARGET."
  if [ "$MODE" = direct ] && [ -n "$SELF_SIGNED" ] && [ -z "$DOMAIN" ]; then
    echo "  Tip: an IP address with a self-signed certificate is the easiest setup to recognise. With a domain, nginx mode looks like an ordinary website."
  fi
}
ensure_user_account() {
  [ "$TEST" = 1 ] && return 0
  id "$SVC_USER" >/dev/null 2>&1 && return 0
  local uid=61999 sh; sh=$(command -v nologin || echo /usr/sbin/nologin)
  while getent passwd "$uid" >/dev/null || getent group "$uid" >/dev/null; do uid=$((uid - 1)); done
  # a uid above SYS_UID_MAX makes useradd warn; raise the limit for this call only
  useradd -K SYS_UID_MAX=65000 --system --uid "$uid" --user-group --no-create-home --shell "$sh" "$SVC_USER" 2>/dev/null \
    || useradd --system --uid "$uid" --user-group --no-create-home --shell "$sh" "$SVC_USER"
  info "created the service account $SVC_USER (uid $uid)"
}

parse_join() {
  local raw=${JOIN#hstun-join:} text k v
  raw=${raw#hstun-pair:}
  text=$(printf '%s' "$raw" | base64 -d 2>/dev/null) || die "the join string is not valid base64"
  while IFS='=' read -r k v; do
    case "$k" in
      server) [ -n "$SERVER" ] || SERVER=$v ;;
      carrier) [ -n "$CARRIER" ] || CARRIER=$v ;;
      connect) [ -n "$CONNECT" ] || CONNECT=$v ;;
      ws_path) [ -n "$WS_PATH" ] || WS_PATH=$v ;;
      http_path) [ -n "$HTTP_PATH" ] || HTTP_PATH=$v ;;
      tls) [ -n "$TLS_VERIFY" ] || TLS_VERIFY=$v ;;
      spki) [ -n "$SPKI" ] || SPKI=$v ;;
      secret) JOIN_SECRET=$v ;;
      user) USER_TOKEN=$v ;;
      hello_key) HELLO_KEY=$v ;;
    esac
  done <<<"$text"
}
install_entry() {
  need_root
  set_paths
  if [ -n "$SUBSCRIPTION" ] || conf_has_subscription; then install_entry_sub; return; fi
  set_paths; watch_was "$ETC"; existing_prompt || return 0; load_conf; guard_existing entry; begin_fresh
  ROLE=entry
  [ -n "$JOIN" ] && parse_join
  ask SERVER "Exit address (host:port)" ""
  ask CARRIER "Carrier (ws, http, chunk or auto; chunk is for paths that cut long connections, auto fails over by itself)" ws
  case "$CARRIER" in ws | http | chunk | auto) ;; *) die "--carrier must be ws, http, chunk or auto" ;; esac
  ask WS_PATH "WebSocket path (from the join string)" ""
  ask HTTP_PATH "HTTP path (from the join string)" ""
  ask TLS_VERIFY "Certificate check (system = CA certificate, spki = pinned self-signed)" system
  [ "$TLS_VERIFY" = spki ] && ask SPKI "SPKI sha256 of the exit certificate (hex)" ""
  case "$TLS_VERIFY" in system | spki) ;; *) die "--tls-verify must be system or spki" ;; esac
  local adv=0 who=""
  if [ "$CUSTOMIZE" = 1 ]; then adv=1
  elif [ "$YES" != 1 ] && [ -n "$TTY" ] && [ -z "$CONNECT$SNI$FORWARD_LISTEN$FORWARD_NAME" ] \
    && confirm "Change advanced options (dial address, TLS name, forward name, listen address)?" n; then adv=1; fi
  if [ "$adv" = 1 ]; then
    ask CONNECT "Dial this ip:port instead of resolving the name; several, comma-separated, are scored and failed over (empty = resolve)" "" opt
    ask SNI "TLS server name (empty = the host of the exit address)" "" opt
    ask FORWARD_LISTEN "Listen address for your proxy clients (host:port)" "0.0.0.0:20151"
    ask FORWARD_NAME "Forward name (must match the exit; default x1)" x1
  else
    FORWARD_NAME=${FORWARD_NAME:-x1}
    if [ -z "$FORWARD_LISTEN" ]; then
      if [ "$YES" != 1 ] && [ -n "$TTY" ]; then
        local dp=${DEF_FORWARD_LISTEN##*:}; dp=${dp:-$(free_port 20151)}
        echo "Who will connect to the tunnel on this host?"
        echo "  1) anyone: users connect to this host's public port $dp (the installer opens it in ufw)"
        echo "  2) only programs on this host (127.0.0.1)"
        ask who "Choose" 1
        case "$who" in 1) FORWARD_LISTEN="0.0.0.0:$dp" ;; 2) FORWARD_LISTEN="127.0.0.1:$dp" ;; *) die "choose 1 or 2" ;; esac
      else FORWARD_LISTEN="127.0.0.1:20151"; fi
    fi
  fi
  if [ "$CARRIER" = chunk ]; then CONNS=${CONNS:-1}; ask CHUNK_PARALLEL "Parallel requests for the chunk carrier" 8; else CONNS=${CONNS:-2}; fi
  ADMIN_PORT=${ADMIN_PORT:-$(free_port 9110)}
  case "$FORWARD_LISTEN" in *:*) ;; *) die "--forward-listen must look like 127.0.0.1:20151" ;; esac
  local lp=${FORWARD_LISTEN##*:}
  if ! [ -f "$ETC/install.conf" ] && port_busy "$lp"; then die "port $lp is already in use; pick another with --forward-listen"; fi

  fetch_release; install_files; ensure_user_account
  prepare_dirs
  if [ ! -s "$ETC/secret" ] || [ -n "$SECRET_FILE$SECRET_FROM$JOIN_SECRET" ]; then
    if [ -n "$SECRET_FILE" ]; then install -m 0600 "$SECRET_FILE" "$ETC/secret"
    elif [ -n "$JOIN_SECRET" ]; then
      ( umask 077; printf '%s\n' "$JOIN_SECRET" >"$ETC/secret" )
    elif [ -n "$SECRET_FROM" ]; then
      ensure_cmds ssh:openssh-client
      info "fetching the secret from $SECRET_FROM over ssh (it is not printed)"
      local target=${SECRET_FROM%%:*} sport=""; case "$SECRET_FROM" in *:*) sport=${SECRET_FROM##*:} ;; esac
      ( umask 077; ssh ${sport:+-p "$sport"} "$target" "cat ${REMOTE_SECRET:-/etc/hstun/secret} 2>/dev/null || sudo -n cat ${REMOTE_SECRET:-/etc/hstun/secret}" >"$ETC/secret" ) || die "could not fetch the secret from $SECRET_FROM"
    else
      local s=""; ask_secret s "This join string has no secret. Paste the secret (hstun-ctl show-secret on the exit; input is hidden)"
      [ -n "$s" ] || die "empty secret"
      ( umask 077; printf '%s\n' "$s" >"$ETC/secret" )
    fi
    own "$SVC_USER:$SVC_USER" "$ETC/secret"; chmod 0600 "$ETC/secret"
  else info "keeping the existing secret"; fi
  [ -s "$ETC/secret" ] || die "the secret file is empty"

  render_client_toml
  own "root:$SVC_USER" "$ETC/client.toml"; chmod 0640 "$ETC/client.toml"
  check_conf "$ETC/client.toml" client
  render_units; fail_at units
  case "$FORWARD_LISTEN" in 0.0.0.0:* | \[::\]:* | :*) fw_allow "$lp" ;; esac
  save_conf
  start_unit "$UNIT-client.service"
  save_conf
  info "${B}entry installed${N}${NAME:+ (instance $NAME)}: $FORWARD_LISTEN -> $SERVER, carrier $CARRIER$(case "$CARRIER" in ws) echo " (WebSocket)" ;; auto) echo " (ws, then http, then chunk)" ;; esac), forward $FORWARD_NAME"
  case "${SERVER%:*}" in *[!0-9.]* | "") ;; *) [ "$TLS_VERIFY" = spki ] && echo "  note     the exit is an IP address, so no TLS server name is sent. That is normal with a pinned certificate." ;; esac
  if have_systemd || [ "$TEST" = 1 ]; then
    local n=0
    for _ in $(seq 1 30); do
      n=$(curl -s -m 2 "http://127.0.0.1:$ADMIN_PORT/stats" 2>/dev/null | grep -o '"id":' | wc -l || true)
      [ "${n:-0}" -ge 1 ] && break
      sleep 1
    done
    if [ "${n:-0}" -ge 1 ]; then info "tunnel is up ($n session(s))"; else warn "no session yet; check: hstun-ctl${NAME:+ --name $NAME} logs"; fi
  fi
  echo "  manage   hstun-ctl${NAME:+ --name $NAME} status | logs | restart | update | uninstall"
  watch_after_install "$W_NEW" "$W_OTHERS"
}

# ---------- entry from a subscription (the agent: docs/agent.md) ----------
conf_has_subscription() { # an installed entry that uses a subscription (hstun-ctl edit goes through install_entry)
  local v; v=$(sed -n 's/^SUBSCRIPTION=//p' "$ETC/install.conf" 2>/dev/null | head -1)
  [ -n "$v" ] && [ "$v" != "''" ]
}
sub_state_dir() { echo "${HSTUN_STATE_BASE:-/var/lib}/hstun${NAME:+-$NAME}"; }
render_client_sub_toml() { # the agent's client.toml: the subscription URL is a secret, so the file is root:svc 0640 like the other client configs
  local fp="" socks="" drain="" fw="" spec l n
  [ -n "$TLS_FINGERPRINT" ] && fp="tls_fingerprint = \"$TLS_FINGERPRINT\""
  [ -n "$TLS_FRAGMENT" ] && fp="${fp}
tls_fragment = \"$TLS_FRAGMENT\""
  [ -n "$PADDING" ] && fp="${fp}
padding = \"$PADDING\""
  [ -n "$MIN_PROTOCOL" ] && fp="${fp}
min_protocol = $MIN_PROTOCOL"
  [ -n "$SESSION_AGE" ] && fp="${fp}
session_age = \"$SESSION_AGE\""
  [ -n "$CONNS" ] && fp="${fp}
conns = $CONNS"
  [ -n "$DRAIN_TIMEOUT" ] && drain="drain_timeout = \"$DRAIN_TIMEOUT\""
  [ -n "$SOCKS_LISTEN" ] && socks="
[socks]
enabled = true
listen  = \"$SOCKS_LISTEN\""
  for spec in $FORWARD_SPEC; do
    l=${spec%%=*}; n=${spec#*=}
    fw="${fw}
[[forward]]
name   = \"$n\"
listen = \"$l\"
"
  done
  cat >"$ETC/client.toml" <<EOF
# hstun entry with a subscription (the agent), generated by install.sh. Edit and run: systemctl restart $UNIT-client
# The exit's address, carrier and key come from the subscription; docs/agent.md lists the keys it may take
# (path = "NAME" pins a path, speed_top, speed_bytes, edge_check, report = false, group).
[client]
role         = "entry"
subscription = "$SUBSCRIPTION"
name         = "$(hostname -s 2>/dev/null || echo entry)${NAME:+-$NAME}"
state_dir    = "$(sub_state_dir)"
$fp
ping         = "25s"
idle_timeout = "10m"
max_streams_per_session = 256
forward_max_conns_per_ip = 64
admin_listen = "127.0.0.1:$ADMIN_PORT"
$drain
$fw$socks
EOF
}
install_entry_sub() {
  set_paths; watch_was "$ETC"; existing_prompt || return 0; load_conf; guard_existing entry; begin_fresh
  ROLE=entry
  case "$SUBSCRIPTION" in http://?* | https://?*) ;; *) die "--subscription must be an http or https URL" ;; esac
  case "$SUBSCRIPTION" in *[[:space:]\"\\]*) die "--subscription must not contain spaces, quotes or backslashes" ;; esac
  [ -n "$FORWARD_SPEC" ] || FORWARD_SPEC="${FORWARD_LISTEN:-127.0.0.1:20151}=${FORWARD_NAME:-x1}"
  local spec l n first=1 lp
  for spec in $FORWARD_SPEC; do
    case "$spec" in *=*) ;; *) die "--forward must look like 127.0.0.1:20151=NAME (the name the exit's [[forward]] has)" ;; esac
    l=${spec%%=*}; n=${spec#*=}
    case "$l" in *:*) ;; *) die "--forward $spec: the listen address must look like 127.0.0.1:20151" ;; esac
    case "$n" in "" | *[!A-Za-z0-9_-]*) die "--forward $spec: the name must be letters, digits, - or _" ;; esac
    lp=${l##*:}
    case "$lp" in "" | *[!0-9]*) die "--forward $spec: the port must be a number" ;; esac
    if [ "$first" = 1 ]; then FORWARD_LISTEN=$l; FORWARD_NAME=$n; first=0; fi
    if ! [ -f "$ETC/install.conf" ] && port_busy "$lp"; then die "port $lp is already in use; pick another with --forward"; fi
  done
  CARRIER=${CARRIER:-sub}; SERVER=${SERVER:-subscription}
  ADMIN_PORT=${ADMIN_PORT:-$(free_port 9110)}
  fetch_release; install_files; ensure_user_account
  prepare_dirs
  local sd; sd=$(sub_state_dir)
  install -d -m 0700 "$sd"; own "$SVC_USER:$SVC_USER" "$sd"
  render_client_sub_toml
  own "root:$SVC_USER" "$ETC/client.toml"; chmod 0640 "$ETC/client.toml"
  check_conf "$ETC/client.toml" client
  render_units; fail_at units
  for spec in $FORWARD_SPEC; do
    l=${spec%%=*}
    case "$l" in 0.0.0.0:* | \[::\]:* | :*) fw_allow "${l##*:}" ;; esac
  done
  save_conf
  start_unit "$UNIT-client.service"
  save_conf
  info "${B}entry installed${N}${NAME:+ (instance $NAME)}: the agent reads the subscription, forwards: $FORWARD_SPEC"
  if have_systemd || [ "$TEST" = 1 ]; then
    local k=0
    for _ in $(seq 1 45); do
      k=$(curl -s -m 2 "http://127.0.0.1:$ADMIN_PORT/stats" 2>/dev/null | grep -o '"id":' | wc -l || true)
      [ "${k:-0}" -ge 1 ] && break
      sleep 1
    done
    if [ "${k:-0}" -ge 1 ]; then info "tunnel is up"; else warn "no session yet; check: hstun-ctl${NAME:+ --name $NAME} sub show   and   hstun-ctl${NAME:+ --name $NAME} logs"; fi
  fi
  echo "  manage   hstun-ctl${NAME:+ --name $NAME} sub show | sub paths | sub edges | sub refresh | status | logs | restart | update | uninstall"
  watch_after_install "$W_NEW" "$W_OTHERS"
}
cmd_sub() { # show | refresh | paths | edges | scan: ask the running agent (nothing printed holds a secret)
  set_paths; need_installed
  [ "$ROLE" = entry ] && [ -n "$SUBSCRIPTION" ] || die "instance ${NAME:-default} does not use a subscription (install it with: hstun-ctl entry --subscription URL)"
  case "$SUB_ACT" in show | refresh | paths | edges | scan) ;; *) die "usage: hstun-ctl [--name N] sub show|refresh|paths|edges|scan" ;; esac
  "$(inst_bin)" sub -config "$ETC/client.toml" "$SUB_ACT"
}

# ---------- management ----------
units_of_instance() {
  local u
  if [ -n "$ADOPTED" ]; then for u in $ADOPT_UNITS; do echo "$u"; done; return 0; fi
  for u in server client nginx nginx-reload nginx-reload.path nginx-reload.timer; do
    [ -f "$SYSTEMD_DIR/$UNIT-$u.service" ] && echo "$UNIT-$u.service"
    [ -f "$SYSTEMD_DIR/$UNIT-$u" ] && echo "$UNIT-$u"
  done
}
daemon_units() { # the unit that runs the hstun process
  local u
  if [ -n "$ADOPTED" ]; then echo "${ADOPT_UNITS%% *}"; return 0; fi
  for u in $(units_of_instance); do case "$u" in *-server.service | *-client.service) echo "$u" ;; esac; done
}
service_units() { # hstun process plus the nginx in front of it
  daemon_units
  local u
  for u in $(units_of_instance); do
    if [ -n "$ADOPTED" ]; then
      case "$u" in "${ADOPT_UNITS%% *}" | *reload* | *.path | *.timer) ;; *) echo "$u" ;; esac
    else
      case "$u" in *-nginx.service) echo "$u" ;; esac
    fi
  done
}
cmd_status() {
  set_paths; need_installed
  echo "instance   ${NAME:-default}   role $ROLE${MODE:+   mode $MODE}   config $ETC${ADOPTED:+   (adopted)}"
  echo "binary     $("$(inst_bin)" version 2>/dev/null || echo missing)   $(inst_bin)"
  local wl; wl=$(watch_line)
  case "$wl" in DOWN*) printf '%s\n' "${R}${B}watch      $wl${N}" ;; off) echo "watch      off (hstun-ctl watch --enable)" ;; *) echo "watch      $wl" ;; esac
  if [ "$ROLE" = entry ]; then echo "carrier    ${CARRIER:-ws}   server ${SERVER:-?}   listens ${FORWARD_LISTEN:-?}"
  else echo "carriers   ws, http   public ${PORT:-?}${DOMAIN:+   domain $DOMAIN}   forwards to ${FORWARD_TARGET:-?}"
    echo "udp level  $(udp_level "$ETC/server.toml")"; fi
  local u
  for u in $(units_of_instance); do printf '%-40s %s\n' "$u" "$(systemctl is-active "$u" 2>/dev/null || true)"; done
  if [ -n "$ADMIN_PORT" ]; then
    local st; st=$(curl -s -m 3 "http://127.0.0.1:$ADMIN_PORT/stats" 2>/dev/null || true)
    if [ -n "$st" ]; then
      if have jq; then
        jq -c '{sessions: (.sessions|length), streams_opened, stream_errors, handshake_ok, handshake_fail}' <<<"$st"
        # chunk carrier: the sizes in use next to the configured ones (they shrink on a path that cuts by size and grow back)
        jq -r 'select(.chunk != null and (.carrier == "chunk" or .carrier_mode == "chunk")) | .chunk |
          "chunk      up \(.up)/\(.configured_up)   down \(.down)/\(.configured_down) bytes (in use/configured)   shrinks \(.shrinks)  grows \(.grows)  resets \(.resets)"' <<<"$st"
        jq -r 'select(.edge != null) | "edge       \(.edge) (score \(.edge_score_ms) ms, \(.edge_switches) switches)   " + ([.edges[] | "\(.addr) \(.score_ms)ms \(.fail)fail"] | join(", "))' <<<"$st"
        jq -r 'select(.last_session_end != null) | .last_session_end | "last end   \(.reason)\(if .cause then " (" + .cause + (if .shrunk then ", shrunk" else "" end) + ")" else "" end) on \(.carrier), \(.at)"' <<<"$st"
        jq -r 'select((.session_ends // {}) | length > 0) | "ends       " + ([.session_ends | to_entries[] | "\(.key) \(.value)"] | join(", "))' <<<"$st"
        # UDP: per key on an exit (summed here), one set on an entry (with the realtime session for calls)
        jq -r 'select(.udp != null) | .udp | if type == "array" then
            "udp        associations \(map(.associations)|add // 0) (active \(map(.active)|add // 0))   datagrams out \(map(.datagrams_in)|add // 0) in \(map(.datagrams_out)|add // 0)   drops \(map(.drops)|add // 0)   denied \(map(.denied)|add // 0)   refused \(map(.refused)|add // 0)"
          else
            "udp        associations \(.associations // 0) (realtime \(.realtime // 0), on the realtime session \(.realtime_on_session // 0))   realtime sessions \(.realtime_sessions // 0)   datagrams out \(.datagrams_out // 0) in \(.datagrams_in // 0)   drops \(.drops // 0)   denied \(.denied // 0)"
          end' <<<"$st"
      else echo "$st"; fi
    else echo "admin      http://127.0.0.1:$ADMIN_PORT/stats not answering"; fi
  fi
}
udp_level() { # CONFIG: what the exit carries as UDP, from its [socks_exit] section
  local f=$1 en u
  en=$(awk '/^\[/{s=($0=="[socks_exit]")} s && /^enabled *=/{print $3; exit}' "$f" 2>/dev/null)
  u=$(awk '/^\[/{s=($0=="[socks_exit]")} s && /^udp *=/{gsub(/"/,"",$3); print $3; exit}' "$f" 2>/dev/null)
  if [ "$en" != true ]; then echo "off (the SOCKS exit is off)"; return; fi
  case "${u:-dns}" in
    on) echo "on (DNS, calls, games; hstun-ctl edit --udp dns|off to change)" ;;
    dns) echo "dns (port 53 only; hstun-ctl edit --udp on allows calls)" ;;
    *) echo "${u}" ;;
  esac
}
cmd_logs() {
  set_paths; need_installed
  local args=(-n 100 --no-pager); [ "$FOLLOW" = 1 ] && args=(-n 50 -f)
  local u us=()
  for u in $(service_units); do us+=(-u "$u"); done
  journalctl "${us[@]}" "${args[@]}"
}
cmd_restart() {
  need_root; set_paths; need_installed
  local u
  for u in $(service_units); do sysd restart "$u"; info "restarted $u"; done
}
# the new binary must accept this instance's configuration before anything is replaced
preflight_conf() {
  local m=server; [ "$ROLE" = entry ] && m=client
  "$STAGE/hstun" check -config "$ETC/$m.toml" -mode "$m" >/dev/null 2>&1 \
    || die "the new binary rejects $ETC/$m.toml (instance ${NAME:-default}); nothing was changed. Run: $STAGE/hstun check -config $ETC/$m.toml"
}
pinned_version() { cat "$ETC_BASE/hstun.pin" 2>/dev/null | head -1 || true; }
cmd_pin() { # pin VERSION | pin --clear | pin (shows)
  local v=${FILE:-}
  if [ "$FINISH" = 1 ] || [ "$v" = clear ]; then need_root; rm -f "${ETC_BASE:?}/hstun.pin"; info "unpinned: update follows the latest release again"; return 0; fi
  if [ -z "$v" ]; then
    local cur; cur=$(pinned_version)
    if [ -n "$cur" ]; then info "pinned to $cur (hstun-ctl pin --clear to follow the latest release)"; else info "not pinned: update follows the latest release"; fi
    return 0
  fi
  need_root
  v=${v#v}
  [[ "$v" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "a version looks like 0.4.0"
  install -d "$ETC_BASE"
  printf '%s\n' "$v" >"$ETC_BASE/hstun.pin"
  info "pinned to $v: hstun-ctl update installs exactly this release (an explicit --version still wins; pin --clear to follow the latest)"
}
latest_version() { # newest release without the leading v; empty when it cannot be read
  if [ -n "${HSTUN_TEST_LATEST:-}" ]; then echo "$HSTUN_TEST_LATEST"; return 0; fi # test hook
  have jq || return 0
  local json
  json=$(gh_curl -m 4 -H "Accept: application/vnd.github+json" "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null) || return 0
  jq -r '.tag_name // empty' <<<"$json" | sed 's/^v//'
}
cmd_update() {
  need_root; set_paths; need_installed
  local before; before=$("$(inst_bin)" version 2>/dev/null || true)
  if [ -z "${HSTUN_TARBALL:-}" ] && [ "${HSTUN_BUILD:-0}" != 1 ] && [ "$FORCE" != 1 ]; then
    ensure_cmds curl jq
    local want=${WANT_VERSION#v} cur=${before#hstun }
    [ -n "$want" ] || want=$(pinned_version)
    [ -n "$want" ] || want=$(latest_version)
    if [ -n "$want" ] && [ "$want" = "$cur" ]; then info "already up to date ($cur); nothing was changed (--force reinstalls it)"; return 0; fi
  fi
  [ -n "$WANT_VERSION" ] || WANT_VERSION=$(pinned_version)
  fetch_release
  local dirs=() d u
  if [ "$ALL" = 1 ]; then
    for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do [ -f "$d/install.conf" ] && dirs+=("$d"); done
  else dirs=("$ETC"); fi
  for d in "${dirs[@]}"; do ( reset_conf; NAME=${d##*/hstun}; NAME=${NAME#-}; set_paths; load_conf; preflight_conf ); done
  if [ "$DRY_RUN" = 1 ]; then
    info "dry run: would install $("$STAGE/hstun" version 2>/dev/null || echo "the new release") over ${before:-the current binary} (previous kept as $(inst_bin).prev)"
    for d in "${dirs[@]}"; do
      ( reset_conf; NAME=${d##*/hstun}; NAME=${NAME#-}; set_paths; load_conf
        info "dry run: would restart instance ${NAME:-default}: $(daemon_units | tr '\n' ' ')" )
    done
    info "dry run: nothing was installed or restarted"
    return 0
  fi
  install_files
  local failed=0 rc
  for d in "${dirs[@]}"; do
    set +e
    (
      set -e
      reset_conf; NAME=${d##*/hstun}; NAME=${NAME#-}; set_paths; load_conf
      if [ -n "$ADOPT_BIN" ] && [ "$ADOPT_BIN" != "$BIN_DIR/hstun" ]; then
        if [ -x "$ADOPT_BIN" ] && ! cmp -s "$ADOPT_BIN" "$BIN_DIR/hstun"; then cp -p "$ADOPT_BIN" "$ADOPT_BIN.prev"; fi
        install -m 0755 "$BIN_DIR/hstun" "$ADOPT_BIN"
      fi
      for u in $(daemon_units); do sysd restart "$u"; done
      if ! health_ok; then
        warn "instance ${NAME:-default} did not come back healthy with the new binary: going back to the previous one"
        [ -f "$BIN_DIR/hstun.prev" ] && put_file "$BIN_DIR/hstun.prev" "$BIN_DIR/hstun"
        [ -n "$ADOPT_BIN" ] && [ -f "$ADOPT_BIN.prev" ] && put_file "$ADOPT_BIN.prev" "$ADOPT_BIN"
        for u in $(daemon_units); do sysd restart "$u"; done
        exit 1
      fi
    )
    rc=$?; set -e
    [ "$rc" = 0 ] || failed=1
  done
  [ "$failed" = 0 ] || die "the update was rolled back for at least one instance; the previous version is running again (see the warning above and: hstun-ctl logs)"
  if ! restart_aux_units; then
    [ -f "$BIN_DIR/hstun.prev" ] && put_file "$BIN_DIR/hstun.prev" "$BIN_DIR/hstun"
    restart_aux_units || true
    die "the panel or the node agent did not come back with the new binary; the previous binary is back for them (see: hstun-ctl panel logs, hstun-ctl node-agent logs)"
  fi
  [ "$ALL" = 1 ] || info "restarted this instance only; other instances keep running the old binary until restarted (hstun-ctl update --all)"
  info "updated: $before -> $("$(inst_bin)" version)   (previous binary kept as $(inst_bin).prev)"
}
cmd_show_join() {
  set_paths; need_installed
  [ "$ROLE" = exit ] || die "show-join is for an exit"
  if [ "$NO_SECRET" = 1 ]; then make_join; else warn "this code contains the secret: send it only over a private channel (--no-secret prints the version without it)"; make_join secret; fi
  echo
}
cmd_show_secret() {
  set_paths; need_installed
  [ -r "$ETC/secret" ] || die "cannot read $ETC/secret (run as root)"
  cat "$ETC/secret"
}
cmd_uninstall() {
  need_root; set_paths; need_installed
  confirm "Remove hstun instance ${NAME:-default} ($ROLE)?" n || { info "nothing removed"; return 0; }
  remove_instance_files
  watch_after_uninstall
  [ -n "$ADOPTED" ] && info "firewall rules and certificates of an adopted instance were not created by hstun-ctl and are left in place"
  if [ "$PURGE" = 1 ]; then
    [ -n "$ADOPT_BIN" ] && [ "$ADOPT_BIN" != "$BIN_DIR/hstun" ] && rm -f "$ADOPT_BIN" "$ADOPT_BIN.prev"
    rm -rf "${ETC:?}"; [ -d "$DECOY_TARGET" ] && [ -z "$DECOY_DIR" ] && rm -rf "${DECOY_TARGET:?}" "${DECOY_TARGET:?}.prev"
    info "removed $ETC (configuration, secret and certificate)"
    if [ -n "$SUBSCRIPTION" ]; then rm -rf "$(sub_state_dir)"; info "removed the agent's state (speeds, edges, the saved subscription)"; fi
    case "$ORIG_PWD/" in "$ETC"/*) warn "your shell was inside $ETC, which no longer exists. Run: cd /" ;; esac
    local left=0 d
    for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do [ -f "$d/install.conf" ] && left=$((left + 1)); done
    panel_paths
    if [ -f "$SYSTEMD_DIR/$PANEL_UNIT" ] || [ -f "$SYSTEMD_DIR/$AGENT_UNIT" ]; then left=$((left + 1)); fi # the panel and the agent run this binary too
    if [ "$left" = 0 ]; then
      rm -f "${BIN_DIR:?}/hstun" "$BIN_DIR/hstun.prev"; rm -rf "${SHARE_DIR:?}"
      info "no instances left: removed the binary and shared files; $BIN_DIR/hstun-ctl stays so you can install again (delete it with: rm $BIN_DIR/hstun-ctl)"
    fi
  else
    [ -n "$ADOPTED" ] && rm -f "${ETC:?}/install.conf"
    info "services removed; configuration and secret kept in $ETC (add --purge to delete them)"
  fi
}

# ---------- adopting hand-installed instances ----------
# toml_val FILE KEY [SECTION]: first `KEY = value` (quotes and trailing comments stripped); with SECTION only inside [SECTION] / [[SECTION]]
toml_val() {
  awk -v k="$2" -v want="${3:-}" '
    /^[ \t]*\[/ { sec=$0; gsub(/[][ \t]/, "", sec); next }
    want != "" && sec != want { next }
    { line=$0; sub(/^[ \t]+/, "", line) }
    index(line, k) == 1 { rest=substr(line, length(k) + 1)
      if (rest ~ /^[ \t]*=/) { sub(/^[ \t]*=[ \t]*/, "", rest); sub(/[ \t]*#.*$/, "", rest); gsub(/^"|"$/, "", rest); print rest; exit } }' "$1"
}
nginx_val() { awk -v k="$2" '{ for (i = 1; i < NF; i++) if ($i == k) { v=$(i + 1); sub(/;.*$/, "", v); n=split(v, a, ":"); print a[n]; exit } }' "$1"; }
# prints "unitfile|binary|server-or-client|config" for every hstun unit under SYSTEMD_DIR
adopt_candidates() {
  local f line bin sub cfg
  for f in "$SYSTEMD_DIR"/hstun*.service; do
    [ -f "$f" ] || continue
    line=$(sed -n 's/^ExecStart=//p' "$f" | head -1)
    # shellcheck disable=SC2086  # word splitting of the ExecStart line is the point
    set -- $line
    bin=${1:-}; sub=${2:-}
    case "${bin##*/}" in hstun | hstun-*) ;; *) continue ;; esac
    case "$sub" in server | client) ;; *) continue ;; esac
    cfg=""; shift 2
    while [ $# -gt 0 ]; do
      case "$1" in -config | --config) cfg=${2:-}; shift ;; -config=* | --config=*) cfg=${1#*=} ;; esac
      shift
    done
    [ -n "$cfg" ] && echo "${f##*/}|$bin|$sub|$cfg"
  done
}
# adopt_one UNITFILE BIN SUB CONFIG: runs in a subshell; writes only $ETC/install.conf, never touches units, config, binary or firewall
adopt_one() {
  local unitfile=$1 bin=$2 sub=$3 cfg=$4 dir base f nginxu="" reload="" units
  dir=${cfg%/*}; base=${dir##*/}
  if [ "${dir%/*}" != "$ETC_BASE" ]; then warn "$unitfile: config $cfg is not under $ETC_BASE/hstun[-NAME]/, skipped"; return 1; fi
  case "$base" in hstun) NAME="" ;; hstun-*) NAME=${base#hstun-} ;; *) warn "$unitfile: config directory $dir is not hstun or hstun-NAME, skipped"; return 1 ;; esac
  case "$NAME" in *[!A-Za-z0-9_]*) warn "$unitfile: instance name '$NAME' has unsupported characters, skipped"; return 1 ;; esac
  case "$sub:${cfg##*/}" in server:server.toml | client:client.toml) ;; *) warn "$unitfile: expected $dir/$sub.toml, found ${cfg##*/}, skipped"; return 1 ;; esac
  set_paths
  if [ -f "$ETC/install.conf" ]; then info "$unitfile: already managed ($ETC)"; return 0; fi
  [ -r "$cfg" ] || { warn "$unitfile: cannot read $cfg (run as root)"; return 1; }
  [ -x "$bin" ] || { warn "$unitfile: $bin is not executable, skipped"; return 1; }
  "$bin" check -config "$cfg" -mode "$sub" >/dev/null 2>&1 || { warn "$unitfile: $bin does not accept $cfg, left alone"; return 1; }
  units=$unitfile
  if [ "$sub" = server ]; then
    ROLE="exit"
    local listen trust
    listen=$(toml_val "$cfg" listen server); trust=$(toml_val "$cfg" trust_proxy server)
    case "$trust" in
      loopback) MODE=nginx; BACKEND_PORT=${listen##*:} ;;
      cloudflared) MODE=cloudflared; BACKEND_PORT=${listen##*:} ;;
      *) MODE=direct; PORT=${listen##*:} ;;
    esac
    WS_PATH=$(toml_val "$cfg" ws_path server); HTTP_PATH=$(toml_val "$cfg" http_path server)
    FORWARD_TARGET=$(toml_val "$cfg" target forward)
    ADMIN_PORT=$(toml_val "$cfg" admin_listen server); ADMIN_PORT=${ADMIN_PORT##*:}
    DECOY_DIR=$(toml_val "$cfg" decoy_dir server)
    if [ "$MODE" = direct ] && [ -f "$ETC/cert.pem" ]; then SELF_SIGNED=1; fi
    if [ "$MODE" = nginx ]; then
      for f in "$SYSTEMD_DIR"/hstun*.service; do
        if [ -f "$f" ] && grep -q "^ExecStart=.*$ETC/nginx.conf" "$f"; then nginxu=${f##*/}; fi
      done
      if [ -n "$nginxu" ]; then
        units="$units $nginxu"
        for f in "$SYSTEMD_DIR"/hstun*.service; do
          if [ -f "$f" ] && grep -q "systemctl reload $nginxu" "$f"; then reload=${f##*/}; fi
        done
        if [ -n "$reload" ]; then
          units="$units $reload"
          for f in "${reload%.service}.path" "${reload%.service}.timer"; do
            if [ -f "$SYSTEMD_DIR/$f" ]; then units="$units $f"; fi
          done
        fi
      fi
      if [ -r "$ETC/nginx.conf" ]; then
        PORT=$(nginx_val "$ETC/nginx.conf" listen)
        DOMAIN=$(nginx_val "$ETC/nginx.conf" server_name)
        if [ "$DOMAIN" = _ ]; then DOMAIN=""; fi
      fi
    fi
  else
    ROLE=entry
    SERVER=$(toml_val "$cfg" server client); CARRIER=$(toml_val "$cfg" carrier client)
    WS_PATH=$(toml_val "$cfg" ws_path client); HTTP_PATH=$(toml_val "$cfg" http_path client)
    CONNECT=$(toml_val "$cfg" connect client | tr -d '[]" '); SNI=$(toml_val "$cfg" sni client)
    CONNS=$(toml_val "$cfg" conns client); TLS_VERIFY=$(toml_val "$cfg" tls_verify client)
    SPKI=$(toml_val "$cfg" spki_sha256 client)
    FORWARD_LISTEN=$(toml_val "$cfg" listen forward); FORWARD_NAME=$(toml_val "$cfg" name forward)
    ADMIN_PORT=$(toml_val "$cfg" admin_listen client); ADMIN_PORT=${ADMIN_PORT##*:}
    if [ "$(toml_val "$cfg" enabled socks)" = true ]; then SOCKS_LISTEN=$(toml_val "$cfg" listen socks); fi
    CARRIER=${CARRIER:-ws}
  fi
  ADOPTED=1; ADOPT_UNITS=$units
  if [ "$bin" != "$BIN_DIR/hstun" ]; then ADOPT_BIN=$bin; fi
  if [ "$DRY_RUN" = 1 ]; then
    info "would adopt $unitfile as instance ${NAME:-default}: role $ROLE${MODE:+, mode $MODE}, binary $bin ($("$bin" version 2>/dev/null || echo ?))"
    echo "           units: $units"
    echo "           ports: ${PORT:+public $PORT }${BACKEND_PORT:+backend $BACKEND_PORT }${ADMIN_PORT:+admin $ADMIN_PORT}${FORWARD_LISTEN:+ forward $FORWARD_LISTEN}${FORWARD_TARGET:+ -> $FORWARD_TARGET}"
    return 0
  fi
  save_conf
  info "adopted $unitfile as instance ${NAME:-default}: role $ROLE${MODE:+, mode $MODE}, $("$bin" version 2>/dev/null || echo "$bin"), units: $units"
}
ensure_ctl() { # hstun-ctl on PATH without touching the hstun binary the live units run
  [ -x "$BIN_DIR/hstun-ctl" ] && return 0
  install -d "$BIN_DIR"
  if [ -f "$0" ] && [ -r "$0" ] && [ "${0#/dev/}" = "$0" ]; then install -m 0755 "$0" "$BIN_DIR/hstun-ctl"
  else fetch_release; install -m 0755 "$STAGE/share/install.sh" "$BIN_DIR/hstun-ctl"; fi
  info "installed $BIN_DIR/hstun-ctl (the hstun binaries your units run were not touched)"
}
cmd_adopt() {
  need_root
  local cands unitfile bin sub cfg n=0 bad=0
  cands=$(adopt_candidates)
  [ -n "$cands" ] || die "no hstun systemd units (ExecStart ... hstun server|client -config FILE) found in $SYSTEMD_DIR"
  while IFS='|' read -r unitfile bin sub cfg; do
    if [ -n "$ADOPT_ONLY" ] && [ "$ADOPT_ONLY" != "$unitfile" ] && [ "$ADOPT_ONLY.service" != "$unitfile" ]; then continue; fi
    n=$((n + 1))
    if ! ( reset_conf; adopt_one "$unitfile" "$bin" "$sub" "$cfg" ); then bad=$((bad + 1)); fi
  done <<<"$cands"
  [ "$n" -gt 0 ] || die "no hstun unit named $ADOPT_ONLY"
  if [ "$DRY_RUN" = 1 ]; then info "dry run: nothing was written"; return 0; fi
  ensure_ctl
  [ "$bad" = 0 ] || warn "$bad unit(s) could not be adopted (see above); they keep running untouched"
  info "next: hstun-ctl status | logs | restart | update (checks every config with the new binary first, keeps .prev copies)"
}
cmd_forget() { # stop managing an adopted instance; units, config and binary stay exactly as they are
  need_root; set_paths; need_installed
  [ -n "$ADOPTED" ] || die "forget is only for adopted instances; use uninstall for this one"
  confirm "Stop managing ${NAME:-default} with hstun-ctl (it keeps running as it is)?" n || { info "nothing changed"; return 0; }
  rm -f "${ETC:?}/install.conf"
  info "forgot ${NAME:-default}"
}

# ---------- health, test, doctor ----------
listening() { ss -ltnH "( sport = :$1 )" 2>/dev/null | grep -q .; }
sessions_of() { # admin port: number of live sessions, empty when the admin page does not answer
  local a; a=$(curl -s -m 2 "http://127.0.0.1:$1/stats" 2>/dev/null || true)
  [ -n "$a" ] && printf '%s' "$a" | grep -o '"id":' | wc -l
  return 0
}
# health_ok: the loaded instance is running and, within 25 seconds, ready (entry: a session is up; exit: its port listens)
health_ok() {
  if [ "$TEST" = 1 ] || ! have_systemd; then [ "${HSTUN_TEST_HEALTH:-ok}" = ok ]; return; fi
  local i u n
  for i in $(seq 1 25); do
    u=$(daemon_units | head -1)
    if [ -n "$u" ] && systemctl is-active --quiet "$u"; then
      if [ "$ROLE" = entry ]; then
        n=$(sessions_of "$ADMIN_PORT"); [ "${n:-0}" -ge 1 ] && return 0
      else
        listening "${PORT:-$BACKEND_PORT}" && return 0
      fi
    fi
    [ "$i" -lt 25 ] && sleep 1
  done
  return 1
}
CHK_FAIL=0
chk() { # ok|fail|warn LABEL [DETAIL]
  local d=""; [ -n "${3:-}" ] && d="  ($3)"
  case "$1" in
    ok) printf '  %s[ ok ]%s  %s%s\n' "$G" "$N" "$2" "$d" ;;
    warn) printf '  %s[warn]%s  %s%s\n' "$Y" "$N" "$2" "$d" ;;
    *) printf '  %s[FAIL]%s  %s%s\n' "$R" "$N" "$2" "$d"; CHK_FAIL=1 ;;
  esac
}
tcp_ok() { # host port [seconds]
  (exec 7<>"/dev/tcp/$1/$2") 2>/dev/null &
  local pid=$! i
  for i in $(seq 1 "${3:-5}"); do kill -0 "$pid" 2>/dev/null || { wait "$pid"; return; }; sleep 1; done
  kill "$pid" 2>/dev/null; return 1
}
cmd_test_matrix() { # entry: every carrier x TLS fingerprint through `hstun probe`, with a verdict per row
  [ "$ROLE" = entry ] || die "the matrix runs on the entry host (the restricted side), where the path to the exit is"
  have jq || die "the matrix needs jq"
  local bin cfg server soak=20 idle=10 bulk=4194304 udps=5 c f out v ms dn up sl calls line best="" bestv=0 any=0 udpflag=()
  bin=$(inst_bin); cfg=$ETC/client.toml
  "$bin" probe -h 2>&1 | grep -q -- '-carrier' || die "this hstun ($("$bin" version 2>/dev/null)) has no probe command: run hstun-ctl update first"
  if [ "$QUICK" = 1 ]; then soak=5; idle=3; bulk=1048576; udps=3; fi
  # calls column: a voice-like UDP echo (hstun 0.8 and later); "-" with an older binary here
  if "$bin" probe -h 2>&1 | grep -q -- '-udp'; then udpflag=(-udp "${udps}s"); fi
  server=$(sed -n 's/^server *= *"\(.*\)"/\1/p' "$cfg" | head -1)
  echo "Path matrix for ${NAME:-default}: $server (soak ${soak}s, idle gap ${idle}s, ${bulk} bytes each way)"
  echo "This opens extra tunnel sessions for a few minutes; the running tunnel is not touched."
  printf '%-7s %-12s %-9s %9s %9s %9s %-5s  %s\n' carrier fingerprint verdict "connect" "down" "up" "calls" "notes"
  for c in ${HSTUN_MATRIX_CARRIERS:-ws http chunk}; do # the variables narrow the matrix (tests)
    for f in ${HSTUN_MATRIX_FPS:-go chrome chrome133 chrome_nopq firefox}; do
      out=$("$bin" probe -config "$cfg" -carrier "$c" -fingerprint "$f" -soak "${soak}s" -idle "${idle}s" -bulk "$bulk" "${udpflag[@]}" -json 2>/dev/null) || true
      if [ -z "$out" ]; then printf '%-7s %-12s %-9s\n' "$c" "$f" "error"; continue; fi
      v=$(printf '%s' "$out" | jq -r '.verdict'); ms=$(printf '%s' "$out" | jq -r '.connect_ms|floor')
      dn=$(printf '%s' "$out" | jq -r '.down_mbit // 0|.*10|floor|./10'); up=$(printf '%s' "$out" | jq -r '.up_mbit // 0|.*10|floor|./10')
      sl=$(printf '%s' "$out" | jq -r 'if .exit_probe then ([.steps[]|select(.ok|not)|.bytes]|first // empty) as $b | (if $b then "fails at \($b) bytes; " else "" end) + (if .soak_sent>0 then "soak lost \(.soak_lost)/\(.soak_sent)" else "" end) elif .connected then "exit has no probe streams (older than 0.5.0)" else (.error // "") end')
      calls=$(printf '%s' "$out" | jq -r '.udp.calls // "-"')
      sl=$(printf '%s' "$out" | jq -r --arg sl "$sl" 'if .udp == null then $sl
        elif .udp.supported | not then ($sl + (if $sl == "" then "" else "; " end) + "udp: not supported")
        else ($sl + (if $sl == "" then "" else "; " end) + "udp p95 \(.udp.p95_ms|floor) ms, jitter \(.udp.jitter_ms // 0|floor) ms, loss \(.udp.loss_pct)%" + (if .udp.why then " (" + .udp.why + ")" else "" end)) end')
      printf '%-7s %-12s %-9s %7s ms %6s Mb %6s Mb %-5s  %s\n' "$c" "$f" "$v" "$ms" "$dn" "$up" "$calls" "$sl"
      if [ "$v" = ok ]; then
        any=1
        # downloads decide the ranking: users download far more than they upload
        if awk -v a="$dn" -v b="$bestv" 'BEGIN{exit !(a>b)}'; then best="$c $f"; bestv=$dn; fi
      fi
    done
  done
  # the ClientHello fragmentation modes on the best ws fingerprint (record-level splitting broke one real path)
  if [ -n "$best" ]; then
    f=${best#* }
    for fr in tcp record; do
      out=$("$bin" probe -config "$cfg" -carrier ws -fingerprint "$f" -fragment "$fr" -soak 5s -idle 2s -bulk 1048576 -json 2>/dev/null) || true
      [ -n "$out" ] || continue
      v=$(printf '%s' "$out" | jq -r '.verdict'); ms=$(printf '%s' "$out" | jq -r '.connect_ms|floor')
      printf '%-7s %-12s %-9s %7s ms   (tls_fragment=%s)\n' ws "$f" "$v" "$ms" "$fr"
    done
  fi
  # what a stranger sees on the same port: the front page and a path nobody has
  line=$(curl -sk -m 8 -o /dev/null -w '%{http_code}' "https://$server/" 2>/dev/null || echo "-")
  out=$(curl -sk -m 8 -o /dev/null -w '%{http_code}' "https://$server/$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')" 2>/dev/null || echo "-")
  echo "A stranger on $server sees: / -> $line, a random path -> $out (both should look like an ordinary website)"
  if [ "$any" = 1 ]; then
    echo "Best working row by download speed: carrier ${best% *}, fingerprint ${best#* }."
    echo "Use it with: hstun-ctl edit --carrier ${best% *} --tls-fingerprint ${best#* }"
  else
    echo "No row worked: the path to the exit is blocked or the exit is down. Try hstun-ctl doctor."
    return 1
  fi
}
cmd_test() { # end-to-end check of one instance: unit, sessions, and a stream through to the exit's target
  set_paths; need_installed
  if [ "$MATRIX" = 1 ]; then cmd_test_matrix; return; fi
  CHK_FAIL=0
  echo "Testing instance ${NAME:-default} ($ROLE)"
  local u n
  u=$(daemon_units | head -1)
  if [ "$TEST" != 1 ] && have_systemd; then
    if systemctl is-active --quiet "$u" 2>/dev/null; then chk ok "service $u is running"; else chk fail "service $u is not running" "hstun-ctl logs"; fi
  fi
  if [ -n "$ADMIN_PORT" ]; then
    n=$(sessions_of "$ADMIN_PORT")
    if [ "${n:-0}" -ge 1 ]; then chk ok "$n tunnel session(s) up"
    elif [ "$ROLE" = entry ]; then chk fail "no tunnel session" "the exit is unreachable or the secret/paths differ: hstun-ctl logs"
    else chk warn "no entry is connected yet"; fi
  fi
  if [ "$ROLE" = entry ]; then
    local h p=${FORWARD_LISTEN##*:} line
    h=$(unbracket "${FORWARD_LISTEN%:*}")
    case "$h" in 0.0.0.0 | "" | "::") h=127.0.0.1 ;; esac
    if (exec 7<>"/dev/tcp/$h/$p") 2>/dev/null; then
      # a stream through the tunnel: if the exit cannot reach its target it closes the stream at once
      exec 7<>"/dev/tcp/$h/$p"
      if read -r -t 2 -u 7 line; then chk ok "a stream through the tunnel was answered by the exit's target"
      elif [ "$?" -gt 128 ]; then chk ok "a stream through the tunnel stayed open (the exit's target accepted it)"
      else chk fail "the exit closed the stream at once" "nothing listens on the exit's forward target? check the proxy on the exit host"; fi
      exec 7<&-
    else chk fail "nothing listens on $FORWARD_LISTEN on this host" "hstun-ctl restart"; fi
    if [ -n "$CONNECT" ] && [ "$DOCTOR_RUNNING" != 1 ]; then cdn_note; fi
  else
    local t=$FORWARD_TARGET
    if tcp_ok "$(unbracket "${t%:*}")" "${t##*:}" 3; then chk ok "forward target $t accepts connections"; else chk fail "forward target $t does not accept connections" "start your proxy (for example the VLESS inbound) there"; fi
    if [ -n "${PORT:-$BACKEND_PORT}" ] && { [ "$TEST" = 1 ] || listening "${PORT:-$BACKEND_PORT}"; }; then chk ok "port ${PORT:-$BACKEND_PORT} is listening"; else chk fail "port ${PORT:-$BACKEND_PORT} is not listening" "hstun-ctl logs"; fi
  fi
  [ "$CHK_FAIL" = 0 ] && info "test passed" || { warn "test found problems"; return 1; }
}
# The plain truth about CDN paths, for entries on a persistent carrier: a warning when the entry dials
# edge IPs (--connect, so almost certainly a CDN), a note otherwise (doctor only).
cdn_note() {
  local what why="the path cuts every connection after a few tens of KB, so ws and http come up and then stall or move nothing"
  case "${CARRIER:-ws}" in
    chunk) return 0 ;;
    auto) what="carrier auto: through a CDN (Cloudflare) from Iran only chunk works"; why="$why; auto moves to chunk by itself when a session dies under its first transfer, or set it: hstun-ctl edit --carrier chunk" ;;
    *) what="carrier ${CARRIER:-ws}: through a CDN (Cloudflare) from Iran only chunk works"; why="$why; if this entry goes through a CDN: hstun-ctl edit --carrier chunk" ;;
  esac
  if [ -n "$CONNECT" ]; then chk warn "$what" "$why"
  elif [ "$DOCTOR_RUNNING" = 1 ]; then echo "  note   $what ($why)"; fi
}
cmd_scan_edges() { # entry: rank candidate edge IPs for --connect from this host; changes nothing
  set_paths; need_installed
  [ "$ROLE" = entry ] || die "scan-edges runs on an entry (the restricted side), where the path to the CDN is"
  local bin; bin=$(inst_bin)
  "$bin" edges -h 2>&1 | grep -q -- '-tries' || die "this hstun ($("$bin" version 2>/dev/null)) has no edges command: run hstun-ctl update first"
  echo "Scanning from this host with the TLS name of instance ${NAME:-default}; the running tunnel is not touched."
  "$bin" edges -config "$ETC/client.toml" ${SCAN_TRIES:+-tries "$SCAN_TRIES"} "${SCAN_ARGS[@]}" || return 1
  echo "To use them: hstun-ctl${NAME:+ --name $NAME} edit --connect IP:PORT,IP:PORT,IP:PORT"
}
cmd_doctor() { # read-only checks of this host and one instance
  set_paths; need_installed
  CHK_FAIL=0
  echo "Checking instance ${NAME:-default} ($ROLE) on $(hostname -s 2>/dev/null)"
  local v
  v=$("$(inst_bin)" version 2>/dev/null) && chk ok "binary $v" || chk fail "binary $(inst_bin) does not run"
  local m=server; [ "$ROLE" = entry ] && m=client
  if "$(inst_bin)" check -config "$ETC/$m.toml" -mode "$m" >/dev/null 2>&1; then chk ok "configuration $ETC/$m.toml is valid"; else chk fail "configuration $ETC/$m.toml is rejected" "$(inst_bin) check -config $ETC/$m.toml"; fi
  if [ "$TEST" != 1 ] && have_systemd; then
    local u
    for u in $(service_units); do
      if systemctl is-enabled --quiet "$u" 2>/dev/null; then chk ok "$u starts at boot"; else chk warn "$u does not start at boot" "systemctl enable $u"; fi
    done
    if [ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null || echo yes)" = yes ]; then chk ok "clock is synchronised"; else chk warn "clock is not synchronised" "TLS and handshakes need a correct time"; fi
  fi
  local free; free=$(df -Pk "$ETC_BASE" 2>/dev/null | awk 'NR==2{print int($4/1024)}')
  if [ "${free:-1000}" -ge 100 ]; then chk ok "disk space (${free:-?} MB free)"; else chk warn "little disk space (${free} MB free)"; fi
  if [ "$ROLE" = exit ]; then
    local port=${PORT:-$BACKEND_PORT}
    if [ "$MODE" = nginx ] && [ -r "$ETC/nginx.conf" ] && have nginx; then
      if nginx -t -c "$ETC/nginx.conf" >/dev/null 2>&1; then chk ok "nginx configuration is valid"; else chk fail "nginx configuration is rejected" "nginx -t -c $ETC/nginx.conf"; fi
    fi
    local cert=$ETC/cert.pem; [ "$MODE" = nginx ] && cert=${CERT:-}
    if [ -n "$cert" ] && [ -r "$cert" ]; then
      if openssl x509 -in "$cert" -noout -checkend $((14 * 86400)) >/dev/null 2>&1; then chk ok "certificate is valid for more than 14 days"
      elif openssl x509 -in "$cert" -noout -checkend 0 >/dev/null 2>&1; then chk warn "certificate expires within 14 days" "$cert"
      else chk fail "certificate has expired" "$cert"; fi
    fi
    if [ "$TEST" != 1 ] && [ -n "$port" ]; then
      if tcp_ok 127.0.0.1 "$port" 2; then chk ok "port $port answers on IPv4"; else chk fail "port $port does not answer on IPv4 (127.0.0.1)" "hstun-ctl logs"; fi
      if [ "$IPV6" = 1 ]; then
        if tcp_ok ::1 "$port" 2; then chk ok "port $port answers on IPv6 (::1)"; else chk fail "port $port does not answer on IPv6" "the exit is set up for IPv6 but nothing listens on [::]:$port"; fi
      fi
    fi
    if [ -n "$DOMAIN" ] && [ "$TEST" != 1 ]; then
      local aaaa; aaaa=$(getent ahostsv6 "$DOMAIN" 2>/dev/null | awk '$1 !~ /^::ffff:/ {print $1; exit}')
      if [ -n "$aaaa" ] && [ "$IPV6" != 1 ] && [ "$MODE" != cloudflared ]; then
        chk fail "$DOMAIN has an IPv6 (AAAA) record ($aaaa) but this exit does not listen on IPv6" "clients that prefer IPv6 cannot connect: remove the AAAA record or reinstall with --ipv6"
      elif [ -n "$aaaa" ] && [ "$IPV6" = 1 ]; then
        if ip -6 -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | grep -qx "$aaaa"; then chk ok "AAAA record $aaaa belongs to this host"; else chk warn "AAAA record $aaaa is not an address of this host" "fine behind a CDN, otherwise fix the DNS record"; fi
      fi
    fi
    if [ -n "$DOMAIN" ]; then
      local ip mine; ip=$(getent hosts "$DOMAIN" 2>/dev/null | awk '{print $1; exit}')
      mine=$(ip -4 -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | tr '\n' ' ')
      if [ -z "$ip" ]; then chk fail "$DOMAIN does not resolve" "create the DNS record"
      elif [[ " $mine " == *" $ip "* ]]; then chk ok "$DOMAIN resolves to this host ($ip)"
      else chk warn "$DOMAIN resolves to $ip, not to an address of this host" "fine behind NAT or a CDN, otherwise fix the DNS record"; fi
    fi
    local rv; rv=$(toml_val "$ETC/server.toml" users_revoked_file server 2>/dev/null)
    if [ -n "$rv" ]; then
      if [ -f "$rv" ] && [ -r "$rv" ]; then chk ok "revocation list $rv is present"
      else chk fail "revocation list $rv is missing: the exit refuses every user key" "printf '# revoked user ids\\n' >$rv; chown $SVC_USER:$SVC_USER $rv; chmod 0600 $rv"; fi
    fi
    if [ "$CLEAN" = 1 ]; then doctor_clean_exit; fi
    if [ "$TEST" != 1 ] && ufw_active && [ "$MODE" != cloudflared ]; then
      if ufwc status | grep -qE "^$port(/tcp)?[[:space:]]"; then chk ok "ufw allows port $port"; else chk warn "no ufw rule for port $port" "ufw allow $port/tcp"; fi
    fi
  else
    local sh sp=${SERVER##*:}
    sh=$(unbracket "${SERVER%:*}")
    if [ "$TEST" != 1 ]; then
      if getent hosts "$sh" >/dev/null 2>&1 || [[ "$sh" =~ ^[0-9.]+$ ]]; then chk ok "exit address $sh resolves"; else chk fail "exit address $sh does not resolve"; fi
      local tgt tgts=${CONNECT:-$(bracket "$sh"):$sp} nok=0 nall=0
      for tgt in ${tgts//,/ }; do
        nall=$((nall + 1))
        if tcp_ok "$(unbracket "${tgt%:*}")" "${tgt##*:}" 5; then chk ok "TCP connection to the exit ($tgt) works"; nok=$((nok + 1))
        elif [ "$nall" -gt 1 ] || [[ "$tgts" == *,* ]]; then chk warn "cannot open a TCP connection to $tgt" "the client skips it while others work; hstun-ctl scan-edges finds better ones"
        else chk fail "cannot open a TCP connection to the exit ($tgt)" "firewall or blocked route; try --carrier chunk through a CDN"; fi
      done
      [ "$nok" = 0 ] && [ "$nall" -gt 1 ] && chk fail "none of the connect addresses accepts a TCP connection" "hstun-ctl scan-edges"
    fi
    DOCTOR_RUNNING=1 cdn_note
  fi
  DOCTOR_RUNNING=1 cmd_test || CHK_FAIL=1
  [ "$CHK_FAIL" = 0 ] && info "no problems found" || { warn "problems found (see [FAIL] lines)"; return 1; }
}

# ---------- snapshots: settings changes and updates that undo themselves ----------
snapshot_instance() { # DIR
  tar -C "$ETC_BASE" -cf "$1/etc.tar" "${ETC##*/}"
  local u; for u in $(units_of_instance); do cp -p "$SYSTEMD_DIR/$u" "$1/" 2>/dev/null || true; done
}
restore_instance() { # DIR
  rm -rf "${ETC:?}"; tar -C "$ETC_BASE" -xf "$1/etc.tar"
  local f; for f in "$1"/*.service "$1"/*.path "$1"/*.timer; do [ -f "$f" ] && cp -p "$f" "$SYSTEMD_DIR/"; done
  sysd daemon-reload
  local u; for u in $(service_units); do sysd restart "$u"; done
}
cmd_edit() { # change an installed instance; undone automatically when it does not come back healthy
  need_root; set_paths
  [ -f "$ETC/install.conf" ] || die "no hstun instance${NAME:+ named $NAME} found in $ETC (install it first)"
  local role snap rc=0
  role=$(sed -n 's/^ROLE=//p' "$ETC/install.conf" | head -1)
  snap=$(mktemp -d)
  ( reset_conf; load_conf; snapshot_instance "$snap" ) # flags given on the command line must survive, so load only inside the subshell
  EDIT_MODE=1; RECONFIGURE=1
  set +e; ( set -e; if [ "$role" = exit ]; then install_exit; else install_entry; fi ); rc=$?; set -e
  if [ "$rc" = 0 ] && ( reset_conf; set_paths; load_conf; health_ok ); then
    info "settings applied and the tunnel is healthy"; rm -rf "${snap:?}"; return 0
  fi
  warn "the change did not work (exit code $rc or the tunnel did not come back): restoring the previous settings"
  ( reset_conf; set_paths; load_conf; restore_instance "$snap" )
  rm -rf "${snap:?}"
  die "previous settings restored. Firewall rules opened for the new settings (if any) were not closed."
}
cmd_rollback() { # put the previous binary back (the .prev copy every update leaves)
  need_root; set_paths; need_installed
  local b; b=$(inst_bin)
  [ -f "$b.prev" ] || die "no previous binary ($b.prev) to go back to"
  confirm "Go back from $("$b" version 2>/dev/null) to $("$b.prev" version 2>/dev/null)?" n || { info "nothing changed"; return 0; }
  cp -p "$b" "$b.next"; put_file "$b.prev" "$b"; mv "$b.next" "$b.prev"
  local u; for u in $(daemon_units); do sysd restart "$u"; done
  info "rolled back to $("$b" version 2>/dev/null) (the newer one is kept as $b.prev, run rollback again to return)"
}

# ---------- secret rotation ----------
# Exit: `rotate-secret` adds a second secret next to the first (both are accepted), prints the new pair code;
# every entry runs `rotate-secret --join CODE`; then `rotate-secret --finish` on the exit drops the old secret.
rotate_set_secret_files() { # CONFIG VALUE-LINE
  local cfg=$1 line=$2 cur="secret_files = [\"$ETC/secret\"]" cur2="secret_files = [\"$ETC/secret\", \"$ETC/secret.new\"]"
  if grep -qF -- "$cur" "$cfg" || grep -qF -- "$cur2" "$cfg"; then
    local tmp; tmp=$(mktemp)
    awk -v want="$line" -v c1="$cur" -v c2="$cur2" 'index($0, c1) == 1 || index($0, c2) == 1 { print want; next } { print }' "$cfg" >"$tmp" && cat "$tmp" >"$cfg"
    rm -f "$tmp"
  else die "$cfg has a secret_files line this command does not know; edit it by hand (list both secret files, restart, then remove the old one)"; fi
}
cmd_rotate_secret() {
  need_root; set_paths; need_installed
  if [ "$ROLE" = entry ]; then
    [ -n "$JOIN" ] || die "on an entry run: hstun-ctl rotate-secret --join 'hstun-pair:...' (the new pair code printed by the exit)"
    parse_join
    [ -n "$JOIN_SECRET" ] || die "that code has no secret: use the hstun-pair code from 'hstun-ctl rotate-secret' on the exit"
    cp -p "$ETC/secret" "$ETC/secret.prev"
    ( umask 077; printf '%s\n' "$JOIN_SECRET" >"$ETC/secret" ); own "$SVC_USER:$SVC_USER" "$ETC/secret"; chmod 0600 "$ETC/secret"
    local u; for u in $(daemon_units); do sysd restart "$u"; done
    if health_ok; then rm -f "$ETC/secret.prev"; info "the entry now uses the new secret and its tunnel is up"
    else
      mv -f "$ETC/secret.prev" "$ETC/secret"; for u in $(daemon_units); do sysd restart "$u"; done
      die "the tunnel did not come up with the new secret; the old secret is back. Is the rotation started on the exit, and is the code complete?"
    fi
    return 0
  fi
  local cfg="$ETC/server.toml" u
  if [ "$FINISH" = 1 ]; then
    [ -s "$ETC/secret.new" ] || die "no rotation in progress"
    confirm "Drop the old secret now? Entries that still use it will be refused." n || { info "nothing changed"; return 0; }
    cp -p "$cfg" "$cfg.pre-rotate"
    mv -f "$ETC/secret.new" "$ETC/secret"
    rotate_set_secret_files "$cfg" "secret_files = [\"$ETC/secret\"]"
    "$(inst_bin)" check -config "$cfg" -mode server >/dev/null 2>&1 || { mv -f "$cfg.pre-rotate" "$cfg"; die "the new configuration is rejected; nothing changed"; }
    for u in $(daemon_units); do sysd restart "$u"; done
    rm -f "$cfg.pre-rotate"
    info "rotation finished: only the new secret is accepted"
    return 0
  fi
  if [ -s "$ETC/secret.new" ]; then
    warn "a rotation is already in progress. Pair code with the new secret:"
    SECRET_OVERRIDE="$ETC/secret.new"; echo "  hstun-ctl rotate-secret --join '$(make_join secret)'"
    echo "  When every entry uses it, run on this host: hstun-ctl${NAME:+ --name $NAME} rotate-secret --finish"
    return 0
  fi
  cp -p "$cfg" "$cfg.pre-rotate"
  rotate_set_secret_files "$cfg" "secret_files = [\"$ETC/secret\", \"$ETC/secret.new\"]"
  # keys are told apart by a one-byte id: about 1 new key in 256 shares the old key's id and the exit refuses the
  # pair, so draw a new one then (a few tries are plenty)
  local ok=0 why=""
  for _ in 1 2 3 4 5 6 7 8; do
    rm -f "$ETC/secret.new"
    "$(inst_bin)" keygen -out "$ETC/secret.new" >/dev/null
    own "$SVC_USER:$SVC_USER" "$ETC/secret.new"; chmod 0600 "$ETC/secret.new"
    if why=$("$(inst_bin)" check -config "$cfg" -mode server 2>&1); then ok=1; break; fi
    case "$why" in *"share key id"*) continue ;; *) break ;; esac
  done
  if [ "$ok" != 1 ]; then mv -f "$cfg.pre-rotate" "$cfg"; rm -f "$ETC/secret.new"; die "the configuration with two secrets is rejected; nothing changed"; fi
  for u in $(daemon_units); do sysd restart "$u"; done
  if ! health_ok; then
    mv -f "$cfg.pre-rotate" "$cfg"; rm -f "$ETC/secret.new"; for u in $(daemon_units); do sysd restart "$u"; done
    die "the exit did not come back with two secrets; the previous configuration is restored"
  fi
  rm -f "$cfg.pre-rotate"
  info "rotation started: the exit accepts the old and the new secret. Nothing is interrupted."
  echo "  1. On every entry run (the code contains the new secret, send it privately):"
  SECRET_OVERRIDE="$ETC/secret.new"; echo "       hstun-ctl rotate-secret --join '$(make_join secret)'"
  echo "  2. When every entry is done, run here:  hstun-ctl${NAME:+ --name $NAME} rotate-secret --finish"
}

# ---------- backup and restore ----------
cmd_backup() { # every managed instance: configuration, secrets, certificates, units
  need_root
  local out=${FILE:-hstun-backup-$(date +%Y%m%d-%H%M).tar.gz} stage d n=0
  stage=$(mktemp -d); mkdir -p "$stage/etc" "$stage/systemd"
  for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do
    [ -f "$d/install.conf" ] || continue
    cp -a "$d" "$stage/etc/"; n=$((n + 1))
    ( reset_conf; NAME=$(name_of "$d"); set_paths; load_conf; for u in $(units_of_instance); do cp -p "$SYSTEMD_DIR/$u" "$stage/systemd/" 2>/dev/null || true; done )
  done
  [ "$n" -gt 0 ] || { rm -rf "${stage:?}"; die "no managed instances to back up"; }
  echo "$INSTALLER_VERSION" >"$stage/VERSION"
  ( umask 077; tar -czf "$out" -C "$stage" etc systemd VERSION )
  rm -rf "${stage:?}"
  info "backup written: $out ($n instance(s)). It contains secrets and private keys: keep it private."
}
cmd_restore() { # FILE [--test]: --test only reads and reports
  need_root
  [ -n "$FILE" ] && [ -f "$FILE" ] || die "usage: hstun-ctl restore FILE [--test]"
  local stage d name role mode bad=0
  stage=$(mktemp -d)
  tar -tzf "$FILE" >/dev/null 2>&1 || { rm -rf "${stage:?}"; die "$FILE is not a readable backup"; }
  tar --same-owner -xzf "$FILE" -C "$stage" || { rm -rf "${stage:?}"; die "could not read $FILE"; }
  [ -d "$stage/etc" ] || { rm -rf "${stage:?}"; die "$FILE is not an hstun backup"; }
  echo "Backup made by hstun-ctl $(cat "$stage/VERSION" 2>/dev/null || echo '?'):"
  for d in "$stage"/etc/hstun*; do
    [ -f "$d/install.conf" ] || continue
    name=$(name_of "$d")
    role=$(sed -n 's/^ROLE=//p' "$d/install.conf" | head -1); mode=$(sed -n 's/^MODE=//p' "$d/install.conf" | head -1)
    printf '  instance %-10s %s%s' "${name:-default}" "$role" "${mode:+, mode $mode}"
    if [ -s "$d/secret" ] && [ -f "$d/$([ "$role" = exit ] && echo server || echo client).toml" ]; then echo "   (configuration and secret present)"; else echo "   ${R}(incomplete: configuration or secret missing)${N}"; bad=1; fi
    [ -d "$ETC_BASE/${d##*/}" ] && echo "           exists on this host and would be overwritten"
  done
  if [ "$bad" = 1 ]; then rm -rf "${stage:?}"; die "the backup is incomplete"; fi
  if [ "$FILE_TEST" = 1 ]; then rm -rf "${stage:?}"; info "test only: nothing was changed"; return 0; fi
  confirm "Restore these instances now? Existing ones with the same names are overwritten." n || { rm -rf "${stage:?}"; info "nothing changed"; return 0; }
  [ -x "$BIN_DIR/hstun" ] || { fetch_release; install_files; }
  ensure_user_account
  for d in "$stage"/etc/hstun*; do
    [ -f "$d/install.conf" ] || continue
    ( reset_conf; NAME=$(name_of "$d"); set_paths; load_conf
      for u in $(service_units); do sysd stop "$u" || true; done
      rm -rf "${ETC:?}"; cp -a "$d" "$ETC_BASE/" )
  done
  for f in "$stage"/systemd/*; do [ -f "$f" ] && cp -p "$f" "$SYSTEMD_DIR/"; done
  sysd daemon-reload
  for d in "$stage"/etc/hstun*; do
    [ -f "$d/install.conf" ] || continue
    ( reset_conf; NAME=$(name_of "$d"); set_paths; load_conf; for u in $(units_of_instance); do case "$u" in *.path | *.timer) sysd enable --now "$u" >/dev/null 2>&1 || true ;; *) sysd enable --now "$u" >/dev/null 2>&1 || sysd restart "$u" ;; esac; done )
  done
  rm -rf "${stage:?}"
  info "restored. Firewall rules are not part of a backup: check them with hstun-ctl doctor."
}

cmd_version() { echo "hstun-ctl $INSTALLER_VERSION; binary: $("$BIN_DIR/hstun" version 2>/dev/null || echo not installed)"; }

# ---------- watch: down alerts in the journal ----------
# hstun-watch.timer runs `hstun-ctl watch --quiet` every 5 minutes: the `test` checks of every managed instance (cheap:
# one stream, no bulk transfer, a time limit each). After WATCH_FAILS failures in a row it writes ONE warning to the
# journal (logger -t hstun-watch), and one line when the instance passes again. State: $ETC/watch.state.
WATCH_UNIT=hstun-watch
watch_on() { [ -f "$SYSTEMD_DIR/$WATCH_UNIT.timer" ]; }
watch_log() { # one line to the journal (tests: HSTUN_TEST_WATCH_LOG collects them in a file instead)
  if [ -n "${HSTUN_TEST_WATCH_LOG:-}" ]; then printf '%s\n' "$*" >>"$HSTUN_TEST_WATCH_LOG"; return 0; fi
  if have logger; then logger -t hstun-watch -p daemon.warning -- "$*"; else printf 'hstun-watch: %s\n' "$*" >&2; fi
}
fmt_time() { date -u -d "@$1" '+%Y-%m-%d %H:%M UTC' 2>/dev/null || echo "$1"; }
fmt_dur() { # seconds -> 2h 5m / 4m 10s / 40s
  local s=$1
  if [ "$s" -ge 3600 ]; then printf '%dh %dm' $((s / 3600)) $((s % 3600 / 60))
  elif [ "$s" -ge 60 ]; then printf '%dm %ds' $((s / 60)) $((s % 60))
  else printf '%ds' "$s"; fi
}
watch_units() { # writes hstun-watch.service and hstun-watch.timer
  cat >"$SYSTEMD_DIR/$WATCH_UNIT.service" <<EOF
[Unit]
Description=hstun watch: test every instance, warn in the journal when one stays down
After=network-online.target

[Service]
Type=oneshot
ExecStart=$BIN_DIR/hstun-ctl watch --quiet
Nice=10
TimeoutStartSec=15min
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=read-only
EOF
  cat >"$SYSTEMD_DIR/$WATCH_UNIT.timer" <<EOF
[Unit]
Description=hstun watch every 5 minutes (hstun-ctl watch --status)

[Timer]
OnBootSec=3min
OnUnitActiveSec=5min
RandomizedDelaySec=60
AccuracySec=30s

[Install]
WantedBy=timers.target
EOF
}
watch_enable() {
  watch_units
  sysd daemon-reload
  sysd enable --now "$WATCH_UNIT.timer" >/dev/null 2>&1 || true
  info "watch is on: every 5 minutes each instance is tested; ${WATCH_FAILS:-3} failures in a row write one warning to the journal (journalctl -t hstun-watch)"
}
watch_disable() {
  local d
  sysd disable --now "$WATCH_UNIT.timer" >/dev/null 2>&1 || true
  rm -f "${SYSTEMD_DIR:?}/$WATCH_UNIT.timer" "$SYSTEMD_DIR/$WATCH_UNIT.service"
  sysd daemon-reload
  while IFS= read -r d; do [ -n "$d" ] && rm -f "$d/watch.state"; done < <(list_instances)
}
live_instances() { # managed instances whose hstun unit file is still there (uninstall without --purge keeps install.conf)
  local d u
  while IFS= read -r d; do
    [ -n "$d" ] || continue
    u=$( (reset_conf; NAME=$(name_of "$d"); set_paths; load_conf; daemon_units | head -1) )
    [ -n "$u" ] && [ -f "$SYSTEMD_DIR/$u" ] && echo "$d"
  done < <(list_instances)
  return 0
}
W_NEW=0 W_OTHERS=0
watch_was() { # DIR: before an install, note whether this instance is new and how many others are managed here
  local d; W_NEW=0; W_OTHERS=0
  [ -f "$1/install.conf" ] || W_NEW=1
  while IFS= read -r d; do [ -n "$d" ] && [ "$d" != "$1" ] && W_OTHERS=$((W_OTHERS + 1)); done < <(list_instances)
  return 0
}
watch_after_install() { # NEW OTHERS: the first install on a host turns watch on (unless --no-watch); later ones never add it
  if [ "$NO_WATCH" = 1 ] || watch_on; then return 0; fi
  if [ "$1" = 1 ] && [ "$2" = 0 ]; then watch_enable
  elif [ "$1" = 1 ]; then echo "  watch    off (hstun-ctl watch --enable: a warning in the journal when an instance stays down)"; fi
}
watch_after_uninstall() { # the last instance is gone: remove the timer
  watch_on || return 0
  [ -z "$(live_instances)" ] || return 0
  watch_disable
  info "no instances left: removed the $WATCH_UNIT timer"
}
watch_state_get() { # FILE KEY
  [ -f "$1" ] || return 0
  sed -n "s/^$2=//p" "$1" | head -1
}
watch_line() { # the watch state of the loaded instance in one line (status, menu, watch --status)
  local f="$ETC/watch.state" down since reason lastok fails
  if ! watch_on; then echo "off"; return 0; fi
  [ -f "$f" ] || { echo "on (not run yet)"; return 0; }
  down=$(watch_state_get "$f" DOWN); since=$(watch_state_get "$f" FAIL_SINCE); reason=$(watch_state_get "$f" REASON)
  lastok=$(watch_state_get "$f" LAST_OK); fails=$(watch_state_get "$f" FAILS)
  if [ "$down" = 1 ]; then echo "DOWN since $(fmt_time "$since"): $reason"
  elif [ "${fails:-0}" -gt 0 ]; then echo "failing ($fails in a row since $(fmt_time "$since")): $reason"
  else echo "ok${lastok:+ (last ok $(fmt_time "$lastok"))}"; fi
}
watch_self() { # this script as a file, to run each test in its own process with a time limit
  local s; s=$(readlink -f "$0" 2>/dev/null || true)
  if [ -n "$s" ] && [ -f "$s" ] && [ "${s#/dev/}" = "$s" ] && [ "${s#/proc/}" = "$s" ]; then echo "$s"; return 0; fi
  [ -x "$BIN_DIR/hstun-ctl" ] && echo "$BIN_DIR/hstun-ctl"
  return 0
}
watch_one() { # DIR: test one instance, update its state, log the transitions
  local d=$1 n f out rc now fails since down lastok reason self t=${HSTUN_WATCH_TIMEOUT:-60}
  n=$(name_of "$d"); f="$d/watch.state"; now=$(date +%s)
  self=$(watch_self)
  set +e
  if [ -n "$self" ] && have timeout; then
    out=$(timeout -k 5 "$t" bash "$self" ${n:+--name "$n"} test 2>&1)
  else
    out=$( (NAME=$n; reset_conf; set_paths; cmd_test) 2>&1 )
  fi
  rc=$?; set -e
  fails=$(watch_state_get "$f" FAILS); fails=${fails:-0}; since=$(watch_state_get "$f" FAIL_SINCE)
  down=$(watch_state_get "$f" DOWN); lastok=$(watch_state_get "$f" LAST_OK)
  if [ "$rc" = 0 ]; then
    if [ "$down" = 1 ]; then
      watch_log "instance ${n:-default} recovered after $(fmt_dur $((now - ${since:-$now}))) (down since $(fmt_time "${since:-$now}"))"
      notify_once "up:${n:-default}:${since:-$now}" "instance ${n:-default} recovered after $(fmt_dur $((now - ${since:-$now}))) (down since $(fmt_time "${since:-$now}"))"
    fi
    fails=0; since=""; down=0; lastok=$now; reason=""
    [ "$QUIET" = 1 ] || echo "${n:-default}: ok"
  else
    if [ "$rc" = 124 ] || [ "$rc" = 137 ]; then reason="the test did not finish within ${t}s"
    else reason=$(printf '%s\n' "$out" | sed -n 's/^ *\[FAIL\] *//p' | head -1); reason=${reason:-$(printf '%s\n' "$out" | tail -1)}; fi
    fails=$((fails + 1)); [ -n "$since" ] || since=$now
    if [ "$down" != 1 ] && [ "$fails" -ge "${WATCH_FAILS:-3}" ]; then
      down=1
      watch_log "instance ${n:-default} down since $(fmt_time "$since"): $reason"
      notify_once "down:${n:-default}:$since" "instance ${n:-default} is DOWN since $(fmt_time "$since"): $reason"
    fi
    if [ "$QUIET" != 1 ]; then echo "${n:-default}: FAIL ($fails in a row$([ "$down" != 1 ] || echo ", down")): $reason"; fi
  fi
  reason=${reason//$'\n'/ }
  { echo "FAILS=$fails"; echo "FAIL_SINCE=$since"; echo "DOWN=${down:-0}"; echo "LAST_OK=$lastok"; echo "LAST_CHECK=$now"; echo "REASON=$reason"; } >"$f.new"
  chmod 0600 "$f.new"; mv -f "$f.new" "$f"
  watch_alerts "$d"
}
cmd_watch() {
  need_root
  [[ "${WATCH_FAILS:-3}" =~ ^[1-9][0-9]*$ ]] || die "--fails must be a whole number of 1 or more"
  local d
  case "$WATCH_ACT" in
    enable) watch_enable; return 0 ;;
    alerts) while IFS= read -r d; do [ -n "$d" ] && watch_alerts "$d"; done < <(live_instances); return 0 ;;
    disable) watch_disable; info "watch is off (hstun-ctl watch --enable turns it on again)"; return 0 ;;
    status)
      if watch_on; then info "watch is on ($SYSTEMD_DIR/$WATCH_UNIT.timer, every 5 minutes)"
        have_systemd && systemctl list-timers "$WATCH_UNIT.timer" --no-pager 2>/dev/null | head -2 || true
      else info "watch is off (hstun-ctl watch --enable)"; fi
      while IFS= read -r d; do
        [ -n "$d" ] || continue
        ( reset_conf; NAME=$(name_of "$d"); set_paths; printf '  %-10s %s\n' "${NAME:-default}" "$(watch_line)" )
      done < <(live_instances)
      return 0 ;;
  esac
  while IFS= read -r d; do [ -n "$d" ] && watch_one "$d"; done < <(live_instances)
  return 0
}


# ---------- Telegram notifications (optional): watch tells you about down, recovered, quota and expiring keys ----------
# /etc/hstun/notify.conf (0600): TELEGRAM_TOKEN= and TELEGRAM_CHAT_ID=. The token is read from a file (never an argument),
# never printed, and handed to curl through `--config -` so it is not in the process list. $ETC_BASE/hstun/notify.state
# remembers what was sent ("epoch<TAB>key") so each event is sent once. HSTUN_TELEGRAM_API replaces https://api.telegram.org (tests).
NOTIFY_SUB="" TG_TOKEN_FILE="" TG_CHAT=""
notify_conf() { echo "$ETC_BASE/hstun/notify.conf"; }
notify_state() { echo "$ETC_BASE/hstun/notify.state"; }
nconf_get() { sed -n "s/^$1=//p" "$(notify_conf)" 2>/dev/null | head -1 | tr -d "\"' "; }
notify_on() { [ -s "$(notify_conf)" ] && [ -n "$(nconf_get TELEGRAM_TOKEN)" ] && [ -n "$(nconf_get TELEGRAM_CHAT_ID)" ]; }
curl_quote() { local v=$1; v=${v//\\/\\\\}; v=${v//\"/\\\"}; v=${v//$'\n'/\\n}; printf '%s' "$v"; }
tg_send() { # TEXT: 0 when Telegram accepted it; the token never appears in output
  local tok chat api resp
  have curl || { warn "curl is needed for notifications"; return 1; }
  tok=$(nconf_get TELEGRAM_TOKEN); chat=$(nconf_get TELEGRAM_CHAT_ID); api=${HSTUN_TELEGRAM_API:-https://api.telegram.org}
  resp=$(curl -sS --max-time 15 --config - 2>&1 <<EOF || true
url = "$api/bot$tok/sendMessage"
data-urlencode = "chat_id=$chat"
data-urlencode = "text=$(curl_quote "hstun $(hostname -s 2>/dev/null || echo host): $1")"
EOF
)
  case "$resp" in *'"ok":true'*) return 0 ;; esac
  warn "Telegram did not accept the message: $(printf '%s' "${resp//$tok/<token>}" | head -c 200)"
  return 1
}
notify_once() { # KEY TEXT: send once per key (kept 60 days); a failed send is tried again next time
  notify_on || return 0
  local st now; st=$(notify_state); now=$(date +%s)
  if [ -f "$st" ] && awk -F'\t' -v k="$1" '$2 == k { f = 1 } END { exit !f }' "$st"; then return 0; fi
  tg_send "$2" || return 0
  { [ ! -f "$st" ] || awk -F'\t' -v c=$((now - 60 * 86400)) '$1 >= c' "$st"; printf '%s\t%s\n' "$now" "$1"; } >"$st.new" 2>/dev/null && chmod 0600 "$st.new" && mv -f "$st.new" "$st"
  return 0
}
watch_alerts() { # DIR: quota at 80% and 100%, a key that expires within 3 days (an exit with users only)
  notify_on || return 0
  local d=$1
  (
    reset_conf; NAME=$(name_of "$d"); set_paths; load_conf
    [ "$ROLE" = exit ] && [ -s "$ETC/users.tsv" ] || exit 0
    local inst=${NAME:-default} now id label created exp mbit q rs an eo um uid uname used quota seen xexp pend over pct e st
    now=$(date +%s); user_paths
    declare -A ures=()
    while IFS=$'\t' read -r id label created exp mbit q rs an eo um; do
      case "$id" in "" | \#*) continue ;; esac
      ures[$id]=${um:--}
      st=$(user_state "$id" "$(eff_exp "$exp" "$eo")")
      [ "$st" = active ] || continue
      e=$(eff_exp "$exp" "$eo")
      if [ "$e" != never ]; then
        e=$(date -u -d "$e" +%s 2>/dev/null || echo 0)
        if [ "$e" -gt "$now" ] && [ "$((e - now))" -le $((3 * 86400)) ]; then
          notify_once "expire3:$inst:$id:$e" "instance $inst: the key of $label expires in $(fmt_dur $((e - now))) ($(fmt_time "$e")); hstun-ctl user set $label --expires 90d extends it"
        fi
      fi
    done <"$ETC/users.tsv"
      # shellcheck disable=SC2034 # columns read only to keep the rest out of the last variable
    while IFS=$'\t' read -r uid uname used quota seen xexp pend over; do
      [ "${quota:-0}" -gt 0 ] 2>/dev/null || continue
      pct=$((used * 100 / quota))
      if [ "$pct" -ge 100 ]; then
        notify_once "quota100:$inst:$uid:$pend:${ures[$uid]:--}" "instance $inst: $uname used its whole data quota ($(fmt_bytes "$used") of $(fmt_bytes "$quota")); new connections are refused until the period resets (hstun-ctl user reset-usage $uname)"
      elif [ "$pct" -ge 80 ]; then
        notify_once "quota80:$inst:$uid:$pend:${ures[$uid]:--}" "instance $inst: $uname used $pct% of its data quota ($(fmt_bytes "$used") of $(fmt_bytes "$quota"))"
      fi
    done < <(usage_tsv)
  ) || true
}
cmd_notify() {
  need_root
  local conf tok chat
  conf=$(notify_conf)
  case "$NOTIFY_SUB" in
    set)
      [ -n "$TG_TOKEN_FILE" ] && [ -n "$TG_CHAT" ] || die "usage: hstun-ctl notify set --telegram-token-file FILE --chat-id N   (FILE can be - for stdin; the token is never taken from the command line)"
      if [ "$TG_TOKEN_FILE" = - ]; then tok=$(head -c 4096); else [ -r "$TG_TOKEN_FILE" ] || die "cannot read $TG_TOKEN_FILE"; tok=$(head -c 4096 "$TG_TOKEN_FILE"); fi
      tok=$(printf '%s' "$tok" | tr -d '[:space:]')
      [[ "$tok" =~ ^[0-9]{3,20}:[A-Za-z0-9_-]{20,100}$ ]] || die "the token file does not hold a Telegram bot token (123456:ABC...)"
      chat=${TG_CHAT//[[:space:]]/}
      [[ "$chat" =~ ^-?[0-9]{1,20}$ || "$chat" =~ ^@[A-Za-z0-9_]{4,64}$ ]] || die "--chat-id must be a number (negative for groups) or @channelname"
      install -d -m 0755 "$(dirname "$conf")"
      ( umask 077; printf '# Telegram notifications (hstun-ctl notify set); private\nTELEGRAM_TOKEN=%s\nTELEGRAM_CHAT_ID=%s\n' "$tok" "$chat" >"$conf.new" )
      chmod 0600 "$conf.new"; mv -f "$conf.new" "$conf"
      info "saved $conf (0600). Send a test: hstun-ctl notify test"
      ;;
    test)
      notify_on || die "notifications are off (hstun-ctl notify set --telegram-token-file F --chat-id N)"
      tg_send "test message" || die "the test message was not delivered"
      info "test message sent"
      ;;
    off)
      rm -f "$conf" "$(notify_state)"
      info "notifications off (token file and state removed)"
      ;;
    status | "")
      if notify_on; then info "notifications are on (Telegram chat $(nconf_get TELEGRAM_CHAT_ID), token set); sent: instance down and recovered, quota 80% and 100%, a key expiring within 3 days (hstun-ctl watch)"
      else info "notifications are off (hstun-ctl notify set --telegram-token-file F --chat-id N)"; fi
      ;;
    *) die "usage: hstun-ctl notify set --telegram-token-file F --chat-id N | test | off | status" ;;
  esac
}

# ---------- menu ----------
list_instances() { # config directory of every managed instance
  local d
  for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do [ -f "$d/install.conf" ] && echo "$d"; done
  return 0
}
have_role() { # true when a managed instance with this role exists
  local d
  while IFS= read -r d; do [ -n "$d" ] && grep -qs "^ROLE=$1\$" "$d/install.conf" && return 0; done < <(list_instances)
  return 1
}
name_of() { local n=${1##*/hstun}; echo "${n#-}"; }
instance_line() { # config directory: one status line
  (
    reset_conf; NAME=$(name_of "$1"); set_paths; load_conf
    local st="?" sess="" a unit
    unit=$(daemon_units | head -1)
    [ -n "$unit" ] && st=$(systemctl is-active "$unit" 2>/dev/null || true)
    if [ -n "$ADMIN_PORT" ]; then
      a=$(curl -s -m 1 "http://127.0.0.1:$ADMIN_PORT/stats" 2>/dev/null || true)
      # grep finds nothing when there is no session, and with pipefail that would end the whole menu
      [ -n "$a" ] && sess=$(printf '%s' "$a" | grep -o '"id":' | wc -l || true)
    fi
    local what=${MODE:-${CARRIER:-}}
    printf '  %-10s %-6s %-12s %-9s %s\n' "${NAME:-default}" "$ROLE" "$what" "${st:-?}" "${sess:+$sess session(s)}"
    local wl; wl=$(watch_line)
    case "$wl" in DOWN*) printf '%s\n' "${R}${B}             ${NAME:-default} is ${wl/DOWN/down}${N}" ;; esac
  )
}
update_banner() { # one red line when a newer release exists; cached for 6 hours, never waits long
  [ "${HSTUN_NO_UPDATE_CHECK:-0}" = 1 ] && return 0
  if [ -n "$(pinned_version)" ]; then printf '%s\n' "${D}  Pinned to $(pinned_version): update installs exactly that release.${N}"; return 0; fi
  have jq || return 0
  local cache="$ETC_BASE/.hstun-latest" latest="" cur
  if [ -f "$cache" ] && [ -n "$(find "$cache" -mmin -360 2>/dev/null)" ]; then latest=$(cat "$cache" 2>/dev/null || true)
  else
    latest=$(latest_version 2>/dev/null || true)
    if [ -n "$latest" ]; then printf '%s\n' "$latest" >"$cache" 2>/dev/null || true; fi
  fi
  cur=$("$BIN_DIR/hstun" version 2>/dev/null | sed 's/^hstun //' || true); cur=${cur:-$INSTALLER_VERSION}
  if [ -n "$latest" ] && [ "$latest" != "$cur" ] && [ "$(printf '%s\n%s\n' "$cur" "$latest" | sort -V | tail -1)" = "$latest" ]; then
    printf '%s\n' "${R}${B}  A newer release is available: $latest (installed: $cur). Choose Update.${N}"
  fi
}
has_unmanaged() { # true when an hstun unit exists whose config directory is not managed yet
  local line cfg
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    cfg=${line##*|}
    [ -f "${cfg%/*}/install.conf" ] || return 0
  done < <(adopt_candidates)
  return 1
}
pick_instance() { # [role]: sets NAME to the instance to act on (asks when there are several)
  local want=${1:-} d r dirs=() i c
  while IFS= read -r d; do
    [ -n "$d" ] || continue
    if [ -n "$want" ]; then r=$(sed -n 's/^ROLE=//p' "$d/install.conf" | head -1); [ "$r" = "$want" ] || continue; fi
    dirs+=("$d")
  done < <(list_instances)
  case ${#dirs[@]} in
    0) warn "no ${want:+$want }instance is installed"; return 1 ;;
    1) NAME=$(name_of "${dirs[0]}") ;;
    *) echo "Which instance?"
       for i in "${!dirs[@]}"; do printf '  %d) %s\n' $((i + 1)) "$(name_of "${dirs[$i]}" | sed 's/^$/default/')"; done
       c=""; ask c "Choose" 1
       case "$c" in *[!0-9]* | "") die "choose a number" ;; esac
       [ "$c" -ge 1 ] && [ "$c" -le "${#dirs[@]}" ] || die "choose a number from the list"
       NAME=$(name_of "${dirs[$((c - 1))]}") ;;
  esac
  set_paths
}
act_status() { local d; while IFS= read -r d; do reset_conf; NAME=$(name_of "$d"); set_paths; cmd_status; echo; done < <(list_instances); }
act_pair() { pick_instance exit && { need_installed; echo "Send this one command to the entry host. It contains the secret, so use a private channel:"; echo; echo "  hstun-ctl entry --join '$(make_join secret)'"; }; }
act_logs() { pick_instance && { FOLLOW=1; echo "Live log. Press Ctrl+C to return to the menu."; cmd_logs; }; }
act_pin() { local v=""; ask v "Version to pin (for example 0.4.0; empty = follow the latest release)" "" opt; FINISH=0; if [ -z "$v" ]; then FINISH=1; fi; FILE=$v; cmd_pin; }
act_rotate() {
  pick_instance || return 0
  local role; role=$(sed -n 's/^ROLE=//p' "$ETC/install.conf" | head -1)
  if [ "$role" = entry ]; then ask JOIN "Paste the new pair code printed by the exit's rotate-secret" ""; fi
  cmd_rotate_secret
}
act_test() { pick_instance && cmd_test; }
act_doctor() { pick_instance && cmd_doctor; }
act_edit() { pick_instance && cmd_edit; }
act_rollback() { pick_instance && cmd_rollback; }
act_restore() { local f=""; ask f "Backup file" ""; FILE=$f; if confirm "Only check the backup, change nothing?" y; then FILE_TEST=1; fi; cmd_restore; }
act_restart() { pick_instance && cmd_restart; }
act_update() { local n; n=$(list_instances | wc -l); [ "$n" -gt 1 ] && ALL=1; pick_instance || return 0; cmd_update; }
act_uninstall() { pick_instance || return 0; confirm "Also delete its configuration, secret and certificate?" n && PURGE=1; cmd_uninstall; }
act_user_add() {
  pick_instance exit || return 0
  USER_SUB=add; USER_LABEL=""; EXPIRES=""; USER_MBIT=""
  ask USER_LABEL "Name for this user (for your list, for example ali-phone)" ""
  ask EXPIRES "Valid for (30d, 90d, a date YYYY-MM-DD; empty = no end)" "" opt
  ask USER_MBIT "Speed limit in Mbit/s (empty = the exit's limit)" "" opt
  cmd_user
}
act_users() {
  pick_instance exit || return 0
  USER_SUB=list; cmd_user
  local r=""; ask r "Revoke a user? Name or id (empty = no)" "" opt
  [ -z "$r" ] || { USER_SUB=revoke; USER_LABEL=$r; cmd_user; }
}
act_install_exit() { NAME=""; set_paths; install_exit; }
act_install_entry() { NAME=""; set_paths; install_entry; }
act_install_more() {
  local role="" nm=""
  echo "  1) another exit   2) another entry"; ask role "Choose" 1
  ask nm "Name for the new instance (letters and digits)" ""
  case "$nm" in *[!A-Za-z0-9_]* | "") die "the name must be letters, digits or underscore" ;; esac
  NAME=$nm; set_paths
  [ -f "$ETC/install.conf" ] && die "an instance named $nm already exists"
  case "$role" in 1) install_exit ;; 2) install_entry ;; *) die "choose 1 or 2" ;; esac
}
run_action() { # one menu action in a subshell: a failure returns to the menu, a failed first install is still rolled back
  # shellcheck disable=SC2064  # EXIT_TRAP is a single-quoted body, expanded when the trap fires
  ( set -e; trap "$EXIT_TRAP" EXIT; trap 'exit 130' INT; trap 'exit 143' TERM HUP; "$@" )
}
menu() {
  [ -n "$TTY" ] || die "no terminal; run: install.sh help"
  trap ':' INT # Ctrl+C stops a live log and returns here instead of leaving the script
  local c i d insts labels actions hints
  while true; do
    reset_conf; NAME=""; set_paths; SKIP_LOAD=""; FOLLOW=0; ALL=0; PURGE=0; FINISH=0; FILE=""; JOIN=""; JOIN_SECRET=""
    insts=$(list_instances)
    labels=(); actions=(); hints=()
    echo
    echo "${B}hstun $INSTALLER_VERSION${N}  (outside host = exit, restricted host = entry)"
    update_banner
    if [ -n "$insts" ]; then
      echo "Installed on this host:"
      while IFS= read -r d; do instance_line "$d"; done <<<"$insts"
      watch_on || echo "  watch: off (hstun-ctl watch --enable: a warning in the journal when an instance stays down)"
      echo
      labels+=("Status"); actions+=(act_status); hints+=("units, versions, sessions")
      labels+=("Test the tunnel"); actions+=(act_test); hints+=("end-to-end check: is traffic really passing?")
      labels+=("Check for problems"); actions+=(act_doctor); hints+=("ports, firewall, certificate, DNS, clock, configuration")
      if have_role exit; then
        labels+=("Show the pair code"); actions+=(act_pair); hints+=("the one command that connects an entry to this exit")
        labels+=("Add a device user"); actions+=(act_user_add); hints+=("own key, pair code and QR for one person's phone or PC app")
        labels+=("Users"); actions+=(act_users); hints+=("list the device users, revoke one")
      fi
      labels+=("Live log"); actions+=(act_logs); hints+=("follow the journal, Ctrl+C returns here")
      labels+=("Settings"); actions+=(act_edit); hints+=("change port, domain, target...; undone automatically if it breaks")
      labels+=("Restart"); actions+=(act_restart); hints+=("restart the tunnel service")
      labels+=("Update"); actions+=(act_update); hints+=("latest release; nothing happens when you are current")
      labels+=("Pin a version"); actions+=(act_pin); hints+=("keep every host on one release; update installs exactly it")
      labels+=("Roll back the last update"); actions+=(act_rollback); hints+=("go back to the previous binary")
      labels+=("Rotate the secret"); actions+=(act_rotate); hints+=("new secret without downtime: exit first, then each entry")
      labels+=("Backup"); actions+=(cmd_backup); hints+=("one private archive with settings, secrets and certificates")
      labels+=("Restore a backup"); actions+=(act_restore); hints+=("check a backup first, then restore it")
      labels+=("Install another instance"); actions+=(act_install_more); hints+=("a second exit or entry on this host")
      labels+=("Uninstall"); actions+=(act_uninstall); hints+=("remove an instance (you can keep its settings)")
    else
      labels+=("Install an exit"); actions+=(act_install_exit); hints+=("the outside host: receives the traffic and passes it to your proxy")
      labels+=("Install an entry"); actions+=(act_install_entry); hints+=("the restricted host: your users connect here")
    fi
    if [ -n "$(orphan_dirs)" ]; then
      echo "${Y}Leftovers of an unfinished install: $(orphan_dirs | tr '\n' ' ')${N}"
      labels+=("Remove leftovers"); actions+=(cmd_clean); hints+=("files of an install that stopped half-way; a private backup is kept")
    fi
    if has_unmanaged; then labels+=("Adopt hand-installed units"); actions+=(cmd_adopt); hints+=("manage the hstun services you set up by hand"); fi
    for i in "${!labels[@]}"; do printf '  %d) %-28s %s\n' $((i + 1)) "${labels[$i]}" "${D}${hints[$i]}${N}"; done
    echo "  0) Exit"
    c=""; read -r -p "Choose: " c <&9 || exit 0
    case "$c" in 0 | q | "") exit 0 ;; esac
    case "$c" in *[!0-9]*) warn "choose a number"; continue ;; esac
    if [ "$c" -ge 1 ] && [ "$c" -le "${#labels[@]}" ]; then
      local rc=0
      set +e; run_action "${actions[$((c - 1))]}"; rc=$?; set -e
      [ "$rc" = 0 ] || warn "that action stopped with an error (see above)"
      read -r -p "Press Enter to return to the menu " c <&9 || exit 0
    else warn "choose a number from the list"; fi
  done
}

usage() {
  cat <<EOF
hstun installer/manager $INSTALLER_VERSION

  install.sh                          menu
  install.sh exit  [flags]            install the server side
  install.sh entry [flags]            install the client side
  install.sh adopt [--dry-run] [--unit U]   register hand-installed hstun units (writes one small file per instance, changes nothing else)
  hstun-ctl status|test|doctor|logs|restart|edit|update|rollback|show-join|show-secret|backup|restore|user|path|scan-edges|watch|notify|decoy|uninstall|clean|forget|version   (installed by the first run)
    test       end-to-end check of the tunnel         doctor [--clean]   checks of this host, certificate, DNS, firewall, then test
    edit       change settings, undone if the tunnel does not come back
    clean      remove leftovers of an install that stopped half-way (backs them up first)
    rollback   go back to the previous binary          backup FILE / restore FILE [--test]   all instances in one private archive
    rotate-secret [--finish | --join CODE]   new secret without downtime (exit starts, entries follow, exit finishes)
    pin VERSION | pin --clear   make update install exactly one release (keep every host on the same one)
    decoy regenerate [--kind blog|docs|portfolio|smallbiz] [--seed S] [--force]   (exit) write the generated decoy again (newer articles; --seed S for another look), old one kept as .prev; only sites hstun-ctl made unless --force
    sub show|refresh|paths|edges|scan   (entry installed with --subscription) servers, active path and why it switched, edges and how they were verified, last report; refresh fetches the subscription now, scan looks for Cloudflare edges now
    scan-edges [IP | CIDR | A.B.C.D-N ...] [--tries N]   (entry) rank edge IPs for --connect from this host; changes nothing
    user add NAME [--expires 30d|YYYY-MM-DD] [--mbit N] [--quota 50GB --reset daily|weekly|monthly [--anchor DATE]] [--connect IP:443,...] | user list | user revoke NAME
    user set NAME [--quota 50GB|none] [--reset P] [--anchor DATE] [--expires 30d|never] | user usage [NAME] [--json] | user reset-usage NAME
               per-user data quota and byte counters (docs/operations.md); notify set --telegram-token-file F --chat-id N | notify test|off|status
               one key and pair code (and QR) per person for the device apps; revoking takes effect in seconds
               (also on an adopted exit: its server.toml gets targeted edits, checked and undone if anything fails)
    user add NAME --lines | user lines NAME [--path P[,P]] [--carrier ws|http|chunk] [--label TEXT] [--json]
               one hstun:// line per public path and carrier for one user, with the user's existing key (private; docs/share-paths.md)
    path list | add ID HOST:PORT [--carriers ws,http,chunk] [--connect IP:PORT,...] [--tls system|spki] [--label TEXT] [--ech cloudflare] | set ID --ech cloudflare|off | remove ID | reset
               the public paths of this exit (a CDN hostname, a second port, ...) that user lines lists; saved in install.conf, no restart
    watch [--fails N] [--quiet] | watch --enable | --disable | --status
               test every instance (the timer does it every 5 min); after N (3) failures in a row one warning in the
               journal (journalctl -t hstun-watch), one line when it recovers; the first install turns it on (--no-watch)

Common:    --name NAME   --yes   --version X.Y.Z   --repo OWNER/REPO   --no-firewall
Exit:      --socks-exit (let device apps reach any public destination; user add turns it on)
           --udp off|dns|on (UDP through the SOCKS exit: dns = port 53 only, the default; on = calls and games too)
           --mode nginx|direct|cloudflared   --forward-target HOST:PORT   --port N   --domain D
           --cert FILE --key FILE | --acme [--email E]   --allow-from CIDR[,CIDR]   --decoy-dir DIR   --public-addr ADDR   --backend-port N
           --decoy-kind blog|docs|portfolio|smallbiz (the generated decoy site; default: picked per host)
           --clean (nginx on 443: unknown names get the decoy with a self-made certificate, port 80 redirects, HSTS; docs/clean-exit.md)
Entry:     --subscription URL [--forward LISTEN=NAME ...] (an agent: it reads the subscription, runs the best path, fails over; see docs/agent.md)
           --join STRING   --server HOST:PORT   --carrier ws|http|chunk|auto   --ws-path P   --http-path P
           (through a CDN from Iran only chunk works: the path cuts every connection after a few tens of KB)
           --secret-file FILE | --secret-from USER@HOST[:SSHPORT]   --tls-verify system|spki   --spki HEX
           --tls-fingerprint chrome|chrome_nopq|firefox|safari|ios|android|go (ClientHello the entry sends; default chrome)
           --tls-fragment off|tcp (split the first TLS packet, defeats filters that read only the first packet)
           --session-age auto|off|30m (replace carrier sessions on a timer; entry, needs --conns 2 or more)
           --padding off|light|strong (random filler on small records; both ends; default light)
           --min-protocol 2|3 (exit: refuse protocol 2 hellos once every client is 0.10 or later; entry: never fall back to 2; default 2)
           --connect IP:PORT[,IP:PORT...] (several are scored and failed over)   --sni NAME   --forward-listen ADDR:PORT   --forward-name NAME   --conns N
           --chunk-parallel N   --chunk-reuse on|off (chunk: several requests per connection under a byte budget; default on)   --socks ADDR:PORT
Limits:    --max-mbit N (exit: megabits per second per key, each direction)   --max-new-streams N (exit: new streams per second per key)
           --drain-timeout 10s (both: how long a stopping service lets connections in flight finish)
Install:   --no-watch (do not turn on the down-alert timer on the first install)   --reconfigure (change an installed instance)   --reinstall (new certificate, secret, paths)   --new-cert   --customize (entry: ask the advanced questions)
Test:      test --matrix [--quick]   (entry) try every carrier x TLS fingerprint with echo sizes, an idle gap, a soak, speeds
           and a voice-like UDP echo (the calls column: ok, poor or no; calls need udp = on at the exit)
Manage:    --force (update even when current)   --purge (uninstall)   --all (update)   -f (logs)   --dry-run (update, adopt: show what would change)   --unit NAME (adopt)   --file FILE, --test (backup/restore)   --ipv6 / --no-ipv6 (exit listens on IPv6 too; default: detected)   --no-secret (show-join)

Panel:     hstun-ctl panel help   (the panel for exits: nodes, inbounds, users, quotas, web page, subscriptions)
           hstun-ctl node-agent help   (on every host with exits, so the panel can reach them)

Environment: GITHUB_TOKEN (private repository), HSTUN_REPO, HSTUN_VERSION, HSTUN_TARBALL=FILE (offline), HSTUN_BUILD=1 (build from source).
EOF
}

# ---------- the panel and the node agent (hstun panel, hstun node-agent) ----------
# Two more services of the same binary: `hstun panel serve` (the panel for hstun exits, its web page and the subscription server, one per
# host that you manage from) and `hstun node-agent serve` (on every host with exits, so the panel can reach them). Both are managed with
# hstun-ctl panel ... and hstun-ctl node-agent ...; their flags are their own and are not read by the exit/entry parser above.
panel_paths() {
  PANEL_ETC="${HSTUN_PANEL_ETC:-$ETC_BASE/hstun-panel}"
  PANEL_DATA="${HSTUN_PANEL_DATA:-$STATE_BASE/hstun-panel}"
  PANEL_UNIT="hstun-panel.service"; PANEL_ASN_UNIT="hstun-panel-asn.service"; PANEL_ASN_TIMER="hstun-panel-asn.timer"
  AGENT_ETC="${HSTUN_AGENT_ETC:-$ETC_BASE/hstun-node-agent}"; AGENT_UNIT="hstun-node-agent.service"
  PANEL_USER="${HSTUN_PANEL_USER:-hstunpanel}"
  [ ! -f "$PANEL_ETC/service-user" ] || PANEL_USER=$(cat "$PANEL_ETC/service-user")
  PANEL_RW_EXTRA=""
  [ ! -f "$PANEL_ETC/rw-extra" ] || PANEL_RW_EXTRA=$(cat "$PANEL_ETC/rw-extra") # a data directory outside the state directory (taken over from hsub)
}
# write_atomic DEST MODE OWNER: stdin to DEST through a private temp file in the same directory, then a rename (a symlink at DEST is
# replaced, never followed; the directory may belong to the service account, so root must not write through anything it finds there)
write_atomic() {
  local dest=$1 mode=$2 owner=$3 dir tmp
  dir=$(dirname "$dest")
  [ ! -L "$dir" ] || die "$dir is a symlink: not writing into it"
  tmp=$(umask 077; mktemp "$dir/.new.XXXXXX") || die "cannot write into $dir"
  cat >"$tmp"
  chmod "$mode" "$tmp"
  [ -z "$owner" ] || own "$owner" "$tmp"
  mv -f "$tmp" "$dest"
}

panel_get() { sed -n "s/^$1[[:space:]]*=[[:space:]]*\"\(.*\)\"[[:space:]]*\(#.*\)\{0,1\}\$/\1/p" "$PANEL_ETC/panel.toml" | head -1; }
# the first key in the [panel] table (the web panel), for the commands that change it
panel_table_get() { awk -v key="$1" '/^\[/ { inp = ($0 == "[panel]") } inp && $0 ~ "^" key "[ \t]*=" { sub(/^[^=]*=[ \t]*/, ""); gsub(/"/, ""); print; exit }' "$PANEL_ETC/panel.toml"; }

render_panel_config() { # LISTEN PUBLIC_BASE TRUST_PROXY
  local base_path; base_path=$(rand_hex 8)
  write_atomic "$PANEL_ETC/panel.toml" 0640 "root:$PANEL_USER" <<EOT
# hstun panel configuration (written by hstun-ctl panel install). Reference: $SHARE_DIR/deploy/panel/panel.example.toml
listen = "$1"
base_path = "$base_path"
public_base = "$2"
users_file = "$PANEL_ETC/users.json"
notify_file = "$PANEL_ETC/notify.conf"
settings_file = "$PANEL_ETC/settings.json"
trust_proxy = $3
data_dir = "$PANEL_DATA"
reports = true
report_days = 30
report_max_mb = 200
default_title = "hstun"
default_interval = 12
reconcile_interval = "30s"

[rate]
per_minute = 60
burst = 20

[decoy]
min_delay_ms = 20
max_delay_ms = 200

# The web panel (hstun-ctl panel web enable). It has its own listener and a secret path prefix.
[panel]
enabled = false
listen = "127.0.0.1:18481"
base_path = "$(rand_hex 8)"
auth_file = "$PANEL_ETC/panel-auth.json"
EOT
}

hardening_lines() { # the common hardening of the panel's units
  cat <<EOT
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectControlGroups=true
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectClock=true
ProtectHostname=true
ProcSubset=pid
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources
UMask=0077
EOT
}

render_panel_units() {
  {
    cat <<EOT
[Unit]
Description=hstun panel (nodes, inbounds, users, the web page and the subscription server)
After=network-online.target
Wants=network-online.target

[Service]
User=$PANEL_USER
Group=$PANEL_USER
ExecStart=$BIN_DIR/hstun panel serve -config $PANEL_ETC/panel.toml
ExecReload=/bin/kill -HUP \$MAINPID
Restart=always
RestartSec=3
LimitNOFILE=4096
MemoryMax=256M
TasksMax=512
EOT
    hardening_lines
    cat <<EOT
StateDirectory=hstun-panel
StateDirectoryMode=0700
ReadWritePaths=$PANEL_ETC${PANEL_RW_EXTRA:+ $PANEL_RW_EXTRA}

[Install]
WantedBy=multi-user.target
EOT
  } >"$SYSTEMD_DIR/$PANEL_UNIT"
  {
    cat <<EOT
[Unit]
Description=hstun panel: refresh the IP-to-ASN table
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=$PANEL_USER
Group=$PANEL_USER
ExecStart=$BIN_DIR/hstun panel asn-update -config $PANEL_ETC/panel.toml
EOT
    hardening_lines
    cat <<EOT
StateDirectory=hstun-panel
StateDirectoryMode=0700
EOT
  } >"$SYSTEMD_DIR/$PANEL_ASN_UNIT"
  cat >"$SYSTEMD_DIR/$PANEL_ASN_TIMER" <<EOT
[Unit]
Description=hstun panel: weekly IP-to-ASN table refresh

[Timer]
OnCalendar=weekly
RandomizedDelaySec=6h
Persistent=true

[Install]
WantedBy=timers.target
EOT
}

render_agent_unit() {
  {
    cat <<EOT
[Unit]
Description=hstun node agent (the hstun exits of this host, for the panel)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=$BIN_DIR/hstun node-agent serve -config $AGENT_ETC/agent.toml
Restart=always
RestartSec=3
LimitNOFILE=4096
MemoryMax=256M
TasksMax=256
NoNewPrivileges=true
ProtectHome=true
PrivateTmp=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
RestrictNamespaces=true
RestrictRealtime=true
RestrictSUIDSGID=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
LockPersonality=true
UMask=0077

[Install]
WantedBy=multi-user.target
EOT
  } >"$SYSTEMD_DIR/$AGENT_UNIT"
}

panel_health() { # the subscription listener answers a plain 404 on any other path
  local listen code
  listen=$(panel_get listen)
  have curl || return 0
  for _ in 1 2 3 4 5 6; do
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 "http://$listen/health-probe" 2>/dev/null || true)
    [ "$code" = 404 ] && return 0
    sleep 1
  done
  return 1
}
agent_health() { # the unit stays active for a moment
  have_systemd || return 0
  local t
  for t in 1 2 3 4 5 6 7 8 9 10; do
    if systemctl is-active --quiet "$AGENT_UNIT"; then sleep 1; systemctl is-active --quiet "$AGENT_UNIT" && return 0; fi
    sleep 1
  done
  return 1
}

# Runs `hstun panel ARGS -config panel.toml` as the service user, so the users file stays owned by it.
run_panel() {
  local bin="$BIN_DIR/hstun"
  [ -x "$bin" ] || die "hstun is not installed ($bin): hstun-ctl panel install"
  [ -f "$PANEL_ETC/panel.toml" ] || die "the panel is not installed (no $PANEL_ETC/panel.toml): hstun-ctl panel install"
  if [ "$TEST" = 1 ] || [ "$(id -un)" = "$PANEL_USER" ]; then
    "$bin" panel "$@" -config "$PANEL_ETC/panel.toml"
  elif is_root; then
    have runuser || die "runuser not found (util-linux); run as $PANEL_USER yourself"
    runuser -u "$PANEL_USER" -- "$bin" panel "$@" -config "$PANEL_ETC/panel.toml"
  else
    die "run as root (or as the $PANEL_USER user)"
  fi
}

# restart_aux_units: after a new binary was installed, restart the panel and the node agent when they exist; 1 when one does not come back
# refresh_unit_files: the units of the panel and the agent are generated; a new release may harden them, so they are rendered again and
# replaced when they differ (a unit you edited by hand is replaced too: the generated ones are not meant to be edited)
refresh_unit_files() {
  local changed=0 t
  t=$(mktemp -d)
  if [ -f "$SYSTEMD_DIR/$PANEL_UNIT" ]; then
    cp "$SYSTEMD_DIR/$PANEL_UNIT" "$SYSTEMD_DIR/$PANEL_ASN_UNIT" "$SYSTEMD_DIR/$PANEL_ASN_TIMER" "$t/" 2>/dev/null || true
    render_panel_units
    for f in "$PANEL_UNIT" "$PANEL_ASN_UNIT" "$PANEL_ASN_TIMER"; do cmp -s "$t/$f" "$SYSTEMD_DIR/$f" || changed=1; done
  fi
  if [ -f "$SYSTEMD_DIR/$AGENT_UNIT" ]; then
    cp "$SYSTEMD_DIR/$AGENT_UNIT" "$t/" 2>/dev/null || true
    render_agent_unit
    cmp -s "$t/$AGENT_UNIT" "$SYSTEMD_DIR/$AGENT_UNIT" || changed=1
  fi
  rm -rf "$t"
  if [ "$changed" = 1 ]; then info "the panel and agent units were regenerated for this release"; sysd daemon-reload; fi
}

restart_aux_units() {
  panel_paths
  refresh_unit_files
  local ok=0
  if [ -f "$SYSTEMD_DIR/$PANEL_UNIT" ]; then
    sysd restart "$PANEL_UNIT"
    if have_systemd && ! panel_health; then warn "the panel did not come back with the new binary"; ok=1; fi
  fi
  if [ -f "$SYSTEMD_DIR/$AGENT_UNIT" ]; then
    sysd restart "$AGENT_UNIT"
    if ! agent_health; then warn "the node agent did not come back with the new binary"; ok=1; fi
  fi
  return $ok
}

# update on a host that may also have exits: with exits it is the whole update (all instances, then the panel and the agent), so the exits
# never keep running an older binary than the file on disk; without exits it is the binary and the two services
update_host() {
  local d
  for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do
    if [ -f "$d/install.conf" ]; then NAME=$(name_of "$d"); ALL=1; set_paths; cmd_update; return; fi
  done
  aux_update
}

# update the binary alone, for a host that has a panel or an agent but no exit (hstun-ctl update needs an exit instance)
aux_update() {
  need_root; panel_paths
  [ -f "$PANEL_ETC/panel.toml" ] || [ -f "$AGENT_ETC/agent.toml" ] || die "neither the panel nor the node agent is installed here"
  local old; old=$("$BIN_DIR/hstun" version 2>/dev/null || echo unknown)
  fetch_release
  install_files
  if ! restart_aux_units; then
    [ -f "$BIN_DIR/hstun.prev" ] && put_file "$BIN_DIR/hstun.prev" "$BIN_DIR/hstun"
    restart_aux_units || true
    die "the new version did not come up; the previous binary ($old) is back"
  fi
  info "updated: $old -> $("$BIN_DIR/hstun" version)"
}

ensure_hstun_binary() { # the panel and the agent run the one hstun binary: download it when this host has none, or an older one that has no panel
  if [ -x "$BIN_DIR/hstun" ] && [ -z "${HSTUN_TARBALL:-}" ] && [ -z "$WANT_VERSION" ] &&
    "$BIN_DIR/hstun" panel help >/dev/null 2>&1 && "$BIN_DIR/hstun" node-agent help >/dev/null 2>&1; then return 0; fi
  [ ! -x "$BIN_DIR/hstun" ] || info "the hstun here ($("$BIN_DIR/hstun" version 2>/dev/null | sed 's/^hstun //')) has no panel or node agent: fetching the newest release"
  fetch_release
  install_files
  local d
  for d in "$ETC_BASE"/hstun "$ETC_BASE"/hstun-*; do
    [ -f "$d/install.conf" ] || continue
    info "the exits on this host keep running their old binary until: hstun-ctl update --all"; break
  done
}

panel_install() {
  local listen="127.0.0.1:18480" public="" trust=false force=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --public-base) public=${2:?--public-base needs a URL}; shift 2 ;;
      --listen) listen=${2:?--listen needs host:port}; shift 2 ;;
      --trust-proxy) trust=true; shift ;;
      --trust-proxy=cloudflared) trust='"cloudflared"'; shift ;;
      --version) WANT_VERSION=${2:?--version needs a number}; shift 2 ;;
      --force-config) force=1; shift ;;
      *) die "panel install: unknown flag $1" ;;
    esac
  done
  need_root; panel_paths
  ensure_cmds openssl:openssl
  ensure_hstun_binary
  if [ "$TEST" != 1 ] && ! id "$PANEL_USER" >/dev/null 2>&1; then
    useradd --system --home-dir /nonexistent --no-create-home --shell /usr/sbin/nologin "$PANEL_USER"
    info "created system user $PANEL_USER"
  fi
  [ ! -f "$PANEL_ETC/install.conf" ] || die "$PANEL_ETC is an hstun exit or entry instance named panel (hstun-ctl --name panel): the panel needs that directory, rename the instance first"
  install -d -m 0750 "$PANEL_ETC"
  own "$PANEL_USER:$PANEL_USER" "$PANEL_ETC" # the commands run as this account and replace users.json atomically
  if [ -f "$PANEL_ETC/panel.toml" ] && [ "$force" != 1 ]; then
    info "keeping the existing $PANEL_ETC/panel.toml (--force-config rewrites it; the base_path would change and every subscription URL with it)"
    if [ -n "$public" ] && [ "$public" != "$(panel_get public_base)" ]; then
      set_top_key public_base "\"$public\""
      info "public_base is now $public (restart the panel: hstun-ctl panel restart)"
    fi
  else
    if [ -f "$PANEL_ETC/panel.toml" ]; then
      ( umask 077; cp -p "$PANEL_ETC/panel.toml" "$PANEL_ETC/panel.toml.bak-$(date +%Y%m%d-%H%M%S)" )
      warn "the old config is kept as $PANEL_ETC/panel.toml.bak-*; every subscription URL changes with the new base_path"
    fi
    render_panel_config "$listen" "$public" "$trust"
    info "wrote $PANEL_ETC/panel.toml (base_path $(panel_get base_path))"
  fi
  if [ ! -f "$PANEL_ETC/users.json" ]; then
    printf '{"users":[]}\n' | write_atomic "$PANEL_ETC/users.json" 0600 "$PANEL_USER:$PANEL_USER"
  fi
  "$BIN_DIR/hstun" panel check -config "$PANEL_ETC/panel.toml" >/dev/null || die "the config does not pass: hstun panel check -config $PANEL_ETC/panel.toml"
  render_panel_units
  sysd daemon-reload
  sysd enable --now "$PANEL_UNIT"
  sysd enable --now "$PANEL_ASN_TIMER"
  sysd start --no-block "$PANEL_ASN_UNIT" || true # first download of the table; the weekly timer keeps it fresh
  if have_systemd; then panel_health || warn "the service did not answer on $(panel_get listen); see: hstun-ctl panel logs"; fi
  info "installed. Next:"
  cat <<EOT

  1. Put TLS in front of the subscription address: examples in $SHARE_DIR/deploy/panel (nginx.example.conf, cloudflared.example.yml).
     The proxied path prefix is /$(panel_get base_path)/
  2. Set public_base in $PANEL_ETC/panel.toml (the https:// address users reach), then: hstun-ctl panel restart
  3. Add a node: on each host with hstun exits run  hstun-ctl node-agent install --listen HOST:PORT  and give the join string here:
                 hstun-ctl panel node add NAME --join -
  4. Add a user:   hstun-ctl panel user add NAME --attach NODE/INBOUND --total 200GB   (hstun-ctl panel inbound list shows the inbounds)
  5. Print its URL: hstun-ctl panel user show NAME --url   (the URL is the user's secret: send it privately)
  6. A web page instead? hstun-ctl panel web enable --listen <private address>:18481, then hstun-ctl panel web set-password --random

EOT
}

# set_panel_key KEY VALUE: set a key in the [panel] table of panel.toml (the table is added when missing)
set_panel_key() {
  local key=$1 val=$2 tmp
  tmp=$(mktemp)
  awk -v key="$key" -v val="$val" '
    /^\[/ { if (inpanel && !done) { print key " = " val; done = 1 } inpanel = ($0 ~ /^\[panel\][ \t]*(#.*)?$/); seen = seen || inpanel }
    inpanel && $0 ~ "^" key "[ \t]*=" { print key " = " val; done = 1; next }
    { print }
    END { if (!seen) { print ""; print "[panel]"; print key " = " val } else if (inpanel && !done) print key " = " val }
  ' "$PANEL_ETC/panel.toml" >"$tmp"
  write_atomic "$PANEL_ETC/panel.toml" 0640 "root:$PANEL_USER" <"$tmp"; rm -f "$tmp"
}
panel_has_key() { awk -v key="$1" '/^\[/ { inp = ($0 ~ /^\[panel\][ \t]*(#.*)?$/) } inp && $0 ~ "^" key "[ \t]*=" { f = 1 } END { exit f ? 0 : 1 }' "$PANEL_ETC/panel.toml"; }
# set_top_key KEY VALUE: set a key above the first table of panel.toml
set_top_key() {
  local key=$1 val=$2 tmp
  tmp=$(mktemp)
  awk -v key="$key" -v val="$val" '
    /^\[/ { if (!done) { print key " = " val; done = 1 } intable = 1 }
    !intable && $0 ~ "^" key "[ \t]*=" { print key " = " val; done = 1; next }
    { print }
    END { if (!done) print key " = " val }
  ' "$PANEL_ETC/panel.toml" >"$tmp"
  write_atomic "$PANEL_ETC/panel.toml" 0640 "root:$PANEL_USER" <"$tmp"; rm -f "$tmp"
}

# panel_edit_config CMD...: run the commands that edit panel.toml, check the result as the service account, restart and wait for the panel;
# when any of that fails, the old file is put back and the panel restarted with it
panel_edit_config() {
  local bak ok=1
  bak="$PANEL_ETC/panel.toml.bak-$(date +%Y%m%d-%H%M%S)"
  cp -p "$PANEL_ETC/panel.toml" "$bak"
  "$@"
  if ! run_panel check >/dev/null 2>"$bak.err"; then warn "the new configuration is refused: $(tail -1 "$bak.err")"; ok=0; fi
  rm -f "$bak.err"
  if [ "$ok" = 1 ]; then
    sysd restart "$PANEL_UNIT"
    if have_systemd && ! panel_health; then warn "the panel did not answer on $(panel_get listen) with the new configuration"; ok=0; fi
  fi
  if [ "$ok" = 0 ]; then
    write_atomic "$PANEL_ETC/panel.toml" 0640 "root:$PANEL_USER" <"$bak"
    sysd restart "$PANEL_UNIT"
    die "nothing was changed: the previous configuration is back (a copy of it: $bak)"
  fi
  rm -f "$bak"
}

panel_web() {
  local sub=${1:-help}
  [ $# -eq 0 ] || shift
  case "$sub" in
    enable)
      local listen="" cert="" key=""
      while [ $# -gt 0 ]; do
        case "$1" in
          --listen) listen=${2:?--listen needs HOST:PORT}; shift 2 ;;
          --tls-cert) cert=${2:?--tls-cert needs a file}; shift 2 ;;
          --tls-key) key=${2:?--tls-key needs a file}; shift 2 ;;
          *) die "panel web enable: unknown flag $1" ;;
        esac
      done
      need_root
      [ -f "$PANEL_ETC/panel.toml" ] || die "the panel is not installed (no $PANEL_ETC/panel.toml): hstun-ctl panel install"
      [ -z "$cert$key" ] || { [ -n "$cert" ] && [ -n "$key" ]; } || die "--tls-cert and --tls-key go together"
      web_enable_edits() {
        panel_has_key base_path || set_panel_key base_path "\"$(rand_hex 8)\""
        panel_has_key auth_file || set_panel_key auth_file "\"$PANEL_ETC/panel-auth.json\""
        [ -z "$listen" ] || set_panel_key listen "\"$listen\""
        if [ -n "$cert" ]; then set_panel_key tls_cert "\"$cert\""; set_panel_key tls_key "\"$key\""; fi
        set_panel_key enabled true
      }
      panel_edit_config web_enable_edits
      info "the web panel is on"
      run_panel web show
      [ -f "$(panel_table_get auth_file)" ] || info "no admin account yet. Make one: hstun-ctl panel web set-password --random   (or without --random to type a password)"
      ;;
    disable)
      need_root
      [ -f "$PANEL_ETC/panel.toml" ] || die "the panel is not installed (no $PANEL_ETC/panel.toml)"
      panel_edit_config set_panel_key enabled false
      info "the web panel is off"
      ;;
    set-password | show) run_panel web "$sub" "$@" ;;
    *) die "usage: hstun-ctl panel web enable [--listen HOST:PORT] [--tls-cert FILE --tls-key FILE] | disable | set-password [--random] | show" ;;
  esac
}

panel_uninstall() {
  local purge=0 yes=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --purge) purge=1; shift ;;
      --yes | -y) yes=1; shift ;;
      *) die "panel uninstall: unknown flag $1" ;;
    esac
  done
  need_root; panel_paths
  if [ "$yes" != 1 ] && [ "$YES" != 1 ]; then
    [ -n "$TTY" ] || die "not a terminal: pass --yes"
    local what="the hstun panel service"
    [ "$purge" = 0 ] || what="$what and ALL its data in $PANEL_ETC and $PANEL_DATA (users, tokens, node tokens, reports)"
    confirm "Remove $what?" n || { info "nothing changed"; return 0; }
  fi
  sysd disable --now "$PANEL_UNIT" >/dev/null 2>&1 || true
  sysd disable --now "$PANEL_ASN_TIMER" >/dev/null 2>&1 || true
  rm -f "${SYSTEMD_DIR:?}/$PANEL_UNIT" "${SYSTEMD_DIR:?}/$PANEL_ASN_UNIT" "${SYSTEMD_DIR:?}/$PANEL_ASN_TIMER"
  sysd daemon-reload
  if [ "$purge" = 1 ]; then
    rm -rf "${PANEL_ETC:?}" "${PANEL_DATA:?}"
    [ "$TEST" = 1 ] || ! id "$PANEL_USER" >/dev/null 2>&1 || userdel "$PANEL_USER" 2>/dev/null || true
    info "removed everything, including $PANEL_ETC, $PANEL_DATA and the $PANEL_USER user"
  else
    info "removed the service; $PANEL_ETC (config, users) and $PANEL_DATA (reports) are kept (--purge removes them)"
  fi
}

# Take over a panel that was installed as the separate hsub project (hsub 0.2.x): its config, users and reports move to the hstun-panel
# layout, its units are replaced by hstun-panel.service, and the binary is the hstun one. The account it ran as stays.
# Everything is backed up first (directories, units, binaries); any failure after the first change, or a panel that does not answer, puts the
# old setup back from that backup and starts the old service again.
esc_re() { printf '%s' "$1" | sed 's/[][\.*^$#/]/\\&/g'; }

panel_adopt() {
  need_root; panel_paths
  local old_etc="${HSTUN_OLD_HSUB_ETC:-$ETC_BASE/hsub}" old_data="${HSTUN_OLD_HSUB_DATA:-$STATE_BASE/hsub}" old_user="${HSTUN_OLD_HSUB_USER:-hsub}" dry=0
  case "${1:-}" in "") ;; --dry-run) dry=1 ;; *) die "panel adopt-hsub: unknown argument $1 (only --dry-run)" ;; esac
  [ -f "$old_etc/hsub.toml" ] || die "no hsub installation here (no $old_etc/hsub.toml)"
  [ ! -f "$PANEL_ETC/panel.toml" ] || die "the hstun panel is already installed ($PANEL_ETC/panel.toml)"
  if [ -e "$PANEL_ETC" ] && [ -n "$(ls -A "$PANEL_ETC" 2>/dev/null)" ]; then die "$PANEL_ETC exists and is not empty (an exit instance named panel?): not touching it"; fi
  [ -x "$BIN_DIR/hstun" ] || die "hstun is not installed here: run hstun-ctl update (or install it) first"
  "$BIN_DIR/hstun" panel help >/dev/null 2>&1 || die "$BIN_DIR/hstun is too old to have the panel: run hstun-ctl update first"
  local user=$old_user
  if [ "$TEST" != 1 ] && ! id "$user" >/dev/null 2>&1; then user=$PANEL_USER; fi
  # a data directory or users file the old config puts somewhere else is followed
  local old_users old_dd
  old_users=$(sed -n 's/^users_file[[:space:]]*=[[:space:]]*"\(.*\)".*/\1/p' "$old_etc/hsub.toml" | head -1)
  old_dd=$(sed -n 's/^data_dir[[:space:]]*=[[:space:]]*"\(.*\)".*/\1/p' "$old_etc/hsub.toml" | head -1)
  info "adopting hsub: $old_etc -> $PANEL_ETC, $old_data -> $PANEL_DATA, service user $user"
  [ -z "$old_dd" ] || [ "$old_dd" = "$old_data" ] || warn "the old config has data_dir = $old_dd (not $old_data): it stays where it is and the new unit gets write access to it"
  [ -z "$old_users" ] || case "$old_users" in "$old_etc"/*) ;; *) warn "the old config has users_file = $old_users (outside $old_etc): it stays where it is" ;; esac
  if [ "$dry" = 1 ]; then info "dry run: nothing was changed"; return 0; fi

  # 1. the backup: directories, units, binaries (a private file: it holds every subscription token)
  local bak tarargs=("${old_etc#/}") f
  bak="$ETC_BASE/hsub.adopt-backup-$(date +%Y%m%d-%H%M%S).tar.gz"
  [ ! -d "$old_data" ] || tarargs+=("${old_data#/}")
  for f in "$SYSTEMD_DIR"/hsub.service "$SYSTEMD_DIR"/hsub-asn.service "$SYSTEMD_DIR"/hsub-asn.timer "$BIN_DIR"/hsub "$BIN_DIR"/hsub.prev "$BIN_DIR"/hsub-ctl; do
    [ ! -e "$f" ] || tarargs+=("${f#/}")
  done
  ( umask 077; tar -czf "$bak" -C / "${tarargs[@]}" 2>/dev/null ) || { rm -f "$bak"; die "could not write the backup $bak"; }
  chmod 0600 "$bak"
  info "backup of the old setup: $bak"

  # 2. from here on a failure puts the old setup back
  ADOPT_BAK=$bak
  trap adopt_rollback ERR
  adopt_move "$old_etc" "$old_data" "$user" "$old_dd"
  if ! "$BIN_DIR/hstun" panel check -config "$PANEL_ETC/panel.toml" >/dev/null 2>"$ETC_BASE/.adopt-check.err"; then
    warn "the old config does not pass the new check: $(tail -1 "$ETC_BASE/.adopt-check.err")"
    rm -f "$ETC_BASE/.adopt-check.err"
    false
  fi
  rm -f "$ETC_BASE/.adopt-check.err"
  render_panel_units
  sysd daemon-reload
  sysd enable --now "$PANEL_UNIT"
  sysd enable --now "$PANEL_ASN_TIMER"
  if have_systemd && ! panel_health; then warn "the panel did not answer on $(panel_get listen) after the move"; false; fi
  trap - ERR
  # 3. only now the old service, units and binaries go
  sysd disable --now hsub.service >/dev/null 2>&1 || true
  sysd disable --now hsub-asn.timer >/dev/null 2>&1 || true
  rm -f "${SYSTEMD_DIR:?}/hsub.service" "${SYSTEMD_DIR:?}/hsub-asn.service" "${SYSTEMD_DIR:?}/hsub-asn.timer" "$BIN_DIR/hsub" "$BIN_DIR/hsub.prev"
  sysd daemon-reload
  if [ -f "$BIN_DIR/hsub-ctl" ]; then # the old command keeps working for a while
    cat >"$BIN_DIR/hsub-ctl" <<EOT
#!/bin/sh
# hsub is part of hstun now: hsub-ctl ARGS is hstun-ctl panel ARGS (hsub-ctl agent ... is hstun-ctl node-agent ...)
case "\${1:-}" in
  agent) shift; exec "$BIN_DIR/hstun-ctl" node-agent "\$@" ;;
  panel) shift; exec "$BIN_DIR/hstun-ctl" panel web "\$@" ;;
  update) exec "$BIN_DIR/hstun-ctl" panel update ;;
  *) exec "$BIN_DIR/hstun-ctl" panel "\$@" ;;
esac
EOT
    chmod 0755 "$BIN_DIR/hsub-ctl"
  fi
  info "hsub is now the hstun panel: hstun-ctl panel status. The old 'hsub-ctl' still works and forwards to hstun-ctl. Users, tokens and reports moved as they were."
  info "the backup $bak holds every subscription token: keep it private, or delete it when you are satisfied"
}

# the moves and edits of the takeover (the caller's ERR trap undoes them)
adopt_move() { # OLD_ETC OLD_DATA USER OLD_DATA_DIR_OF_CONFIG
  local old_etc=$1 old_data=$2 user=$3 old_dd=$4
  sysd stop hsub.service >/dev/null 2>&1 || true
  sysd stop hsub-asn.timer >/dev/null 2>&1 || true
  mkdir -p "$(dirname "$PANEL_ETC")"
  [ ! -d "$PANEL_ETC" ] || rmdir "$PANEL_ETC"
  mv "$old_etc" "$PANEL_ETC"
  [ ! -d "$old_data" ] || { [ ! -d "$PANEL_DATA" ] || rmdir "$PANEL_DATA"; mv "$old_data" "$PANEL_DATA"; }
  mv "$PANEL_ETC/hsub.toml" "$PANEL_ETC/panel.toml"
  # the paths inside the config follow the move
  sed -i "s#$(esc_re "$old_etc")#$(esc_re "$PANEL_ETC")#g; s#$(esc_re "$old_data")#$(esc_re "$PANEL_DATA")#g" "$PANEL_ETC/panel.toml"
  grep -q '^settings_file' "$PANEL_ETC/panel.toml" || sed -i "0,/^users_file.*/s##&\nsettings_file = \"$PANEL_ETC/settings.json\"#" "$PANEL_ETC/panel.toml"
  printf '%s\n' "$user" >"$PANEL_ETC/service-user"
  PANEL_USER=$user
  PANEL_RW_EXTRA=""
  # a data directory outside the state directory needs write access in the unit (it is read-only under ProtectSystem=strict)
  if [ -n "$old_dd" ] && [ "$old_dd" != "$old_data" ]; then PANEL_RW_EXTRA=$old_dd; printf '%s\n' "$old_dd" >"$PANEL_ETC/rw-extra"; fi
  own -hR "$user:$user" "$PANEL_ETC"
  [ ! -d "$PANEL_DATA" ] || own -hR "$user:$user" "$PANEL_DATA"
  chmod 0750 "$PANEL_ETC"
  own "root:$user" "$PANEL_ETC/panel.toml"; chmod 0640 "$PANEL_ETC/panel.toml"
}

# put the old setup back from the backup (the ERR trap of panel_adopt)
adopt_rollback() {
  trap - ERR
  warn "the takeover failed: putting the old hsub setup back from $ADOPT_BAK"
  set +e
  sysd disable --now "$PANEL_UNIT" >/dev/null 2>&1
  sysd disable --now "$PANEL_ASN_TIMER" >/dev/null 2>&1
  rm -rf "${PANEL_ETC:?}" "${PANEL_DATA:?}"
  rm -f "${SYSTEMD_DIR:?}/$PANEL_UNIT" "${SYSTEMD_DIR:?}/$PANEL_ASN_UNIT" "${SYSTEMD_DIR:?}/$PANEL_ASN_TIMER"
  tar -xzf "$ADOPT_BAK" -C / 2>/dev/null
  sysd daemon-reload
  sysd enable --now hsub.service >/dev/null 2>&1
  sysd enable --now hsub-asn.timer >/dev/null 2>&1
  die "nothing was changed: the old hsub is back (the backup stays: $ADOPT_BAK)"
}

panel_status() {
  panel_paths
  [ -f "$PANEL_ETC/panel.toml" ] || die "the panel is not installed (no $PANEL_ETC/panel.toml)"
  info "hstun $("$BIN_DIR/hstun" version 2>/dev/null | sed 's/^hstun //' || echo missing)"
  have_systemd && printf 'service: %s (enabled: %s)\n' "$(systemctl is-active "$PANEL_UNIT" || true)" "$(systemctl is-enabled "$PANEL_UNIT" 2>/dev/null || true)"
  printf 'listen:  %s\nbase:    /%s/\npublic:  %s\n' "$(panel_get listen)" "$(panel_get base_path)" "$(panel_get public_base)"
  run_panel check
}

panel_main() {
  panel_paths
  local sub=${1:-help}
  [ $# -eq 0 ] || shift
  case "$sub" in
    install) panel_install "$@" ;;
    update) update_host ;;
    status) panel_status ;;
    logs) have journalctl || die "journalctl not found"; if [ "${1:-}" = "-f" ]; then journalctl -u "$PANEL_UNIT" -f -o cat; else journalctl -u "$PANEL_UNIT" -n 100 --no-pager -o cat; fi ;;
    restart) need_root; sysd restart "$PANEL_UNIT"; info "restarted" ;;
    reload) need_root; sysd kill -s HUP "$PANEL_UNIT"; info "sent SIGHUP (users are re-read; the server also polls every few seconds)" ;;
    uninstall) panel_uninstall "$@" ;;
    web) panel_web "$@" ;;
    adopt-hsub) panel_adopt "$@" ;;
    node | inbound | user | check | report | notify | asn-update) run_panel "$sub" "$@" ;;
    help | -h | --help) panel_usage ;;
    *) die "unknown panel command $sub (hstun-ctl panel help)" ;;
  esac
}
panel_usage() {
  cat <<'EOT'
hstun-ctl panel: the panel for hstun exits (nodes, inbounds, users, quotas), its web page and the subscription server

  panel install [--public-base URL] [--listen ADDR] [--trust-proxy[=cloudflared]] [--version X.Y.Z] [--force-config]
  panel update | status | logs [-f] | restart | reload | uninstall [--purge] [--yes]
  panel adopt-hsub [--dry-run]          take over a panel installed as the separate hsub project (0.2.x)
  panel web enable [--listen HOST:PORT] [--tls-cert FILE --tls-key FILE] | disable | set-password [--random] | show
  panel node add NAME --join - | list | show | enable | disable | set-join | remove
  panel inbound list
  panel user add NAME --attach NODE/INBOUND [--total 200GB] [--expire 30d] [--reset monthly] ... | set | attach | detach | list | show [--url]
              | rotate-token | disable | enable | reset-usage | remove
  panel report | notify | asn-update | check     (hstun panel help lists every flag)
EOT
}

# ---- node agent ----
agent_install() {
  local listen="" adv="" allow=() flags=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --listen) listen=${2:?--listen needs HOST:PORT}; shift 2 ;;
      --advertise) adv=${2:?--advertise needs HOST:PORT}; shift 2 ;;
      --allow) allow+=("${2:?--allow needs an address or CIDR}"); shift 2 ;;
      --version) WANT_VERSION=${2:?--version needs a number}; shift 2 ;;
      *) die "node-agent install: unknown flag $1" ;;
    esac
  done
  [ -n "$listen" ] || die "node-agent install: --listen HOST:PORT is required (for example this host's Tailscale address and a free port)"
  need_root; panel_paths
  ensure_hstun_binary
  [ ! -e "$AGENT_ETC/agent.toml" ] || die "$AGENT_ETC/agent.toml exists: use 'hstun-ctl node-agent join' to see the join string again, or 'hstun-ctl node-agent uninstall --purge' first"
  flags=(--dir "$AGENT_ETC" --listen "$listen")
  [ -z "$adv" ] || flags+=(--advertise "$adv")
  local a; for a in "${allow[@]+"${allow[@]}"}"; do flags+=(--allow "$a"); done
  "$BIN_DIR/hstun" node-agent init "${flags[@]}"
  render_agent_unit
  sysd daemon-reload
  sysd enable --now "$AGENT_UNIT"
  if have_systemd; then agent_health || die "the agent did not stay up; see: hstun-ctl node-agent logs"; fi
  info "the agent is running on $listen; paste the join string above into the panel"
}

agent_main() {
  panel_paths
  local sub=${1:-help}
  [ $# -eq 0 ] || shift
  case "$sub" in
    install) agent_install "$@" ;;
    update) update_host ;;
    status)
      [ -f "$AGENT_ETC/agent.toml" ] || die "the node agent is not installed (no $AGENT_ETC/agent.toml)"
      info "hstun $("$BIN_DIR/hstun" version 2>/dev/null | sed 's/^hstun //' || echo missing)"
      have_systemd && printf 'service: %s (enabled: %s)\n' "$(systemctl is-active "$AGENT_UNIT" || true)" "$(systemctl is-enabled "$AGENT_UNIT" 2>/dev/null || true)"
      "$BIN_DIR/hstun" node-agent inbounds -config "$AGENT_ETC/agent.toml" | sed -n 's/^      "id": /inbound: /p;s/^      "healthy": /  healthy: /p;s/^      "users": /  users: /p'
      ;;
    logs) have journalctl || die "journalctl not found"; if [ "${1:-}" = "-f" ]; then journalctl -u "$AGENT_UNIT" -f -o cat; else journalctl -u "$AGENT_UNIT" -n 100 --no-pager -o cat; fi ;;
    join) need_root; "$BIN_DIR/hstun" node-agent show-join -config "$AGENT_ETC/agent.toml" ;;
    rotate-token) need_root; "$BIN_DIR/hstun" node-agent rotate-token -config "$AGENT_ETC/agent.toml"; sysd restart "$AGENT_UNIT" ;;
    uninstall)
      local purge=0 yes=0
      while [ $# -gt 0 ]; do
        case "$1" in
          --purge) purge=1; shift ;;
          --yes | -y) yes=1; shift ;;
          *) die "node-agent uninstall: unknown flag $1" ;;
        esac
      done
      need_root
      if [ "$yes" != 1 ] && [ "$YES" != 1 ]; then
        [ -n "$TTY" ] || die "not a terminal: pass --yes"
        confirm "Remove the hstun node agent$([ "$purge" = 1 ] && echo " and its token and certificate")? Users stay on the exits." n || { info "nothing changed"; return 0; }
      fi
      sysd disable --now "$AGENT_UNIT" >/dev/null 2>&1 || true
      rm -f "${SYSTEMD_DIR:?}/$AGENT_UNIT"
      sysd daemon-reload
      if [ "$purge" = 1 ]; then rm -rf "${AGENT_ETC:?}"; fi
      info "agent removed$([ "$purge" = 1 ] && echo ", with $AGENT_ETC")"
      ;;
    help | -h | --help)
      cat <<'EOT'
hstun-ctl node-agent: the agent on a host with hstun exits, for the panel

  node-agent install --listen HOST:PORT [--advertise HOST:PORT] [--allow IP|CIDR]... [--version X.Y.Z]
                                  install it and print the join string for the panel (it holds the token: private)
  node-agent update | status | logs [-f] | join | rotate-token | uninstall [--purge] [--yes]
EOT
      ;;
    *) die "unknown node-agent command $sub (install, update, status, logs, join, rotate-token, uninstall)" ;;
  esac
}

# ---------- main ----------
if [ "${1:-}" = __verify-release ] && [ "$TEST" = 1 ]; then # staging tests only: verify_release DIR NAME VERSION
  shift; VERIFIED=""; verify_release "$@"; echo "verified${VERIFIED:+: $VERIFIED}"; exit 0
fi
case "${1:-}" in # the panel and the node agent have their own commands and flags
  panel) shift; panel_main "$@"; exit 0 ;;
  node-agent) shift; agent_main "$@"; exit 0 ;;
esac
CMD=""
take_word() { # a word that is not a flag: the argument of the command before it
  if { [ "$CMD" = backup ] || [ "$CMD" = restore ] || [ "$CMD" = pin ]; } && [ -z "$FILE" ]; then FILE=$1
  elif [ "$CMD" = user ] && [ -z "$USER_SUB" ]; then USER_SUB=$1
  elif [ "$CMD" = user ] && [ -z "$USER_LABEL" ]; then USER_LABEL=$1
  elif [ "$CMD" = notify ] && [ -z "$NOTIFY_SUB" ]; then NOTIFY_SUB=$1
  elif [ "$CMD" = path ] && [ -z "$PATH_SUB" ]; then PATH_SUB=$1
  elif [ "$CMD" = path ] && [ -z "$PATH_ID" ]; then PATH_ID=$1
  elif [ "$CMD" = path ] && [ -z "$PATH_ADDR" ]; then PATH_ADDR=$1
  elif [ "$CMD" = scan-edges ]; then SCAN_ARGS+=("$1")
  elif [ "$CMD" = decoy ] && [ -z "$DECOY_SUB" ]; then DECOY_SUB=$1
  elif [ "$CMD" = sub ] && [ -z "$SUB_ACT" ]; then SUB_ACT=$1
  else die "unknown argument: $1 (see: install.sh help)"; fi
}
while [ $# -gt 0 ]; do
  # after `user` or `path`, a word that is not a flag is an argument (a user can be named "version" or "restart"), never a command
  if { [ "$CMD" = user ] || [ "$CMD" = path ]; } && [ "${1#-}" = "$1" ]; then take_word "$1"; shift; continue; fi
  case "$1" in
    status | test) if [ "$CMD" = notify ]; then take_word "$1"; else CMD=$1; fi ;;
    exit | entry | logs | restart | update | show-join | show-secret | uninstall | clean | adopt | forget | doctor | edit | rollback | backup | restore | rotate-secret | pin | user | scan-edges | watch | decoy | notify | version | sub | menu | help) CMD=$1 ;;
    path) if [ -z "$CMD" ]; then CMD=path; else take_word "$1"; fi ;;
    install) ;;
    --name) NAME=$2; shift ;;
    --yes | -y) YES=1 ;;
    --version) WANT_VERSION=$2; shift ;;
    --repo) REPO=$2; shift ;;
    --no-firewall) NO_FW=1 ;;
    --mode) MODE=$2; shift ;;
    --forward-target) FORWARD_TARGET=$2; shift ;;
    --port) PORT=$2; shift ;;
    --backend-port) BACKEND_PORT=$2; shift ;;
    --domain) DOMAIN=$2; shift ;;
    --cert) CERT=$2; shift ;;
    --key) KEY=$2; shift ;;
    --acme) ACME=1 ;;
    --email) EMAIL=$2; shift ;;
    --allow-from) ALLOW_FROM=$2; shift ;;
    --decoy-dir) DECOY_DIR=$2; shift ;;
    --kind | --decoy-kind) DECOY_KIND=$2; shift ;;
    --seed) DECOY_SEED=$2; shift ;;
    --clean) CLEAN=1 ;;
    --public-addr) PUBLIC_ADDR=$2; shift ;;
    --join) JOIN=$2; shift ;;
    --server) SERVER=$2; shift ;;
    --carrier) CARRIER=$2; LINE_CARRIER=$2; shift ;;
    --ws-path) WS_PATH=$2; shift ;;
    --http-path) HTTP_PATH=$2; shift ;;
    --secret-file) SECRET_FILE=$2; shift ;;
    --secret-from) SECRET_FROM=$2; shift ;;
    --tls-verify) TLS_VERIFY=$2; shift ;;
    --spki) SPKI=$2; shift ;;
    --connect) CONNECT=$2; ARG_CONNECT=$2; shift ;;
    --sni) SNI=$2; shift ;;
    --forward-listen) FORWARD_LISTEN=$2; shift ;;
    --subscription) SUBSCRIPTION=$2; shift ;;
    --forward) FORWARD_SPEC="${FORWARD_SPEC:+$FORWARD_SPEC }$2"; shift ;;
    --forward-name) FORWARD_NAME=$2; shift ;;
    --conns) CONNS=$2; shift ;;
    --chunk-parallel) CHUNK_PARALLEL=$2; shift ;;
    --chunk-reuse) CHUNK_REUSE=$2; shift ;;
    --socks) SOCKS_LISTEN=$2; shift ;;
    --tls-fingerprint) TLS_FINGERPRINT=$2; shift ;;
    --tls-fragment) case "$2" in off | tcp) ;; record | both) die "--tls-fragment $2 broke a real path (the session came up, then no data moved); use tcp or off (record and both stay accepted in config files)" ;; *) die "--tls-fragment must be off or tcp" ;; esac
      TLS_FRAGMENT=$2; shift ;;
    --tries) SCAN_TRIES=$2; shift ;;
    --carriers) PATH_CARS=$2; shift ;;
    --tls) PATH_TLS=$2; shift ;;
    --ech) PATH_ECH=$2; shift ;;
    --label) if [ "$CMD" = path ]; then PATH_LABEL=$2; else LABEL_ARG=$2; fi; shift ;;
    --path) LINE_PATH=$2; shift ;;
    --json) JSON=1 ;;
    --lines) WITH_LINES=1 ;;
    --padding) PADDING=$2; shift ;;
    --min-protocol) MIN_PROTOCOL=$2; shift ;;
    --session-age) SESSION_AGE=$2; shift ;;
    --matrix) MATRIX=1 ;;
    --quick) QUICK=1 ;;
    --max-mbit) MAX_MBIT=$2; shift ;;
    --socks-exit) SOCKS_EXIT=1 ;;
    --udp) UDP=$2; shift ;;
    --expires) EXPIRES=$2; shift ;;
    --mbit) USER_MBIT=$2; shift ;;
    --quota) USER_QUOTA=$2; shift ;;
    --telegram-token-file) TG_TOKEN_FILE=$2; shift ;;
    --chat-id) TG_CHAT=$2; shift ;;
    --alerts-only) WATCH_ACT=alerts ;;
    --reset) USER_RESET=$2; shift ;;
    --anchor) USER_ANCHOR=$2; shift ;;
    --max-new-streams) MAX_NEW_STREAMS=$2; shift ;;
    --drain-timeout) DRAIN_TIMEOUT=$2; shift ;;
    --purge) PURGE=1 ;;
    --force) FORCE=1 ;;
    --finish) FINISH=1 ;;
    --clear) FINISH=1 ;;
    --ipv6) IPV6=1 ;;
    --no-ipv6) IPV6=0 ;;
    --test) FILE_TEST=1 ;;
    --file) FILE=$2; shift ;;
    --reconfigure) RECONFIGURE=1 ;;
    --reinstall) REINSTALL=1 ;;
    --new-cert) NEW_CERT=1 ;;
    --customize) CUSTOMIZE=1 ;;
    --no-secret) NO_SECRET=1 ;;
    --all) ALL=1 ;;
    --dry-run) DRY_RUN=1 ;;
    --unit) ADOPT_ONLY=$2; shift ;;
    --no-watch) NO_WATCH=1 ;;
    --enable) WATCH_ACT=enable ;;
    --disable) WATCH_ACT=disable ;;
    --status) WATCH_ACT=status ;;
    --fails) WATCH_FAILS=$2; shift ;;
    --quiet) QUIET=1 ;;
    -f) FOLLOW=1 ;;
    -h | --help) CMD=help ;;
    *) take_word "$1" ;;
  esac
  shift
done
case "$NAME" in "" | [A-Za-z0-9]*) ;; *) die "--name must be letters and digits" ;; esac
[ -z "$NAME" ] || case "$NAME" in *[!A-Za-z0-9_]*) die "--name must be letters, digits or underscore" ;; esac
set_paths
case "$CMD" in
  exit) install_exit ;;
  entry) install_entry ;;
  status) cmd_status ;;
  logs) cmd_logs ;;
  restart) cmd_restart ;;
  update) cmd_update ;;
  show-join) cmd_show_join ;;
  show-secret) cmd_show_secret ;;
  uninstall) cmd_uninstall ;;
  clean) cmd_clean ;;
  user) cmd_user ;;
  path) cmd_path ;;
  adopt) cmd_adopt ;;
  forget) cmd_forget ;;
  test) cmd_test ;;
  doctor) cmd_doctor ;;
  edit) cmd_edit ;;
  rollback) cmd_rollback ;;
  backup) cmd_backup ;;
  restore) cmd_restore ;;
  rotate-secret) cmd_rotate_secret ;;
  pin) cmd_pin ;;
  scan-edges) cmd_scan_edges ;;
  watch) cmd_watch ;;
  notify) cmd_notify ;;
  decoy) cmd_decoy ;;
  sub) cmd_sub ;;
  version) cmd_version ;;
  help) usage ;;
  menu | "") if [ -n "$TTY" ]; then menu; else usage; fi ;;
esac
