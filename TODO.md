# AWS Auto IP Recovery implementation checklist

## Architecture and safety

- [x] Independent controller with API, scheduler, worker, MySQL, Redis, web, and optional Caddy services
- [x] MySQL 8.4 system of record; Redis queue, rate limiter, and coordination
- [x] AES-256-GCM credential encryption with an environment-supplied key
- [x] Two-layer recovery exclusion (MySQL transaction/advisory lock plus Redis lease)
- [x] Resumable, persisted recovery steps with AWS state reconciliation
- [x] Explicitly prohibit terminate, storage, address-release, and security-group operations
- [x] Idempotency keys on state-changing operation endpoints

## Backend

- [x] Local admin sessions, CSRF validation, role authorization, login limiting, password change, and logout
- [x] Hashed scoped API tokens
- [x] AWS and Cloudflare encrypted account CRUD/test endpoints
- [x] Lightsail and EC2 discovery, inspection, eligibility, stop, and start providers
- [x] Managed instance, policy, DNS binding, and probe APIs
- [x] TCP, TLS, HTTP(S), DNS, ICMP-when-permitted, and remote-agent probes
- [x] Weighted quorum, independent-source threshold, required probes, failure threshold, and success hysteresis
- [x] Complete stop/hold/start/IP/DNS/verify/cooldown state machine
- [x] Daily limits, failed-recovery circuit breaker, maintenance, eligibility, and cooldown guards
- [x] Telegram/webhook notifications with retry-safe delivery records
- [x] Audit, operation history, health/readiness, metrics, retention, and SSE recovery events
- [x] Scheduler, Redis-backed worker queue, stale job reconciliation, and graceful shutdown
- [x] Manual check, recovery, start, stop, and DNS sync operations

## Probe agent

- [x] Outbound polling agent with token authentication
- [x] Constrained TCP/TLS/HTTP/DNS tasks and SSRF/port safety policy
- [x] Agent and controller health endpoints

## Dashboard

- [x] Responsive authenticated dashboard and instance detail management
- [x] Accounts, probes, DNS, notifications, users/tokens, audit, and recovery views
- [x] English and Simplified Chinese localization
- [x] Real API integration with no production mock responses

## Operations and quality

- [x] MySQL migrations and initial owner seed
- [x] Dockerfiles, Compose, production override, health checks, private data network, and log rotation
- [x] Install, update, backup, restore, uninstall, and doctor scripts
- [x] Debian/Ubuntu derivative and vendor-customized apt system detection with upstream/vendor Docker fallback
- [x] Architecture, API, IAM, Cloudflare, security, and operating documentation
- [x] Unit tests for quorum, hysteresis, limits, IP change, DNS outcomes, and recovery transitions
- [x] CI checks for Go, frontend, migrations, images, Compose, and vulnerability scanning
- [ ] Validate a live AWS stop/start and Cloudflare update (requires operator-owned credentials and a maintenance window)
- [ ] Validate Docker runtime locally (Docker Engine is not installed in the current Windows environment)

## Unavoidable constraints

- ICMP uses the operating system ping executable and is disabled unless explicitly enabled; raw ICMP commonly needs extra container capability.
- Regional reachability is only meaningful when remote agents are deployed in those regions.
- Real provider acceptance tests require customer AWS/Cloudflare credentials and cannot be safely run automatically.
- The installer supports Linux hosts; the current development host is Windows and has no Docker Engine.
