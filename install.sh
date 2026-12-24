#!/usr/bin/env bash
# Podme installer for AlmaLinux 10 (x86_64).
#
# Installs the runtime packages with dnf, the pinned podlet binary, and the
# PodmeCLI release with its embedded web UI. It then configures the Caddy
# proxy for your domain and uses firewalld to forward ports 80 and 443 to it.
#
# Usage:
#   bash install.sh --domain example.com --timezone Europe/Istanbul
#   curl -fsSL https://raw.githubusercontent.com/MamunAlshawa/Podme/main/install.sh | bash -s -- --domain example.com

set -euo pipefail

PODME_REPO="MamunAlshawa/Podme"
PODME_RELEASES_API="https://api.github.com/repos/$PODME_REPO/releases/latest"
PODME_ZIP_FALLBACK="https://github.com/$PODME_REPO/releases/latest/download/podme-linux-amd64.zip"
PODME_BIN="$HOME/.local/bin/podmecli"
PODLET_REPO="containers/podlet"
PODLET_ASSET="podlet-x86_64-unknown-linux-gnu.tar.xz"
PODLET_TAG="v0.3.2"
PODLET_SHA256="d28975df717ce20374a6dc4176670ce6faf8dcb3ab4af761a39fdd2f863d03f6"
PODLET_BIN="/usr/local/bin/podlet"
CADDY_PORT=1212
CADDY_TLS_PORT=1213
# Shared services publish these ports for containers on the host.
# Keep incoming traffic from external interfaces blocked even if a permissive
# firewalld zone is configured, while loopback/Podman traffic stays allowed.
SHARED_PORTS="3306 5432 27017 6379 6380 7700"

PODME_VERSION=""
PODME_ZIP_URL=""
PODME_SHA_URL=""
DOMAIN=""
TIMEZONE=""
TLS_MODE=""
ACME_EMAIL=""
ACME_STAGING=0

info() { printf '\033[0;32m[INFO]\033[0m %s\n' "$*"; }
warn() { printf '\033[0;33m[WARN]\033[0m %s\n' "$*"; }

die() {
  printf '\033[0;31m[ERROR]\033[0m %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Install Podme on AlmaLinux 10 (x86_64) with Podman 6.1 or newer.

Options:
  --domain <domain>        Domain for the apps (for example example.com)
  --timezone <area/city>   Timezone for the apps (asked when omitted)
  --tls <mode>             internal (default, local CA) or acme (Let's Encrypt)
  --email <address>        ACME account email, used with --tls acme
  --acme-staging           Use the Let's Encrypt staging directory for testing
  -h, --help               Show this help

On first install the script prompts for the web UI password before the UI
service starts. It needs sudo for packages, /usr/local/bin, firewalld, and
lingering.
EOF
}

ORIGINAL_ARGS=("$@")
TEMP_DIRS=()
cleanup() {
  for dir in "${TEMP_DIRS[@]}"; do
    [ -d "$dir" ] && rm -rf "$dir"
  done
}
trap cleanup EXIT

while [ $# -gt 0 ]; do
  case "$1" in
  --domain)
    [ $# -ge 2 ] || die "--domain needs a value"
    DOMAIN="$2"
    shift 2
    ;;
  --domain=*)
    DOMAIN="${1#*=}"
    shift
    ;;
  --timezone)
    [ $# -ge 2 ] || die "--timezone needs a value"
    TIMEZONE="$2"
    shift 2
    ;;
  --timezone=*)
    TIMEZONE="${1#*=}"
    shift
    ;;
  --tls)
    [ $# -ge 2 ] || die "--tls needs a value"
    TLS_MODE="$2"
    shift 2
    ;;
  --tls=*)
    TLS_MODE="${1#*=}"
    shift
    ;;
  --email)
    [ $# -ge 2 ] || die "--email needs a value"
    ACME_EMAIL="$2"
    shift 2
    ;;
  --email=*)
    ACME_EMAIL="${1#*=}"
    shift
    ;;
  --acme-staging)
    ACME_STAGING=1
    shift
    ;;
  -h | --help)
    usage
    exit 0
    ;;
  *)
    die "unknown option: $1 (try --help)"
    ;;
  esac
