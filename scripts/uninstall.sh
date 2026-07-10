#!/usr/bin/env bash
set -Eeuo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd);cd "$ROOT";PURGE=0;[[ ${1:-} == --purge-data ]]&&PURGE=1
if [[ $PURGE -eq 1 ]];then echo "This permanently removes the local MySQL/Redis volumes. It never changes AWS or Cloudflare resources.";read -rp "Type PURGE to continue: " answer;[[ "$answer" == PURGE ]]||exit 1;docker compose down -v;rm -rf "$ROOT/data";else docker compose down;echo "Data volumes, .env, and backups were preserved.";fi
