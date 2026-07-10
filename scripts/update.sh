#!/usr/bin/env bash
set -Eeuo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd);cd "$ROOT";VERSION=stable;SKIP=0;FORCE=0
while (($#));do case "$1" in --version|--channel) VERSION=$2;shift 2;;--skip-backup) SKIP=1;shift;;--force) FORCE=1;shift;;*) echo "Unknown option $1";exit 2;;esac;done
exec 9>"$ROOT/.update.lock";flock -n 9 || { echo "Another update is running." >&2;exit 1; }
if [[ $SKIP -eq 0 ]];then "$ROOT/scripts/backup.sh";else echo "WARNING: update is running without a backup." >&2;fi
old=$(git rev-parse HEAD 2>/dev/null || true);git fetch --tags origin;if [[ "$VERSION" == stable ]];then VERSION=$(git tag --sort=-v:refname | head -1);fi;git checkout "$VERSION"
if ! docker compose build || ! docker compose run --rm migrate || ! docker compose up -d;then [[ -n "$old" ]]&&git checkout "$old"&&docker compose build&&docker compose up -d;echo "Update failed; application files rolled back." >&2;exit 1;fi
timeout 180 bash -c 'until docker compose exec -T awsair-api wget -q -O - http://127.0.0.1:8080/readyz >/dev/null;do sleep 3;done' || { [[ $FORCE -eq 1 ]]||exit 1; }
docker compose exec awsair-api awsair version
