# Architecture decisions

## ADR-001: Go services with a separate React web image

The controller is a Go binary with `api`, `scheduler`, `worker`, `server`, `migrate`, and operational CLI modes. The React/Vite dashboard is built once and served by an unprivileged Nginx container. This keeps long-running jobs outside request handlers and permits independent scaling.

## ADR-002: MySQL is authoritative; Redis is coordination infrastructure

All users, configuration, checks, recovery steps, events, audits, and delivery attempts are persisted in MySQL 8.4. Redis provides queues, leases, and rate-limit counters. Critical recovery exclusion also uses a MySQL advisory lock and a transactional active-job check, so loss of Redis cannot permit concurrent recovery.

## ADR-003: Persisted recovery state machine

Every recovery transition is committed before the next external side effect. On restart, the worker reloads unfinished jobs, describes the actual AWS resource, and resumes from a safe step. It never assumes that a timed-out AWS request failed.

## ADR-004: Provider credentials are application-encrypted

Provider secrets use AES-256-GCM with a random nonce and per-record associated context. The master key is a 32-byte base64 value injected through `ENCRYPTION_KEY`. Passwords use Argon2id and API/session/agent tokens are stored only as SHA-256 hashes.

## ADR-005: Safe probe targets

Controller and agent probes resolve targets and reject loopback, link-local, multicast, unspecified, metadata, and private addresses by default. Private targets require an explicit administrator setting. Agents never accept shell commands.

## ADR-006: Explicit recovery circuit breakers

Automatic recovery requires eligibility, confirmed AWS `running` state, weighted failure quorum over consecutive rounds, independent sources, no maintenance/cooldown, remaining daily allowance, and no open failed-recovery circuit breaker. DNS or post-recovery verification failure never launches another immediate stop/start.

## ADR-007: External providers are tested through narrow interfaces

AWS Lightsail/EC2 and Cloudflare clients implement small internal interfaces. Fake providers exercise the full workflow without cloud mutations. Live tests are deliberately opt-in.