done

if [ "$(id -u)" -eq 0 ]; then
  die "do not run as root; run as your normal user (sudo is used when needed)"
fi
command -v sudo >/dev/null 2>&1 || die "sudo is required"

if [ ! -r /etc/os-release ]; then
  die "cannot detect the operating system (/etc/os-release is missing)"
fi
# shellcheck disable=SC1091
. /etc/os-release
case "${ID:-}" in
almalinux)
  [ "${VERSION_ID%%.*}" = "10" ] || die "unsupported AlmaLinux version: ${VERSION_ID:-unknown}; only AlmaLinux 10 is supported"
  ;;
*)
  die "unsupported system: ${PRETTY_NAME:-unknown}; only AlmaLinux 10 is supported"
  ;;
esac
[ "$(uname -m)" = "x86_64" ] || die "unsupported architecture: $(uname -m); only x86_64 is supported"

install_deps() {
  info "Installing packages with dnf"
  sudo dnf install -y podman git zstd unzip curl firewalld tar xz
}

check_podman_version() {
  local output version major minor rest
  if ! output="$(podman --version 2>/dev/null)" || [ -z "$output" ]; then
    die "Podman 6.1 or newer is required; could not determine the installed version"
  fi
  version="${output##* }"
  version="${version#v}"
  major="${version%%.*}"
  rest="${version#*.}"
  minor="${rest%%.*}"
  case "$major$minor" in
  '' | *[!0-9]*) die "Podman 6.1 or newer is required; could not parse version: $version" ;;
  esac
  if [ "$major" -lt 6 ] || { [ "$major" -eq 6 ] && [ "$minor" -lt 1 ]; }; then
    die "Podman 6.1 or newer is required (found $version)"
  fi
}

github_tag() {
  local json="$1"
  [ -n "$json" ] || return 0
  printf '%s\n' "$json" |
    sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' |
    head -n 1 || true
}

github_error_reason() {
  case "$1" in
  000) printf 'GitHub is unreachable' ;;
  403) printf 'GitHub API rate limit reached (HTTP 403)' ;;
  404) printf 'GitHub API returned 404; the repository or release was not found' ;;
  *) printf 'GitHub API returned HTTP %s' "$1" ;;
  esac
}

# Fetch helpers enforce HTTPS-only redirects, bounded time, and bounded size.
# All release/download paths go through them.
curl_https() {
  curl --fail --silent --show-error --location \
    --proto '=https' --proto-redir '=https' \
    --max-redirs 5 --connect-timeout 15 --max-time 300 "$@"
}

fetch_to() {
  local url="$1" out="$2" max="$3"
  curl_https --max-filesize "$max" -o "$out" "$url"
}

valid_release_tag() {
  case "$1" in
  '' | *[!A-Za-z0-9._-]* | .* | -*) return 1 ;;
  esac
  return 0
}

fetch_github_json() {
  local url="$1" response code
  if ! response="$(curl --fail --silent --show-error --location \
    --proto '=https' --proto-redir '=https' \
    --max-redirs 5 --connect-timeout 15 --max-time 60 --max-filesize 2097152 \
    -w $'\n%{http_code}' "$url" 2>/dev/null)"; then
    warn "could not reach GitHub; check the network" >&2
    return 1
  fi
  code="${response##*$'\n'}"
  response="${response%$'\n'*}"
  if [ "$code" != "200" ]; then
    warn "$(github_error_reason "$code")" >&2
    return 1
  fi
  printf '%s\n' "$response"
}

podlet_target() {
  local found
  found="$(command -v podlet || true)"
  if [ -n "$found" ] && [ -w "$(dirname "$found")" ]; then
    printf '%s\n' "$found"
    return
  fi
  printf '%s\n' "$PODLET_BIN"
}

