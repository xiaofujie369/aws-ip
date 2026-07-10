#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

INSTALL_DIR=/opt/aws-auto-ip-recovery
DOMAIN=
PORT=8080
EMAIL=admin@example.com
TZ_VALUE=UTC
VERSION=main
NO_CADDY=0
NON_INTERACTIVE=0
FORCE_UNSUPPORTED=0
CHECK_PLATFORM=0
DOCKER_FAMILY=
REPOSITORY=${AWSAIR_REPOSITORY:-https://github.com/xiaofujie369/aws-ip.git}
OS_RELEASE_FILE=${AWSAIR_OS_RELEASE_FILE:-/etc/os-release}
DEBIAN_VERSION_FILE=${AWSAIR_DEBIAN_VERSION_FILE:-/etc/debian_version}
LSB_RELEASE_FILE=${AWSAIR_LSB_RELEASE_FILE:-/etc/lsb-release}
UPSTREAM_LSB_FILE=${AWSAIR_UPSTREAM_LSB_FILE:-/etc/upstream-release/lsb-release}

log() { printf '[awsair] %s\n' "$*"; }
warn() { printf '[awsair] WARNING: %s\n' "$*" >&2; }
die() { printf '[awsair] ERROR: %s\n' "$*" >&2; exit 1; }
on_error() { die "installation failed at line $1; existing data was not removed"; }
trap 'on_error $LINENO' ERR

usage() {
  cat <<'EOF'
Usage: install.sh [options]
  --domain DOMAIN              Public HTTPS domain
  --email EMAIL                Initial owner and ACME email
  --timezone ZONE              Display timezone, for example Asia/Shanghai
  --http-port PORT             Local dashboard port (default 8080)
  --no-caddy                   Use an existing reverse proxy
  --non-interactive            Do not prompt
  --version TAG_OR_BRANCH      Release tag or branch (default main)
  --data-dir DIRECTORY         Installation directory
  --docker-family FAMILY       Override Docker repository family: debian|ubuntu
  --force-unsupported          Permit an unrecognized apt-based derivative
  --check-platform             Only print detected upstream and exit
EOF
}

while (($#)); do
  case "$1" in
    --domain) DOMAIN=${2:?}; shift 2 ;;
    --email) EMAIL=${2:?}; shift 2 ;;
    --timezone) TZ_VALUE=${2:?}; shift 2 ;;
    --http-port) PORT=${2:?}; shift 2 ;;
    --no-caddy) NO_CADDY=1; shift ;;
    --non-interactive) NON_INTERACTIVE=1; shift ;;
    --version) VERSION=${2:?}; shift 2 ;;
    --data-dir) INSTALL_DIR=${2:?}; shift 2 ;;
    --docker-family) DOCKER_FAMILY=${2:?}; shift 2 ;;
    --force-unsupported) FORCE_UNSUPPORTED=1; shift ;;
    --check-platform) CHECK_PLATFORM=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

if [[ ! "$PORT" =~ ^[0-9]+$ ]] || ((PORT < 1 || PORT > 65535)); then
  die "invalid HTTP port: $PORT"
fi
[[ "$EMAIL" == *@*.* ]] || die "invalid administrator email"
[[ -r "$OS_RELEASE_FILE" ]] || die "$OS_RELEASE_FILE is missing"

# shellcheck disable=SC1090
source "$OS_RELEASE_FILE"
OS_ID=${ID:-unknown}
OS_LIKE=" ${ID_LIKE:-} "
OS_NAME=${PRETTY_NAME:-$OS_ID}

detect_family() {
  if [[ -n "$DOCKER_FAMILY" ]]; then
    [[ "$DOCKER_FAMILY" == debian || "$DOCKER_FAMILY" == ubuntu ]] || die "--docker-family must be debian or ubuntu"
    printf '%s' "$DOCKER_FAMILY"
  elif [[ "$OS_ID" == ubuntu || "$OS_LIKE" == *" ubuntu "* ]]; then
    printf ubuntu
  elif [[ "$OS_ID" == debian || "$OS_LIKE" == *" debian "* || -r "$DEBIAN_VERSION_FILE" ]]; then
    printf debian
  elif ((FORCE_UNSUPPORTED)); then
    warn "unrecognized vendor system; treating it as Debian because apt and /etc/os-release are present"
    printf debian
  else
    die "unsupported system '$OS_NAME'; use --docker-family debian|ubuntu only when the vendor confirms its base"
  fi
}

