#!/usr/bin/env bash
set -Eeuo pipefail
[[ $# -eq 1 ]] || { echo "Usage: $0 BACKUP.tar.gz" >&2;exit 2; };archive=$(readlink -f "$1");[[ -f "$archive" ]]||exit 1
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd);cd "$ROOT";tar -tzf "$archive" | grep -qx './database.sql' || { echo "Invalid backup archive." >&2;exit 1; }
echo "Creating a safety backup before restore...";"$ROOT/scripts/backup.sh" >/dev/null
tmp=$(mktemp -d);trap 'rm -rf "$tmp"' EXIT;tar -xzf "$archive" -C "$tmp";docker compose stop awsair-api awsair-scheduler awsair-worker
# shellcheck disable=SC1091 -- .env is generated at installation time.
source .env;docker compose up -d mysql redis;docker compose exec -T mysql mysql -u root -p"$MYSQL_ROOT_PASSWORD" < "$tmp/database.sql"
cp "$tmp/.env" .env;chmod 600 .env;docker compose run --rm migrate;docker compose up -d
timeout 180 bash -c 'until docker compose exec -T awsair-api wget -q -O - http://127.0.0.1:8080/readyz >/dev/null;do sleep 3;done';echo "Restore complete."