install_podlet() {
  local tag installed tmp archive binary target got
  tag="$PODLET_TAG"
  valid_release_tag "$tag" || die "invalid pinned podlet release tag: $tag"
  target="$(podlet_target)"

  if [ -x "$target" ]; then
    installed="$("$target" --version 2>/dev/null | awk '{print $2}')"
    if [ "$installed" = "${tag#v}" ]; then
      info "podlet $installed is already installed at $target"
      return 0
    fi
    if [ -n "$installed" ]; then
      info "Replacing podlet $installed with pinned $tag"
    fi
  fi

  tmp="$(mktemp -d)"
  TEMP_DIRS+=("$tmp")
  archive="$tmp/$PODLET_ASSET"

  info "Downloading podlet $tag"
  fetch_to "https://github.com/$PODLET_REPO/releases/download/$tag/$PODLET_ASSET" "$archive" 134217728 ||
    die "failed to download podlet"
  got="$(sha256sum "$archive" | awk '{print $1}')" || die "could not checksum the podlet archive"
  [ "$got" = "$PODLET_SHA256" ] || die "podlet checksum does not match the pinned digest"

  # Validate archive members before extracting: no traversal, no links, bounded
  # total uncompressed size, exactly one regular podlet binary.
  if ! tar -tvJf "$archive" | awk -v max=134217728 '
    {
      mode = $1
      if (mode ~ /^l/ || mode ~ /^h/) exit 1
      if (mode !~ /^-/) next
      if ($3 !~ /^[0-9]+$/) exit 1
      total += $3
      if (total > max) exit 1
      name = $0
      sub(/^([^ ]+ +){5}/, "", name)
      if (name ~ /^\// || name ~ /(^|\/)\.\.(\/|$)/) exit 1
      base = name
      sub(/^.*\//, "", base)
      if (base == "podlet") {
        found++
        if ($3 > max) exit 1
      }
    }
    END { if (found != 1) exit 1 }
  '; then
    die "invalid podlet archive"
  fi

  tar -xJf "$archive" -C "$tmp" --no-same-owner --no-same-permissions ||
    die "failed to extract the podlet archive"
  binary="$(find "$tmp" -type f -name podlet | head -n 1)"
  [ -n "$binary" ] || die "the podlet archive does not contain a podlet binary"
  [ ! -L "$binary" ] || die "the podlet binary is a symlink"
  [ "$(stat -c %s "$binary")" -le 134217728 ] || die "the podlet binary is too large"

  if [ -w "$(dirname "$target")" ]; then
    install -m 0755 "$binary" "$target"
  else
    sudo install -m 0755 "$binary" "$target"
  fi
  info "podlet installed at $target"
}

latest_release_tag() {
  local json
  json="$(fetch_github_json "$PODME_RELEASES_API")" || return 0
  github_tag "$json"
}

# Replace this copy with the installer from the release it is about to install,
# so the script and the binary always come from the same tag. The tagged script
# sees PODME_INSTALLER_TAG and installs that tag instead of re-resolving latest.
pin_installer() {
  [ -z "${PODME_INSTALLER_TAG:-}" ] || return 0

  local tag tmp
  tag="$(latest_release_tag)"
  if [ -z "$tag" ]; then
    warn "could not resolve the latest tag; using this copy of the installer"
    return 0
  fi

  tmp="$(mktemp -d)"
  TEMP_DIRS+=("$tmp")
  valid_release_tag "$tag" || die "invalid release tag: $tag"
  info "Fetching the installer from $tag"
  fetch_to "https://raw.githubusercontent.com/$PODME_REPO/$tag/install.sh" "$tmp/install.sh" 1048576 ||
    die "failed to download install.sh from $tag"

  PODME_INSTALLER_TAG="$tag" PODME_DEPS_DONE=1 bash "$tmp/install.sh" "$@"
  exit $?
}

resolve_podme_release() {
  local json="" tag=""

  if [ -n "${PODME_INSTALLER_TAG:-}" ]; then
    tag="$PODME_INSTALLER_TAG"
  elif json="$(fetch_github_json "$PODME_RELEASES_API")"; then
    tag="$(github_tag "$json")"
  fi

  if [ -n "$tag" ]; then
    valid_release_tag "$tag" || die "invalid Podme release tag: $tag"
    PODME_VERSION="${tag#v}"
    PODME_ZIP_URL="https://github.com/$PODME_REPO/releases/download/$tag/podme-linux-amd64.zip"
    PODME_SHA_URL="https://github.com/$PODME_REPO/releases/download/$tag/podme-linux-amd64.zip.sha256"
    info "Podme release: $PODME_VERSION"
    return
  fi

  warn "could not read the latest GitHub tag; using the latest release download"
  PODME_ZIP_URL="$PODME_ZIP_FALLBACK"
  PODME_SHA_URL="${PODME_ZIP_FALLBACK}.sha256"
}

install_podme() {
  local tmp zip sha binary member
  tmp="$(mktemp -d)"
  TEMP_DIRS+=("$tmp")
  zip="$tmp/podme-linux-amd64.zip"
  sha="$tmp/podme-linux-amd64.zip.sha256"

  resolve_podme_release

  info "Downloading Podme"
  curl_https --retry 3 --retry-delay 2 --max-filesize 134217728 -o "$zip" "$PODME_ZIP_URL" ||
    die "failed to download Podme from $PODME_ZIP_URL"

  [ -n "$PODME_SHA_URL" ] || die "the Podme release has no checksum URL; refusing to install an unverified archive"
  info "Downloading Podme checksum"
  curl_https --retry 3 --retry-delay 2 --max-filesize 65536 -o "$sha" "$PODME_SHA_URL" ||
    die "failed to download the Podme checksum from $PODME_SHA_URL"
  want="$(awk 'NF { n++; if (n > 1) exit 1; if (length($1) != 64 || $1 !~ /^[0-9a-fA-F]+$/ || $2 != "podme-linux-amd64.zip") exit 1; print tolower($1) } END { if (n != 1) exit 1 }' "$sha")" ||
    die "invalid Podme checksum file"
  got="$(sha256sum "$zip" | awk '{print $1}')" || die "could not checksum the Podme archive"
  [ "$got" = "$want" ] || die "Podme archive checksum does not match"
  info "Checksum verified"

  # Bound the uncompressed zip contents and reject traversal/symlink members
  # before extraction.
  unzip -Z1 "$zip" >"$tmp/zip-members" || die "failed to list the Podme archive"
  if grep -Eq '^/|(^|/)\.\.(/|$)' "$tmp/zip-members"; then
    die "invalid path in the Podme archive"
  fi
  member="$(awk '{ n++; if ($0 == "podmecli" || $0 ~ /(^|\/)podmecli$/) found++; } END { if (found != 1) exit 1; print n }' "$tmp/zip-members")" ||
    die "the Podme archive must contain exactly one podmecli binary"
  [ -n "$member" ] || die "the Podme archive is empty"
  if ! unzip -l "$zip" | awk 'NR > 3 && NF >= 4 && $1 ~ /^[0-9]+$/ { total += $1; if (total > 134217728) exit 1 } END { if (total > 134217728) exit 1 }'; then
    die "the Podme archive expands beyond the size limit"
  fi
  if unzip -Z -v "$zip" 2>/dev/null | grep -Eq 'Unix file attributes.*lrwx|symbolic link'; then
    die "the Podme archive contains a symlink"
  fi
  unzip -o -q "$zip" -d "$tmp" || die "failed to extract the Podme archive"
  binary="$(find "$tmp" -type f -name podmecli | head -n 1)"
  [ -n "$binary" ] || die "the Podme archive does not contain a podmecli binary"
  [ ! -L "$binary" ] || die "the podmecli binary is a symlink"
  [ "$(stat -c %s "$binary")" -le 134217728 ] || die "the podmecli binary is too large"

  mkdir -p "$(dirname "$PODME_BIN")"
  install -m 0755 "$binary" "$PODME_BIN"
  info "podmecli installed at $PODME_BIN"

  if [ -e "/usr/local/bin/podmecli" ]; then
    warn "Removing the old /usr/local/bin/podmecli copy (upgrades now live in ~/.local/bin)"
    sudo rm -f /usr/local/bin/podmecli
  fi
}

enable_linger() {
  if loginctl show-user "$USER" 2>/dev/null | grep -q 'Linger=yes'; then
    return 0
  fi
  info "Enabling systemd lingering so the proxy survives logout"
  sudo loginctl enable-linger "$USER"
}

host_timezone() {
  local tz
  tz="$(timedatectl show -p Timezone --value 2>/dev/null || true)"
  [ -n "$tz" ] || tz="$(readlink -f /etc/localtime 2>/dev/null | sed -n 's#.*/zoneinfo/##p')"
  printf '%s\n' "${tz:-Etc/UTC}"
}

configure_podme() {
  if [ -z "$DOMAIN" ] && [ -r /dev/tty ]; then
    read -r -p "Domain for your apps (for example example.com): " DOMAIN </dev/tty
  fi
  [ -n "$DOMAIN" ] || die "--domain is required when no terminal is available"

  local suggested
  suggested="$(host_timezone)"
  if [ -z "$TIMEZONE" ] && [ -r /dev/tty ]; then
    read -r -p "Timezone [$suggested]: " TIMEZONE </dev/tty
  fi
  [ -n "$TIMEZONE" ] || TIMEZONE="$suggested"

  # The proxy must accept forwarded traffic on the host IP, not only loopback.
  info "Binding the proxy to all interfaces"
  "$PODME_BIN" config set-bind 0.0.0.0

  # A reinstall keeps the mode already stored; only a fresh install defaults.
  local mode="$TLS_MODE"
  if [ -z "$mode" ]; then
    mode="$("$PODME_BIN" config show-tls 2>/dev/null || true)"
    [ -n "$mode" ] || mode=internal
  fi

  # setup saves the timezone, so it must run before update: update now refuses
  # to refresh the store until the zone is stored.
  info "Installing the Caddy proxy for $DOMAIN (TLS: $mode, timezone: $TIMEZONE)"
  local args=(setup --domain "$DOMAIN" --tls "$mode" --timezone "$TIMEZONE")
  [ -n "$ACME_EMAIL" ] && args+=(--email "$ACME_EMAIL")
  [ "$ACME_STAGING" = 1 ] && args+=(--acme-staging)
  "$PODME_BIN" "${args[@]}"

  info "Fetching the app store"
  if ! "$PODME_BIN" update; then
    warn "the store fetch failed; finish the install and run 'podmecli update' again once online"
  fi
}

add_firewall_port() {
  local rule="$1/tcp"
  sudo firewall-cmd --permanent --query-port="$rule" >/dev/null 2>&1 ||
    sudo firewall-cmd --permanent --add-port="$rule" >/dev/null
}

add_firewall_forward() {
  local rule="port=$1:proto=tcp:toport=$2"
  sudo firewall-cmd --permanent --query-forward-port="$rule" >/dev/null 2>&1 ||
    sudo firewall-cmd --permanent --add-forward-port="$rule" >/dev/null
}

add_firewall_direct_rule() {
  local family="$1"
  shift
  sudo firewall-cmd --permanent --direct --query-rule "$family" filter INPUT "$@" >/dev/null 2>&1 ||
    sudo firewall-cmd --permanent --direct --add-rule "$family" filter INPUT "$@" >/dev/null
}

guard_shared_ports() {
  local ports
  ports="$(printf '%s' "$SHARED_PORTS" | tr ' ' ',')"
  add_firewall_direct_rule ipv4 0 -i lo -j ACCEPT
  add_firewall_direct_rule ipv6 0 -i lo -j ACCEPT
  add_firewall_direct_rule ipv4 1 -p tcp -m multiport --dports "$ports" -j DROP
  add_firewall_direct_rule ipv6 1 -p tcp -m multiport --dports "$ports" -j DROP
}

configure_firewall() {
  info "Forwarding ports 80 and 443 to the proxy"
  sudo systemctl enable --now firewalld

  add_firewall_port "$CADDY_PORT"
  add_firewall_port "$CADDY_TLS_PORT"
  add_firewall_forward 80 "$CADDY_PORT"
  add_firewall_forward 443 "$CADDY_TLS_PORT"
  guard_shared_ports

  sudo firewall-cmd --reload
}

wait_for_caddy() {
  info "Waiting for the Podme proxy"
  local attempt
  for attempt in $(seq 1 60); do
    systemctl --user is-active --quiet podme-caddy.service && return 0
    sleep 2
  done

  systemctl --user status podme-caddy.service --no-pager || true
  die "the Podme proxy did not start (check: journalctl --user -u podme-caddy -n 50)"
}

ensure_ui_password() {
  info "Setting the web UI password"
  "$PODME_BIN" config set-password
}

install_web_ui() {
  local unit="$HOME/.config/systemd/user/podmecli-serve.service" attempt
  local ca="$HOME/.config/podme/caddy/run/ui-ca.crt"

  info "Installing the Podme web UI service"
  mkdir -p "$(dirname "$unit")"
  cat >"$unit" <<EOF
[Unit]
Description=Podme web UI
After=podme-caddy.service

[Service]
ExecStart=$PODME_BIN serve
Environment=PATH=$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin
Restart=on-failure
RestartSec=3
SyslogIdentifier=podmecli

[Install]
WantedBy=default.target
EOF

  systemctl --user daemon-reload
  systemctl --user enable podmecli-serve.service >/dev/null
  systemctl --user restart podmecli-serve.service

  for attempt in $(seq 1 20); do
    if [ -r "$ca" ] && curl --fail --silent --show-error --noproxy '*' --cacert "$ca" -o /dev/null "https://127.0.0.1:8090/api/health" 2>/dev/null; then
      return 0
    fi
    sleep 1
  done

  systemctl --user status podmecli-serve.service --no-pager || true
  warn "the web UI did not answer (check: journalctl --user -u podmecli-serve -n 50)"
}

info "Installing Podme on ${PRETTY_NAME}"
[ -n "${PODME_DEPS_DONE:-}" ] || install_deps
check_podman_version
pin_installer "${ORIGINAL_ARGS[@]}"
install_podlet
install_podme
ensure_ui_password
enable_linger
configure_podme
configure_firewall
wait_for_caddy
install_web_ui

echo
info "Podme is installed."
echo "  Version:  ${PODME_VERSION:-$("$PODME_BIN" version 2>/dev/null | head -n 1 | awk '{print $2}')}"
echo "  Binary:   $PODME_BIN"
echo "  Domain:   $DOMAIN  (apps at <app>.$DOMAIN)"
echo "  Proxy:    port $CADDY_PORT, with firewalld forwarding 80 -> $CADDY_PORT and 443 -> $CADDY_TLS_PORT"
ACTUAL_TLS="$("$PODME_BIN" config show-tls 2>/dev/null || true)"
[ -n "$ACTUAL_TLS" ] || ACTUAL_TLS=internal
WEB_SCHEME="https"
echo "  Web UI:   $WEB_SCHEME://$DOMAIN/  (service podmecli-serve)"
echo
echo "Next steps:"
echo "  $PODME_BIN install <app>"
echo "  $PODME_BIN status <app>"
echo "  $PODME_BIN upgrade        # update from the latest GitHub release"
echo
if [ "$ACTUAL_TLS" = "internal" ]; then
  echo
  info "TLS is internal: browsers warn until the local CA is trusted."
  echo "  $PODME_BIN tls ca --out podme-local-ca.crt"
  echo "  sudo cp podme-local-ca.crt /etc/pki/ca-trust/source/anchors/ && sudo update-ca-trust"
elif [ "$ACTUAL_TLS" = "acme" ]; then
  echo
  if ! getent hosts "$DOMAIN" >/dev/null 2>&1; then
    warn "$DOMAIN does not resolve here; Let's Encrypt cannot validate it until it does."
  fi
  if [ "$ACME_STAGING" = 1 ]; then
    warn "ACME staging is on: the certificates are not trusted."
  fi
fi

case ":$PATH:" in
*":$HOME/.local/bin:"*) ;;
*) warn "$HOME/.local/bin is not on PATH; add it to run podmecli without the full path" ;;
esac
warn "Port $CADDY_PORT is reachable directly as well, because the proxy binds 0.0.0.0."