debian_codename() {
  local major
  major=$(cut -d. -f1 "$DEBIAN_VERSION_FILE" 2>/dev/null || true)
  case "$major" in
    11) printf bullseye ;;
    12) printf bookworm ;;
    13) printf trixie ;;
    *) printf '%s' "${DEBIAN_CODENAME:-${VERSION_CODENAME:-}}" ;;
  esac
}

ubuntu_codename() {
  local upstream=
  if [[ -r "$UPSTREAM_LSB_FILE" ]]; then
    upstream=$(sed -n 's/^DISTRIB_CODENAME=//p' "$UPSTREAM_LSB_FILE" | tr -d '"' | head -1)
  fi
  if [[ -z "$upstream" && -r "$LSB_RELEASE_FILE" ]]; then
    upstream=$(sed -n 's/^DISTRIB_CODENAME=//p' "$LSB_RELEASE_FILE" | tr -d '"' | head -1)
  fi
  printf '%s' "${UBUNTU_CODENAME:-${upstream:-${VERSION_CODENAME:-}}}"
}

FAMILY=$(detect_family)
CODENAME=$(if [[ "$FAMILY" == ubuntu ]]; then ubuntu_codename; else debian_codename; fi)
[[ -n "$CODENAME" ]] || die "could not determine the upstream $FAMILY codename; pass --docker-family only after checking the vendor base"

case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "supported architectures are amd64 and arm64" ;;
esac

if ((CHECK_PLATFORM)); then log "platform check passed: $OS_NAME -> $FAMILY/$CODENAME ($ARCH)"; exit 0; fi
[[ ${EUID:-$(id -u)} -eq 0 ]] || die "run as root (sudo)"
command -v apt-get >/dev/null || die "an apt-based Debian/Ubuntu system is required"

available_kb=$(df -Pk "$(dirname "$INSTALL_DIR")" 2>/dev/null | awk 'NR==2 {print $4}' || true)
if [[ -n "$available_kb" ]] && ((available_kb < 4 * 1024 * 1024)); then die "at least 4 GiB free disk space is required"; fi
memory_kb=$(awk '/MemTotal/ {print $2}' /proc/meminfo 2>/dev/null || echo 0)
if ((memory_kb > 0 && memory_kb < 1024 * 1024)); then warn "less than 1 GiB RAM detected; MySQL builds may require swap"; fi

log "detected $OS_NAME; upstream=$FAMILY/$CODENAME architecture=$ARCH"
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y ca-certificates curl git gnupg openssl python3 util-linux

