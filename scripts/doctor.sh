#!/usr/bin/env bash
set -Eeuo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd);cd "$ROOT";docker compose config -q;docker compose ps;docker compose exec awsair-api awsair doctor
