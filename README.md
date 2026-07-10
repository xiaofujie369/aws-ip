# AWS Auto IP Recovery

Self-hosted controller that detects unreachable AWS Lightsail or EC2 public addresses, safely performs a stop/hold/start cycle, synchronizes Cloudflare DNS, verifies service recovery through local and remote probes, and prevents restart loops.

The controller must be installed on an independent VPS—not on an instance it manages. It never terminates instances, releases addresses, changes security groups, detaches interfaces, or modifies storage.

## Services and ports

| Service | Purpose | Published port |
|---|---|---|
| `awsair-web` | Nginx dashboard and API reverse proxy | `127.0.0.1:8080` by default |
| `caddy` | Optional automatic HTTPS (`--profile caddy`) | `80/tcp`, `443/tcp`, `443/udp` |
| `awsair-api` | Authenticated API and health endpoints | Internal `8080` only |
| `awsair-scheduler` | Due-check scheduling | None |
| `awsair-worker` | Probes, recovery, DNS, reconciliation | None |
| `migrate` | One-shot schema migration | None |
| `mysql` | MySQL 8.4 system of record | None |
| `redis` | Queue, leases, and rate limiting | None |

MySQL and Redis are attached only to Compose's internal network and have no host port mappings.

## Installation

Supported controller hosts:

- Debian 11/12/13 and Ubuntu 20.04/22.04/24.04 or newer compatible releases.
- Debian/Ubuntu derivatives that declare their upstream through `ID_LIKE`, `UBUNTU_CODENAME`, `/etc/debian_version`, or upstream `lsb-release` metadata, including common Mint, Pop!_OS, Kali, Raspbian, Deepin/UOS and vendor-customized apt systems when their upstream metadata is correct.
- AMD64 and ARM64.

The installer uses the detected upstream Docker repository, falls back to vendor Docker packages when necessary, checks Docker/Compose versions, daemon availability, disk/RAM, script permissions, port conflicts, migrations, and application health. For a vendor image with incomplete metadata, pass `--docker-family debian` or `--docker-family ubuntu` only after confirming its base; `--force-unsupported` is available for audited apt-based derivatives.

One-command installation:

```bash
curl -fsSL https://raw.githubusercontent.com/xiaofujie369/aws-ip/main/scripts/install.sh | sudo bash -s -- --domain aws.example.com --email admin@example.com --timezone Asia/Shanghai
```

From a checked-out release:

```bash
sudo bash scripts/install.sh --domain aws.example.com --email admin@example.com --timezone Asia/Shanghai
```

Local HTTP / external reverse-proxy mode:

```bash
sudo bash scripts/install.sh --no-caddy --http-port 8080 --email admin@example.com
```

The installer generates database, session, encryption, and initial administrator secrets; writes `.env` with mode `0600`; runs migrations; starts the stack; and prints the initial credentials. Sign in and change the generated password immediately. The first user is an `owner`. A second installer run detects the existing installation and switches to update mode without deleting data.

Manual Compose installation:

```bash
cp .env.example .env
# Replace every CHANGE_ME value; ENCRYPTION_KEY must be: openssl rand -base64 32
docker compose config
docker compose build
docker compose run --rm migrate
docker compose up -d
```

Open `http://127.0.0.1:8080` through an SSH tunnel or external HTTPS reverse proxy. Use `docker compose --profile caddy up -d` for built-in HTTPS after setting `APP_DOMAIN`, `ACME_EMAIL`, `PUBLIC_URL`, and `COOKIE_SECURE=true`.

## Required environment variables

- `DATABASE_DSN`, `MYSQL_DATABASE`, `MYSQL_USER`, `MYSQL_PASSWORD`, `MYSQL_ROOT_PASSWORD`
- `REDIS_URL`
- `SESSION_SECRET` with at least 32 random characters
- `ENCRYPTION_KEY`, standard base64 for exactly 32 random bytes
- `INITIAL_ADMIN_EMAIL` and a strong `INITIAL_ADMIN_PASSWORD` for first boot
- `PUBLIC_URL`, `APP_BIND`, `HTTP_PORT`, `TZ`, `COOKIE_SECURE`

Optional controls include `WORKER_CONCURRENCY`, `SCHEDULER_TICK`, `SESSION_TTL`, `ALLOW_PRIVATE_PROBE_TARGETS`, and `ICMP_ENABLED`. See [.env.example](./.env.example). Provider secrets should be entered in the dashboard; they are encrypted with AES-256-GCM before MySQL storage and are never returned by the API.

## Initial setup