version_ge() { [[ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -1)" == "$2" ]]; }

start_docker() {
  if command -v systemctl >/dev/null && [[ -d /run/systemd/system ]]; then
    systemctl enable --now docker
  elif command -v service >/dev/null; then
    service docker start
  fi
  timeout 30 sh -c 'until docker info >/dev/null 2>&1; do sleep 2; done' || die "Docker daemon did not start; check the vendor kernel, cgroup, and service configuration"
}

install_docker() {
  install -d -m 0755 /etc/apt/keyrings
  curl -fsSL "https://download.docker.com/linux/$FAMILY/gpg" -o /etc/apt/keyrings/docker.asc
  chmod 0644 /etc/apt/keyrings/docker.asc
  printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/%s %s stable\n' "$ARCH" "$FAMILY" "$CODENAME" > /etc/apt/sources.list.d/docker.list
  if apt-get update && apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin; then
    return
  fi
  warn "the upstream Docker repository does not publish for this vendor codename; falling back to vendor packages"
  rm -f /etc/apt/sources.list.d/docker.list
  apt-get update
  apt-get install -y docker.io
  if ! apt-get install -y docker-compose-v2; then apt-get install -y docker-compose-plugin || die "vendor repositories do not provide Docker Compose v2"; fi
}

if ! command -v docker >/dev/null || ! docker compose version >/dev/null 2>&1; then install_docker; fi
start_docker
docker_version=$(docker version --format '{{.Server.Version}}')
compose_version=$(docker compose version --short | sed 's/^v//')
version_ge "$docker_version" 24.0.0 || die "Docker >=24 is required; found $docker_version"
version_ge "$compose_version" 2.20.0 || die "Docker Compose >=2.20 is required; found $compose_version"

if [[ -f "$INSTALL_DIR/.env" ]]; then
  log "existing installation found; switching to update mode"
  exec "$INSTALL_DIR/scripts/update.sh" --version "$VERSION"
fi

install -d -m 0755 "$INSTALL_DIR"
install -d -m 0700 "$INSTALL_DIR/backups"
source_dir=$(pwd -P)
target_dir=$(cd "$INSTALL_DIR" && pwd -P)
if [[ -f "$source_dir/docker-compose.yml" && -d "$source_dir/backend" ]]; then
  [[ "$source_dir" == "$target_dir" ]] || cp -a "$source_dir"/. "$target_dir"/
else
  [[ -z "$(find "$INSTALL_DIR" -mindepth 1 -maxdepth 1 -print -quit)" ]] || die "$INSTALL_DIR is not empty"
  git clone --depth 1 --branch "$VERSION" "$REPOSITORY" "$INSTALL_DIR"
fi

find "$INSTALL_DIR/scripts" -maxdepth 1 -type f -name '*.sh' -exec chmod 0755 {} +
chmod 0755 "$INSTALL_DIR"/{install,update,backup,restore,uninstall}.sh

db_pass=$(openssl rand -base64 48 | tr -dc 'A-Za-z0-9' | head -c 40)
root_pass=$(openssl rand -base64 48 | tr -dc 'A-Za-z0-9' | head -c 40)
session=$(openssl rand -base64 48 | tr -d '\n')
key=$(openssl rand -base64 32)
admin_pass=$(openssl rand -base64 36 | tr -dc 'A-Za-z0-9' | head -c 24)

if [[ -z "$DOMAIN" && $NON_INTERACTIVE -eq 0 ]]; then read -rp "Dashboard domain (blank for localhost/external proxy): " DOMAIN; fi
public_url="http://localhost:${PORT}"
cookie=false
if [[ -n "$DOMAIN" ]]; then public_url="https://${DOMAIN}"; cookie=true; fi

cp "$INSTALL_DIR/.env.example" "$INSTALL_DIR/.env"
python3 - "$INSTALL_DIR/.env" <<PY
from pathlib import Path
p=Path("$INSTALL_DIR/.env")
s=p.read_text()
repl={"CHANGE_ME_DATABASE_PASSWORD":"$db_pass","CHANGE_ME_ROOT_PASSWORD":"$root_pass","CHANGE_ME_TO_AT_LEAST_32_RANDOM_CHARACTERS":"$session","CHANGE_ME_TO_A_BASE64_ENCODED_32_BYTE_KEY":"$key","CHANGE_ME_TO_A_STRONG_INITIAL_PASSWORD":"$admin_pass","admin@example.com":"$EMAIL","Asia/Shanghai":"$TZ_VALUE","http://localhost:8080":"$public_url","HTTP_PORT=8080":"HTTP_PORT=$PORT","COOKIE_SECURE=false":"COOKIE_SECURE=$cookie","aws.example.com":"${DOMAIN:-localhost}"}
for old,new in repl.items(): s=s.replace(old,new)
p.write_text(s)
PY
chmod 0600 "$INSTALL_DIR/.env"
cd "$INSTALL_DIR"

if ((NO_CADDY == 0)) && [[ -n "$DOMAIN" ]] && command -v ss >/dev/null; then
  if ss -H -ltn '( sport = :80 or sport = :443 )' | grep -q .; then die "ports 80/443 are already in use; rerun with --no-caddy for an existing reverse proxy"; fi
fi

docker compose config --quiet
docker compose build --pull
docker compose run --rm migrate
profiles=()
if ((NO_CADDY == 0)) && [[ -n "$DOMAIN" ]]; then profiles=(--profile caddy); fi
docker compose "${profiles[@]}" up -d
timeout 240 bash -c "until curl -fsS http://127.0.0.1:${PORT}/healthz >/dev/null; do sleep 3; done"
docker compose ps

log "installed successfully: $public_url"
printf 'Initial owner: %s\nInitial password: %s\nChange this password immediately after sign-in.\n' "$EMAIL" "$admin_pass"
