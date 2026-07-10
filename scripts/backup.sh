#!/usr/bin/env bash
set -Eeuo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd);cd "$ROOT"
# shellcheck disable=SC1091 -- .env is generated at installation time.
source .env
BACKUP_DIR=${BACKUP_DIR:-$ROOT/backups};KEEP=${BACKUP_KEEP:-14};mkdir -p "$BACKUP_DIR";chmod 700 "$BACKUP_DIR"
stamp=$(date -u +%Y%m%d-%H%M%S);tmp=$(mktemp -d);trap 'rm -rf "$tmp"' EXIT
docker compose exec -T mysql mysqldump -u root -p"$MYSQL_ROOT_PASSWORD" --all-databases --single-transaction --routines --events --set-gtid-purged=OFF > "$tmp/database.sql"
cp .env docker-compose.yml docker-compose.prod.yml "$tmp/";docker compose images --format json > "$tmp/images.json" || true
tar -C "$tmp" -czf "$BACKUP_DIR/awsair-$stamp.tar.gz" .;chmod 600 "$BACKUP_DIR/awsair-$stamp.tar.gz"
find "$BACKUP_DIR" -maxdepth 1 -name 'awsair-*.tar.gz' -type f -printf '%T@ %p\n' | sort -rn | tail -n +$((KEEP+1)) | cut -d' ' -f2- | xargs -r rm -f
echo "$BACKUP_DIR/awsair-$stamp.tar.gz"