1. Sign in as the initial owner and change the password.
2. Add an AWS account and test it.
3. Add a restricted Cloudflare token and test it.
4. Discover Lightsail or EC2 resources, then register the intended instance.
5. Run preflight. Static/Elastic IP configurations remain monitorable but cannot enable automatic rotation.
6. Add DNS bindings and local/remote probes.
7. Run check-now and DNS-only tests.
8. Keep automatic recovery disabled until a supervised manual recovery succeeds in a maintenance window.
9. Deploy at least two remote probes if geographic quorum is important, then enable automatic recovery.

Default recovery requires three consecutive failed rounds, more than 50% failed available weight, and at least two failed independent sources. It then stops the instance, waits for `stopped`, holds for 300 seconds, starts it, waits for boot and a changed public IP, updates required DNS, verifies probes, and enters cooldown. Required Cloudflare credentials, AWS state, eligibility, daily limits, cooldown, maintenance, and the failed-recovery circuit breaker are checked first.

## AWS IAM

Use one restricted principal per managed account. Lightsail needs `lightsail:GetInstance`, `lightsail:GetInstances`, `lightsail:GetStaticIps`, `lightsail:StopInstance`, and `lightsail:StartInstance`. EC2 needs `ec2:DescribeInstances`, `ec2:DescribeAddresses`, `ec2:DescribeNetworkInterfaces`, `ec2:StopInstances`, and `ec2:StartInstances`. Full example policies and resource-narrowing notes are in [docs/aws-iam.md](./docs/aws-iam.md).

Never grant this application `ec2:TerminateInstances`, volume/snapshot mutation, security-group mutation, network-interface detach, address release, or Lightsail delete operations.

## Cloudflare

Create a scoped API token with `Zone:Read` and `DNS:Edit`, limited to the exact zones used. Enter the zone ID and record name in each DNS binding. `create_if_missing` defaults off. Proxy mode is preserved: raw TCP, Reality, and other non-HTTP services usually require `proxied=false` unless Cloudflare Spectrum or another compatible product is used. See [docs/cloudflare.md](./docs/cloudflare.md).

## Probe agents

Build `probe-agent/Dockerfile`, create an agent in Settings, and copy the token shown once. The agent makes outbound HTTPS polling requests only and accepts constrained TCP/TLS/HTTP/DNS tasks—never shell commands. Deployment examples and safety settings are in [docs/probe-agent.md](./docs/probe-agent.md).

## Operations

```bash
./scripts/doctor.sh
./scripts/backup.sh
./scripts/restore.sh /opt/aws-auto-ip-recovery/backups/awsair-YYYYMMDD-HHMMSS.tar.gz
./scripts/update.sh --version v1.2.3
./scripts/uninstall.sh              # preserves data and .env
./scripts/uninstall.sh --purge-data # explicit confirmation; removes local volumes only
```

CLI examples:

```bash
docker compose exec awsair-api awsair doctor
docker compose exec awsair-api awsair migrate status
docker compose exec awsair-api awsair instance list
docker compose exec awsair-api awsair check INSTANCE_ID
docker compose exec awsair-api awsair recover INSTANCE_ID
docker compose exec awsair-api awsair recovery show JOB_ID
docker compose exec awsair-api awsair user reset-password admin@example.com 'new-long-password'
```

## Development and verification

```bash
cd backend && go test ./... && go vet ./... && go build ./cmd/awsair
cd ../probe-agent && go test ./... && go vet ./... && go build ./cmd/awsair-probe
cd ../frontend && npm ci && npm run lint && npm run build
cd .. && docker compose config
docker compose build
docker compose up -d
docker compose ps
docker compose logs --tail=200
curl -fsS http://127.0.0.1:8080/healthz
docker compose exec awsair-api wget -qO- http://127.0.0.1:8080/readyz
docker compose exec awsair-api awsair migrate status
```

## Known limitations

- Real provider recovery cannot be safely validated without operator-owned credentials, an eligible test instance, DNS zone, and maintenance window.
- ICMP is disabled by default and is best effort because raw sockets/container capabilities vary; it must never be the only signal.
- Geographic reachability is only as representative as deployed remote agents.
- Assume-role records are reserved in the schema; version 0.1 uses access-key or temporary session credentials directly.
- Public DNS cannot reveal a Cloudflare-proxied origin address; the Cloudflare API response is authoritative for record content.
- Docker deployment requires a Linux Docker Engine. Local source compilation is supported elsewhere, but the production scripts target the documented Linux distributions.

See [DESIGN.md](./DESIGN.md), [TODO.md](./TODO.md), [docs/architecture-decisions.md](./docs/architecture-decisions.md), [SECURITY.md](./SECURITY.md), and [docs/openapi.yaml](./docs/openapi.yaml).
