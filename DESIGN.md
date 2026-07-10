# AWS Auto IP Recovery

> Production design specification for Codex implementation
>
> Deployment model: Docker Compose
>
> Primary database: MySQL 8.4
>
> Supported AWS resources: Amazon Lightsail and Amazon EC2
>
> Main purpose: detect an unreachable or blocked AWS public IP, perform a safe stop/start cycle, obtain a new public IP, update Cloudflare DNS, verify recovery, and prevent restart loops.

---

## 1. Instructions to Codex

Build this project as a complete, production-ready, self-hosted application. Do not return a demo, pseudo-code-only implementation, or an incomplete skeleton.

The final repository must contain:

- A working backend service.
- A working web dashboard.
- A background scheduler and recovery worker.
- MySQL migrations.
- Dockerfiles for all application services.
- A production `docker-compose.yml`.
- A one-command installer.
- An upgrade script.
- A backup and restore script.
- Health checks.
- Structured logs.
- API documentation.
- Unit tests for core decision logic.
- Integration tests for database and mocked external providers.
- A complete `.env.example`.
- A complete README.
- This design document preserved as `DESIGN.md`.

Codex must make reasonable implementation decisions without repeatedly asking for confirmation. Security, idempotency, observability, and safe recovery behavior are mandatory.

Do not implement any operation that terminates instances, deletes disks, deletes snapshots, changes security groups, detaches storage, releases static IPs, or modifies unrelated AWS resources.

---

## 2. Project Goal

The application manages multiple AWS Lightsail and EC2 instances from a controller deployed on an independent server.

For every enabled instance, it periodically checks reachability from one or more probes. When the configured failure policy is satisfied, the controller must:

1. Acquire an exclusive recovery lock.
2. Reconfirm the instance state through AWS API.
3. Record the current public IP.
4. Stop the instance gracefully.
5. Wait until AWS reports the instance as stopped.
6. Continue waiting for a configurable stop hold period, default 300 seconds.
7. Start the instance.
8. Wait until AWS reports the instance as running.
9. Wait for the operating system and services to boot.
10. Fetch the new public IP.
11. Confirm that the public IP changed when IP rotation is required.
12. Update the configured Cloudflare DNS records.
13. Wait for DNS propagation or resolver convergence.
14. Run verification probes against the new IP and domain.
15. Mark the recovery successful, partially successful, or failed.
16. Send notifications.
17. Enter a cooldown period.

The controller must run outside the AWS instance being restarted.

---

## 3. Required Operating Model

### 3.1 Controller deployment

The controller is deployed with Docker Compose on a separate VPS.

Recommended installation directory:

```text
/opt/aws-auto-ip-recovery
```

Persistent data directory:

```text
/opt/aws-auto-ip-recovery/data
```

Backup directory:

```text
/opt/aws-auto-ip-recovery/backups
```

Log access is primarily through Docker logs. Optional file log export may be enabled under:

```text
/opt/aws-auto-ip-recovery/data/logs
```

### 3.2 Database

Use MySQL 8.4 LTS.

Do not use SQLite as the primary production database.

The Compose deployment must include a MySQL container with:

- Persistent named volume or bind mount.
- UTF-8 MB4 character set.
- UTC storage for all timestamps.
- Health check.
- Non-root application account.
- Strong generated password during installation.
- Automatic schema migration on application startup or through a dedicated migration service.

### 3.3 Optional Redis

Redis may be included for distributed locks, job queues, rate limiting, and short-lived cache.

Preferred architecture:

- MySQL is the system of record.
- Redis is optional but recommended for production job coordination.
- Database-backed locks must still protect critical recovery operations if Redis is unavailable.

The default Compose stack should include Redis 7 unless the implementation provides equivalent reliable database locking without it.

---

## 4. AWS Behavior and Eligibility Rules

### 4.1 Lightsail

IP rotation requires all of the following:

- The instance is an Amazon Lightsail instance.
- No Lightsail static IP is attached.
- The instance can be stopped and started through the configured AWS credentials.

If a static IP is attached, automatic recovery must be blocked with an explicit eligibility error because stop/start will not provide the intended IP rotation.

### 4.2 EC2

IP rotation requires all of the following:

- The EC2 instance is EBS-backed.
- No Elastic IP is associated with the primary public interface.
- Auto-assigned public IPv4 is available when the instance starts.
- The instance can be stopped and started through the configured AWS credentials.

If an Elastic IP is attached, automatic IP rotation must be blocked.

### 4.3 Preflight eligibility check

Before enabling automatic recovery for an instance, perform an eligibility test and display:

- Provider.
- Region.
- AWS resource identifier.
- Current state.
- Current public IP.
- Whether a static or Elastic IP is attached.
- Whether stop/start is supported.
- Whether DNS configuration is valid.
- Whether the AWS IAM permissions are sufficient.
- Whether the Cloudflare token can access the requested zone and record.

An ineligible instance may remain registered for monitoring, but automatic recovery must remain disabled.

---

## 5. Technology Stack

### 5.1 Backend

Preferred language: Go.

Recommended components:

- Go 1.24 or current stable release supported at implementation time.
- Gin, Echo, Fiber, Chi, or standard `net/http` for the REST API.
- Official AWS SDK for Go v2.
- Official or well-maintained Cloudflare Go client.
- MySQL driver with a mature ORM or query builder.
- Database migrations using Goose, Atlas, or equivalent.
- Structured logging using `slog`, Zap, or Zerolog.
- Prometheus metrics endpoint.
- OpenAPI generation or maintained OpenAPI specification.

The backend process may contain the API, scheduler, and workers, but they must be logically separated and independently controllable through environment variables or command arguments.

Recommended commands:

```text
awsair api
awsair scheduler
awsair worker
awsair migrate
awsair doctor
awsair version
```

A single `awsair server` command may run all roles in small deployments.

### 5.2 Frontend

Preferred stack:

- React.
- TypeScript.
- Vite.
- Tailwind CSS.
- A maintained component library.
- Responsive desktop and mobile layout.

The frontend must be compiled into a production image and served by Nginx or directly embedded into the Go binary.

### 5.3 Reverse proxy

The Compose stack should include an optional Caddy container for simple HTTPS deployment.

Support two modes:

1. Built-in Caddy reverse proxy with automatic HTTPS.
2. External reverse proxy mode for aaPanel, Nginx, Caddy, or Cloudflare Tunnel.

The application container must not require direct exposure to the public Internet when an external reverse proxy is used.

---

## 6. Repository Layout

Use a clear monorepo layout similar to:

```text
.
├── cmd/
│   └── awsair/
├── internal/
│   ├── api/
│   ├── auth/
│   ├── config/
│   ├── database/
│   ├── domain/
│   ├── scheduler/
│   ├── worker/
│   ├── recovery/
│   ├── probes/
│   ├── providers/
│   │   ├── aws/
│   │   │   ├── lightsail/
│   │   │   └── ec2/
│   │   └── cloudflare/
│   ├── notifications/
│   ├── audit/
│   ├── metrics/
│   └── security/
├── migrations/
├── web/
├── deploy/
│   ├── caddy/
│   ├── mysql/
│   └── docker/
├── scripts/
│   ├── install.sh
│   ├── update.sh
│   ├── backup.sh
│   ├── restore.sh
│   ├── uninstall.sh
│   └── doctor.sh
├── tests/
├── docker-compose.yml
├── docker-compose.external-proxy.yml
├── Dockerfile
├── Dockerfile.web
├── .env.example
├── Makefile
├── README.md
├── SECURITY.md
├── CHANGELOG.md
└── DESIGN.md
```

---

## 7. Docker Compose Architecture

The production stack should contain:

```text
caddy or nginx
    |
    v
web/api service
    |
    +--> mysql
    +--> redis
    +--> scheduler
    +--> worker
```

Recommended services:

- `awsair-api`
- `awsair-scheduler`
- `awsair-worker`
- `awsair-web`, if frontend is separate
- `mysql`
- `redis`
- `caddy`, optional profile
- `migrate`, one-shot service

### 7.1 Compose requirements

The Compose file must:

- Use pinned image versions, not unbounded `latest` tags for infrastructure.
- Define container health checks.
- Define restart policies.
- Use a private internal network for MySQL and Redis.
- Expose only the reverse proxy by default.
- Keep MySQL and Redis unavailable from public interfaces.
- Mount persistent data.
- Use `env_file: .env`.
- Set container timezone from `TZ` while storing database timestamps in UTC.
- Use `init: true` where helpful.
- Use read-only root filesystems where practical.
- Drop unnecessary Linux capabilities.
- Set `no-new-privileges:true`.
- Add resource limits or documented examples.
- Support both AMD64 and ARM64 images.

### 7.2 Example environment variables

```dotenv
APP_ENV=production
APP_VERSION=dev
TZ=Asia/Tokyo
PUBLIC_URL=https://aws.example.com
APP_BIND=0.0.0.0:8080

MYSQL_DATABASE=awsair
MYSQL_USER=awsair
MYSQL_PASSWORD=CHANGE_ME
MYSQL_ROOT_PASSWORD=CHANGE_ME_TOO
DATABASE_DSN=awsair:CHANGE_ME@tcp(mysql:3306)/awsair?charset=utf8mb4&parseTime=true&loc=UTC

REDIS_URL=redis://redis:6379/0

SESSION_SECRET=CHANGE_ME_LONG_RANDOM
ENCRYPTION_KEY=CHANGE_ME_32_BYTE_BASE64
INITIAL_ADMIN_EMAIL=admin@example.com
INITIAL_ADMIN_PASSWORD=CHANGE_ME

LOG_LEVEL=info
LOG_FORMAT=json
METRICS_ENABLED=true
METRICS_BIND=0.0.0.0:9090

SCHEDULER_ENABLED=true
WORKER_ENABLED=true
AUTO_MIGRATE=true

CADDY_ENABLED=true
APP_DOMAIN=aws.example.com
ACME_EMAIL=admin@example.com
```

Sensitive provider credentials must preferably be created through the dashboard and encrypted before storage. Environment variable configuration may be supported for bootstrap and single-tenant deployments.

---

## 8. Authentication and Authorization

### 8.1 Admin authentication

The dashboard must provide local administrator authentication.

Requirements:

- Email or username and password.
- Password hashing using Argon2id or bcrypt with a strong cost.
- Secure HTTP-only session cookie.
- SameSite protection.
- CSRF protection for browser actions.
- Session expiry.
- Login rate limiting.
- Optional TOTP two-factor authentication.
- Password change and session revocation.

Do not store plain-text passwords.

### 8.2 API tokens

Support scoped API tokens for automation.

Possible scopes:

- `instances:read`
- `instances:write`
- `checks:run`
- `recoveries:run`
- `dns:sync`
- `credentials:manage`
- `audit:read`

Store only a cryptographic hash of API tokens. Display the complete token only once when created.

### 8.3 Roles

Minimum roles:

- `owner`: complete access.
- `operator`: manage instances, run checks and recoveries, but cannot view raw credentials.
- `viewer`: read-only access.

---

## 9. Secret Management

AWS secret access keys, Cloudflare API tokens, Telegram bot tokens, webhook secrets, and probe authentication secrets are sensitive.

Requirements:

- Encrypt secrets at rest using AES-256-GCM or an equivalent authenticated encryption method.
- Use a master encryption key supplied through `ENCRYPTION_KEY`.
- Never write decrypted secrets to logs.
- Mask secrets in API responses.
- Support secret rotation.
- Redact authorization headers and query tokens from structured logs.
- Prevent frontend code from directly receiving AWS or Cloudflare secrets.

Database backups contain encrypted secrets and must still be treated as sensitive.

---

## 10. Main Domain Models

### 10.1 AWS account

An AWS account record contains:

- Display name.
- Authentication type.
- Access key ID.
- Encrypted secret access key.
- Optional encrypted session token.
- Default region.
- Enabled status.
- Last credential test time.
- Last credential test result.

Future authentication types may include IAM role assumption or web identity.

### 10.2 Cloudflare account

A Cloudflare account record contains:

- Display name.
- Encrypted API token.
- Optional account ID.
- Enabled status.
- Last token test result.

Use restricted Cloudflare API tokens rather than global API keys.

### 10.3 Managed instance

A managed instance contains:

- Internal UUID.
- Human-readable name.
- Provider: `lightsail` or `ec2`.
- AWS account reference.
- Region.
- AWS identifier.
- Enabled status.
- Monitoring enabled status.
- Automatic recovery enabled status.
- Eligibility status.
- Current AWS state.
- Current public IPv4.
- Previous public IPv4.
- Optional private IP.
- Health state.
- Last check time.
- Last successful check time.
- Last failure time.
- Consecutive failure count.
- Consecutive success count.
- Last recovery time.
- Cooldown end time.
- Daily recovery count.
- Configured recovery policy.

### 10.4 DNS binding

An instance may have multiple DNS bindings.

Fields:

- Cloudflare account reference.
- Zone ID.
- Record ID, optional until discovered.
- Record type, initially `A`.
- Record name.
- Proxied status.
- TTL.
- Enabled status.
- Required for recovery flag.
- Verification resolvers.

### 10.5 Probe

A probe definition contains:

- Name.
- Type.
- Enabled status.
- Target mode.
- Target host or URL.
- Port.
- Timeout.
- Expected status codes.
- Expected body substring or regular expression, optional.
- TLS SNI, optional.
- TLS certificate verification mode.
- Source probe node or provider.
- Weight.
- Required flag.
- Failure policy.

---

## 11. Probe Architecture

### 11.1 Important design rule

A normal HTTP request made by the controller only proves connectivity from the controller's own network. It does not prove reachability from mainland China or another remote location.

To test regional reachability, the system must support remote probe nodes or a third-party probe API.

The URL `https://lf3-ips.zstaticcdn.com/` may be used as a connectivity reference or HTTP test target, but requesting that URL alone does not test whether the managed AWS IP is reachable. A proper remote probe must be instructed to test the managed IP or domain.

### 11.2 Probe modes

Implement the following probe types:

#### TCP connect

Checks whether a TCP connection can be established.

Configuration:

```yaml
type: tcp
host: jp1.example.com
port: 443
timeout_seconds: 8
```

#### TLS handshake

Performs TCP plus TLS negotiation, optionally using custom SNI.

```yaml
type: tls
host: jp1.example.com
port: 443
server_name: jp1.example.com
verify_certificate: true
```

#### HTTP/HTTPS

Performs an HTTP request.

```yaml
type: http
url: https://jp1.example.com/healthz
method: GET
expected_status_codes: [200, 204]
expected_body_contains: ok
follow_redirects: true
```

#### ICMP ping

Optional because containers and hosting environments may not grant raw socket capability. If implemented, it must be disabled by default and must not be the only health signal.

#### DNS resolve

Checks whether the configured DNS record resolves to the expected IP through selected resolvers.

#### Remote probe API

Calls a remote probe service and requests a test against the managed target.

Example logical request:

```json
{
  "target": "54.199.1.2",
  "tests": [
    {"type": "tcp", "port": 443},
    {"type": "tcp", "port": 8443}
  ],
  "regions": ["china-east", "china-south"]
}
```

#### Self-hosted probe agent

Provide a lightweight optional `awsair-probe` agent that can be deployed in different locations.

Agent requirements:

- Outbound-only HTTPS or WebSocket connection to the controller, or polling mode.
- Unique agent ID.
- Token-based authentication.
- Region and label metadata.
- TCP, TLS, HTTP, and DNS tests.
- No arbitrary shell command execution.
- Strict target and port limits.
- Signed task payloads or authenticated transport.
- Results include latency, resolved IP, error category, and timestamp.

### 11.3 Probe result categories

Normalize errors into categories:

- `timeout`
- `connection_refused`
- `network_unreachable`
- `dns_failure`
- `tls_failure`
- `http_status_mismatch`
- `body_mismatch`
- `probe_unavailable`
- `authentication_failure`
- `internal_error`

A probe service outage must not automatically be treated as target failure.

### 11.4 Probe aggregation

Each probe has a weight and may be marked required.

Default unhealthy decision:

- At least three consecutive scheduled check rounds fail.
- More than 50 percent of the available weighted probes fail.
- At least two independent probe sources report failure when two or more sources are configured.
- Required probes fail, if required probes are configured.
- The AWS instance is confirmed running.
- The controller can successfully call AWS APIs.
- The instance is not in maintenance mode, recovery, or cooldown.
- Recovery safety limits permit another attempt.

Do not count an unavailable probe source as a target failure unless explicitly configured.

### 11.5 Hysteresis

Use separate thresholds:

- `failure_threshold`: default 3.
- `success_threshold`: default 2.

After an unhealthy state, require `success_threshold` consecutive successful rounds before returning to healthy.

---

## 12. Health States

Supported states:

- `unknown`
- `healthy`
- `suspect`
- `unhealthy`
- `recovery_queued`
- `recovering`
- `verifying`
- `cooldown`
- `maintenance`
- `disabled`
- `blocked_by_policy`
- `error`

State transitions must be explicit and persisted.

Example:

```text
unknown -> healthy
healthy -> suspect
suspect -> healthy
suspect -> unhealthy
unhealthy -> recovery_queued
recovery_queued -> recovering
recovering -> verifying
verifying -> cooldown
cooldown -> healthy
```

Every transition must generate an audit event.

---

## 13. Recovery Policy

Each instance has a recovery policy.

Suggested configuration:

```yaml
check_interval_seconds: 300
failure_threshold: 3
success_threshold: 2
probe_timeout_seconds: 8
minimum_failed_probe_sources: 2
minimum_failure_ratio: 0.5
stop_timeout_seconds: 300
stop_hold_seconds: 300
start_timeout_seconds: 300
boot_wait_seconds: 90
ip_change_timeout_seconds: 180
dns_propagation_wait_seconds: 30
verification_attempts: 6
verification_interval_seconds: 20
cooldown_seconds: 1800
max_recoveries_per_day: 5
max_consecutive_failed_recoveries: 2
require_ip_change: true
allow_force_stop: false
```

### 13.1 Safety rules

Mandatory rules:

- Never run two recoveries concurrently for the same instance.
- Never recover during maintenance mode.
- Never exceed the daily limit.
- Never recover within the minimum gap.
- Never recover based on a single weak probe when other probes pass.
- Never recover when AWS state cannot be confirmed.
- Never proceed when required DNS synchronization is configured but Cloudflare credentials are invalid.
- Never terminate an instance.
- Never delete or alter disks.
- Never detach network interfaces.
- Never release IP resources.
- Never change firewall or security group rules.
- Never force-stop unless explicitly enabled.
- Stop automated recovery after repeated failed recovery attempts and require manual acknowledgment.

### 13.2 Recovery reasons

Supported reasons:

- `probe_failure`
- `manual`
- `ip_blacklist`
- `service_unhealthy`
- `scheduled_rotation`
- `api_request`

Automatic scheduled IP rotation should be optional and disabled by default.

---

## 14. Recovery State Machine

Recovery must be implemented as a resumable state machine, not a single fragile function.

Persist the current step after every transition.

Steps:

1. `created`
2. `lock_acquired`
3. `preflight_started`
4. `preflight_passed`
5. `stop_requested`
6. `waiting_for_stopped`
7. `stopped`
8. `holding_stopped`
9. `start_requested`
10. `waiting_for_running`
11. `running`
12. `waiting_for_boot`
13. `fetching_new_ip`
14. `new_ip_obtained`
15. `syncing_dns`
16. `waiting_for_dns`
17. `verifying`
18. `succeeded`
19. `partially_succeeded`
20. `failed`
21. `cancelled`

After controller restart, interrupted jobs must be discovered and reconciled.

Examples:

- If the database says `waiting_for_stopped`, query AWS and continue according to the actual state.
- If the instance is stopped and the job is old, do not leave it stopped indefinitely. Safely continue startup unless an operator explicitly cancelled with “leave stopped”.
- If DNS was updated but verification did not run, resume verification.

Each step must be idempotent.

---

## 15. Locking and Concurrency

Use at least two layers of protection:

1. Database row or advisory lock for the instance.
2. A unique active-recovery constraint in the database.

Redis locks may be used as an additional fast coordination mechanism, but Redis must not be the sole critical lock.

Recommended MySQL pattern:

- Begin transaction.
- Select instance row `FOR UPDATE`.
- Verify no active recovery exists.
- Insert recovery job with an idempotency key.
- Commit.

The scheduler must not enqueue duplicate jobs.

Manual API actions must support an idempotency key header.

---

## 16. AWS Provider Implementation

Define a provider interface similar to:

```go
type ComputeProvider interface {
    ValidateCredentials(ctx context.Context) error
    DescribeInstance(ctx context.Context, ref InstanceRef) (InstanceState, error)
    CheckRotationEligibility(ctx context.Context, ref InstanceRef) (Eligibility, error)
    StopInstance(ctx context.Context, ref InstanceRef, force bool) error
    StartInstance(ctx context.Context, ref InstanceRef) error
    WaitForState(ctx context.Context, ref InstanceRef, desired State, timeout time.Duration) error
    GetPublicIPv4(ctx context.Context, ref InstanceRef) (netip.Addr, error)
}
```

### 16.1 Lightsail API operations

Expected permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "lightsail:GetInstance",
        "lightsail:GetStaticIps",
        "lightsail:StopInstance",
        "lightsail:StartInstance"
      ],
      "Resource": "*"
    }
  ]
}
```

Where AWS supports resource-level restrictions, document how to narrow the policy.

### 16.2 EC2 API operations

Expected permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "ec2:DescribeInstances",
        "ec2:DescribeAddresses",
        "ec2:DescribeNetworkInterfaces",
        "ec2:StopInstances",
        "ec2:StartInstances"
      ],
      "Resource": "*"
    }
  ]
}
```

The implementation must inspect network interfaces and addresses to detect Elastic IP association.

### 16.3 AWS API reliability

- Use context deadlines.
- Use official SDK retry behavior with bounded retries.
- Respect throttling.
- Log request IDs but never credentials.
- Classify permission, throttling, timeout, and invalid-resource errors.
- Do not retry permanent authorization failures indefinitely.

---

## 17. Cloudflare DNS Synchronization

### 17.1 Required behavior

For each enabled DNS binding:

1. Find the zone and DNS record.
2. Use the saved record ID when valid.
3. Fall back to lookup by exact type and name.
4. Create the record only when `create_if_missing` is enabled.
5. Update the record content to the new IPv4 address.
6. Preserve configured `proxied`, TTL, and comment values.
7. Store the Cloudflare response and record ID.
8. Verify the record through Cloudflare API.
9. Verify resolution through configured public DNS resolvers.

### 17.2 Proxy mode warning

The UI must display a warning:

- Standard websites may use `proxied: true`.
- Raw TCP services, Reality, or protocols unsupported by Cloudflare proxy normally require `proxied: false` unless Cloudflare Spectrum or another compatible service is used.

The application must not silently change the proxy mode.

### 17.3 DNS update transaction behavior

An instance may have multiple DNS records.

Possible result states:

- All records updated: success.
- Some records updated: partial success.
- Required record failed: recovery failure or manual intervention state.
- Optional record failed: partial success with warning.

Do not roll back a successfully updated DNS record to the old dead IP merely because another optional record failed.

### 17.4 Cloudflare token permissions

Recommended token permissions:

- Zone: Read.
- DNS: Edit.

Restrict the token to the exact zones used by the application.

---

## 18. MySQL Schema

Use UUIDs or ULIDs for externally exposed identifiers. Internal numeric primary keys are acceptable if never exposed as security-sensitive identifiers.

All timestamps should use `DATETIME(6)` in UTC.

### 18.1 users

```sql
CREATE TABLE users (
    id CHAR(36) PRIMARY KEY,
    email VARCHAR(255) NOT NULL UNIQUE,
    password_hash VARCHAR(255) NOT NULL,
    role ENUM('owner','operator','viewer') NOT NULL DEFAULT 'viewer',
    totp_secret_encrypted TEXT NULL,
    totp_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    last_login_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
```

### 18.2 api_tokens

```sql
CREATE TABLE api_tokens (
    id CHAR(36) PRIMARY KEY,
    user_id CHAR(36) NOT NULL,
    name VARCHAR(100) NOT NULL,
    token_prefix VARCHAR(20) NOT NULL,
    token_hash VARCHAR(255) NOT NULL,
    scopes JSON NOT NULL,
    last_used_at DATETIME(6) NULL,
    expires_at DATETIME(6) NULL,
    revoked_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    CONSTRAINT fk_api_tokens_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.3 aws_accounts

```sql
CREATE TABLE aws_accounts (
    id CHAR(36) PRIMARY KEY,
    name VARCHAR(100) NOT NULL UNIQUE,
    auth_type ENUM('access_key','session','assume_role') NOT NULL DEFAULT 'access_key',
    access_key_id_encrypted TEXT NULL,
    secret_access_key_encrypted TEXT NULL,
    session_token_encrypted TEXT NULL,
    role_arn VARCHAR(2048) NULL,
    external_id_encrypted TEXT NULL,
    default_region VARCHAR(64) NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_test_status VARCHAR(32) NULL,
    last_test_error TEXT NULL,
    last_tested_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.4 cloudflare_accounts

```sql
CREATE TABLE cloudflare_accounts (
    id CHAR(36) PRIMARY KEY,
    name VARCHAR(100) NOT NULL UNIQUE,
    api_token_encrypted TEXT NOT NULL,
    account_id VARCHAR(64) NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_test_status VARCHAR(32) NULL,
    last_test_error TEXT NULL,
    last_tested_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.5 instances

```sql
CREATE TABLE instances (
    id CHAR(36) PRIMARY KEY,
    name VARCHAR(100) NOT NULL UNIQUE,
    provider ENUM('lightsail','ec2') NOT NULL,
    aws_account_id CHAR(36) NOT NULL,
    region VARCHAR(64) NOT NULL,
    aws_identifier VARCHAR(255) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    monitoring_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    auto_recovery_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    maintenance_mode BOOLEAN NOT NULL DEFAULT FALSE,
    eligibility_status VARCHAR(32) NOT NULL DEFAULT 'unknown',
    eligibility_error TEXT NULL,
    aws_state VARCHAR(32) NULL,
    health_state VARCHAR(32) NOT NULL DEFAULT 'unknown',
    current_public_ipv4 VARCHAR(45) NULL,
    previous_public_ipv4 VARCHAR(45) NULL,
    consecutive_failures INT NOT NULL DEFAULT 0,
    consecutive_successes INT NOT NULL DEFAULT 0,
    last_checked_at DATETIME(6) NULL,
    last_success_at DATETIME(6) NULL,
    last_failure_at DATETIME(6) NULL,
    last_recovery_at DATETIME(6) NULL,
    cooldown_until DATETIME(6) NULL,
    policy_json JSON NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uq_provider_resource (provider, aws_account_id, region, aws_identifier),
    CONSTRAINT fk_instances_aws_account FOREIGN KEY (aws_account_id) REFERENCES aws_accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.6 dns_bindings

```sql
CREATE TABLE dns_bindings (
    id CHAR(36) PRIMARY KEY,
    instance_id CHAR(36) NOT NULL,
    cloudflare_account_id CHAR(36) NOT NULL,
    zone_id VARCHAR(64) NOT NULL,
    record_id VARCHAR(64) NULL,
    record_type VARCHAR(16) NOT NULL DEFAULT 'A',
    record_name VARCHAR(255) NOT NULL,
    proxied BOOLEAN NOT NULL DEFAULT FALSE,
    ttl INT NOT NULL DEFAULT 60,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    required_for_recovery BOOLEAN NOT NULL DEFAULT TRUE,
    create_if_missing BOOLEAN NOT NULL DEFAULT FALSE,
    last_synced_ip VARCHAR(45) NULL,
    last_sync_status VARCHAR(32) NULL,
    last_sync_error TEXT NULL,
    last_synced_at DATETIME(6) NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uq_dns_record (cloudflare_account_id, zone_id, record_type, record_name),
    CONSTRAINT fk_dns_instance FOREIGN KEY (instance_id) REFERENCES instances(id),
    CONSTRAINT fk_dns_cf_account FOREIGN KEY (cloudflare_account_id) REFERENCES cloudflare_accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.7 probe_definitions

```sql
CREATE TABLE probe_definitions (
    id CHAR(36) PRIMARY KEY,
    instance_id CHAR(36) NOT NULL,
    name VARCHAR(100) NOT NULL,
    probe_type VARCHAR(32) NOT NULL,
    source_type VARCHAR(32) NOT NULL DEFAULT 'controller',
    source_ref VARCHAR(255) NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    required BOOLEAN NOT NULL DEFAULT FALSE,
    weight DECIMAL(8,3) NOT NULL DEFAULT 1.000,
    config_json JSON NOT NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uq_instance_probe_name (instance_id, name),
    CONSTRAINT fk_probe_instance FOREIGN KEY (instance_id) REFERENCES instances(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.8 check_rounds

```sql
CREATE TABLE check_rounds (
    id CHAR(36) PRIMARY KEY,
    instance_id CHAR(36) NOT NULL,
    trigger_type ENUM('scheduled','manual','recovery_verification','api') NOT NULL,
    status ENUM('running','completed','failed','cancelled') NOT NULL,
    success_weight DECIMAL(10,3) NOT NULL DEFAULT 0,
    failure_weight DECIMAL(10,3) NOT NULL DEFAULT 0,
    unavailable_weight DECIMAL(10,3) NOT NULL DEFAULT 0,
    decision VARCHAR(32) NULL,
    started_at DATETIME(6) NOT NULL,
    finished_at DATETIME(6) NULL,
    error TEXT NULL,
    INDEX idx_check_round_instance_time (instance_id, started_at),
    CONSTRAINT fk_round_instance FOREIGN KEY (instance_id) REFERENCES instances(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.9 probe_results

```sql
CREATE TABLE probe_results (
    id CHAR(36) PRIMARY KEY,
    check_round_id CHAR(36) NOT NULL,
    instance_id CHAR(36) NOT NULL,
    probe_definition_id CHAR(36) NOT NULL,
    success BOOLEAN NOT NULL,
    available BOOLEAN NOT NULL DEFAULT TRUE,
    latency_ms INT NULL,
    resolved_ip VARCHAR(45) NULL,
    http_status INT NULL,
    error_category VARCHAR(64) NULL,
    error_message TEXT NULL,
    metadata_json JSON NULL,
    checked_at DATETIME(6) NOT NULL,
    INDEX idx_probe_results_instance_time (instance_id, checked_at),
    CONSTRAINT fk_result_round FOREIGN KEY (check_round_id) REFERENCES check_rounds(id),
    CONSTRAINT fk_result_instance FOREIGN KEY (instance_id) REFERENCES instances(id),
    CONSTRAINT fk_result_probe FOREIGN KEY (probe_definition_id) REFERENCES probe_definitions(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.10 recovery_jobs

```sql
CREATE TABLE recovery_jobs (
    id CHAR(36) PRIMARY KEY,
    instance_id CHAR(36) NOT NULL,
    idempotency_key VARCHAR(128) NULL,
    trigger_type ENUM('automatic','manual','api') NOT NULL,
    reason VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL,
    current_step VARCHAR(64) NOT NULL,
    old_ip VARCHAR(45) NULL,
    new_ip VARCHAR(45) NULL,
    attempt INT NOT NULL DEFAULT 1,
    requested_by_user_id CHAR(36) NULL,
    started_at DATETIME(6) NOT NULL,
    finished_at DATETIME(6) NULL,
    heartbeat_at DATETIME(6) NULL,
    cooldown_until DATETIME(6) NULL,
    error_category VARCHAR(64) NULL,
    error_message TEXT NULL,
    context_json JSON NULL,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    UNIQUE KEY uq_recovery_idempotency (idempotency_key),
    INDEX idx_recovery_instance_time (instance_id, started_at),
    CONSTRAINT fk_recovery_instance FOREIGN KEY (instance_id) REFERENCES instances(id),
    CONSTRAINT fk_recovery_user FOREIGN KEY (requested_by_user_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

Enforce only one active recovery per instance through transactional logic. If supported by the migration strategy, add a generated column or lock table to strengthen this invariant.

### 18.11 recovery_events

```sql
CREATE TABLE recovery_events (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    recovery_job_id CHAR(36) NOT NULL,
    step VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL,
    message TEXT NULL,
    metadata_json JSON NULL,
    created_at DATETIME(6) NOT NULL,
    INDEX idx_recovery_events_job_time (recovery_job_id, created_at),
    CONSTRAINT fk_recovery_event_job FOREIGN KEY (recovery_job_id) REFERENCES recovery_jobs(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.12 dns_updates

```sql
CREATE TABLE dns_updates (
    id CHAR(36) PRIMARY KEY,
    recovery_job_id CHAR(36) NULL,
    dns_binding_id CHAR(36) NOT NULL,
    old_ip VARCHAR(45) NULL,
    new_ip VARCHAR(45) NOT NULL,
    status VARCHAR(32) NOT NULL,
    provider_request_id VARCHAR(255) NULL,
    error_message TEXT NULL,
    created_at DATETIME(6) NOT NULL,
    finished_at DATETIME(6) NULL,
    INDEX idx_dns_updates_binding_time (dns_binding_id, created_at),
    CONSTRAINT fk_dns_update_job FOREIGN KEY (recovery_job_id) REFERENCES recovery_jobs(id),
    CONSTRAINT fk_dns_update_binding FOREIGN KEY (dns_binding_id) REFERENCES dns_bindings(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

### 18.13 notifications

Create tables for notification channels, delivery attempts, and templates. Secrets must be encrypted.

### 18.14 audit_logs

```sql
CREATE TABLE audit_logs (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    actor_type VARCHAR(32) NOT NULL,
    actor_id VARCHAR(64) NULL,
    action VARCHAR(128) NOT NULL,
    resource_type VARCHAR(64) NULL,
    resource_id VARCHAR(64) NULL,
    ip_address VARCHAR(45) NULL,
    user_agent VARCHAR(512) NULL,
    result VARCHAR(32) NOT NULL,
    metadata_json JSON NULL,
    created_at DATETIME(6) NOT NULL,
    INDEX idx_audit_time (created_at),
    INDEX idx_audit_resource (resource_type, resource_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

---

## 19. Scheduler

The scheduler must:

- Query enabled monitored instances.
- Respect each instance's check interval.
- Distribute checks to prevent all instances running at the same second.
- Use jitter.
- Avoid overlapping rounds for the same instance.
- Enqueue work rather than performing long operations inside the scheduler loop.
- Detect stale running check rounds.
- Support “check now”.
- Pause during maintenance mode.

Default interval: five minutes.

The scheduler must remain correct with multiple replicas, although the default Compose deployment may use one replica.

---

## 20. Worker

The worker processes:

- Probe jobs.
- Recovery jobs.
- DNS sync jobs.
- Notification jobs.
- Cleanup and retention jobs.
- Interrupted-job reconciliation.

Requirements:

- Bounded concurrency.
- Per-instance serialization.
- Retry with exponential backoff for transient failures.
- Dead-letter or failed state after maximum attempts.
- Heartbeat updates for long recovery jobs.
- Graceful shutdown.

Do not retry a stop/start sequence from the beginning without checking the actual AWS state.

---

## 21. API Design

Base path:

```text
/api/v1
```

Use JSON and consistent error envelopes.

Example error:

```json
{
  "error": {
    "code": "INSTANCE_IN_COOLDOWN",
    "message": "The instance is in cooldown until 2026-07-10T10:00:00Z",
    "request_id": "req_...",
    "details": {}
  }
}
```

### 21.1 Authentication

- `POST /auth/login`
- `POST /auth/logout`
- `GET /auth/me`
- `POST /auth/change-password`
- TOTP setup and verification endpoints.

### 21.2 AWS accounts

- `GET /aws-accounts`
- `POST /aws-accounts`
- `GET /aws-accounts/{id}`
- `PATCH /aws-accounts/{id}`
- `DELETE /aws-accounts/{id}` only when unused, otherwise reject.
- `POST /aws-accounts/{id}/test`
- `GET /aws-accounts/{id}/discover`

### 21.3 Cloudflare accounts

- `GET /cloudflare-accounts`
- `POST /cloudflare-accounts`
- `PATCH /cloudflare-accounts/{id}`
- `POST /cloudflare-accounts/{id}/test`
- `GET /cloudflare-accounts/{id}/zones`
- `GET /cloudflare-accounts/{id}/zones/{zone_id}/records`

### 21.4 Instances

- `GET /instances`
- `POST /instances`
- `GET /instances/{id}`
- `PATCH /instances/{id}`
- `DELETE /instances/{id}` removes only the application record, never the AWS resource.
- `POST /instances/{id}/preflight`
- `POST /instances/{id}/check`
- `POST /instances/{id}/recover`
- `POST /instances/{id}/start`
- `POST /instances/{id}/stop`
- `POST /instances/{id}/sync-dns`
- `POST /instances/{id}/maintenance/enable`
- `POST /instances/{id}/maintenance/disable`
- `POST /instances/{id}/acknowledge-failure`

Dangerous manual actions must require a confirmation string or a second confirmation dialog in the UI.

### 21.5 Probe and history endpoints

- CRUD endpoints for probe definitions.
- `GET /instances/{id}/checks`
- `GET /checks/{id}`
- `GET /instances/{id}/probe-results`
- `GET /instances/{id}/recoveries`
- `GET /recoveries/{id}`
- `GET /recoveries/{id}/events`

### 21.6 Audit and system

- `GET /audit-logs`
- `GET /system/health`
- `GET /system/version`
- `GET /system/metrics`, protected or on a private listener.
- `POST /system/test-notification`

### 21.7 Idempotency

Mutating operation endpoints must accept:

```text
Idempotency-Key: unique-client-generated-value
```

Repeated requests with the same key must return the original result and must not start duplicate recovery operations.

---

## 22. Web Dashboard

### 22.1 Overview page

Display cards and a table containing:

- Total instances.
- Healthy count.
- Suspect and unhealthy count.
- Recovering count.
- Cooldown count.
- Instances blocked by policy.
- Recoveries today.
- Failed recoveries today.
- Probe source availability.

Instance table columns:

- Name.
- Provider.
- Region.
- AWS state.
- Current IP.
- DNS names.
- Health.
- Probe success ratio.
- Last check.
- Last recovery.
- Cooldown.
- Auto recovery enabled.

### 22.2 Instance detail page

Sections:

- Summary.
- AWS details.
- Eligibility.
- Current IP and previous IP.
- DNS bindings.
- Probe definitions.
- Probe latency chart.
- Recent check rounds.
- Recovery history.
- Recovery policy.
- Audit events.

Manual buttons:

- Check now.
- Recover now.
- Start.
- Stop.
- Sync DNS.
- Enable maintenance.
- Disable maintenance.

### 22.3 Recovery live view

Show a timeline of recovery steps with live updates through Server-Sent Events or WebSocket.

Do not expose secrets in events.

### 22.4 Settings

Pages:

- Users.
- API tokens.
- AWS accounts.
- Cloudflare accounts.
- Probe agents.
- Notifications.
- Data retention.
- System information.

### 22.5 UX requirements

- Mobile-friendly.
- Clear warning colors and text.
- Confirmation dialog for stop and recovery.
- Show all times in the configured display timezone, with UTC available in tooltips.
- Avoid silently applying destructive changes.
- Provide copy buttons for IPs, domains, and identifiers.
- Support English and Simplified Chinese localization.

---

## 23. Notifications

Support:

- Telegram.
- Generic webhook.
- Email through SMTP, optional.

Events:

- Instance became suspect.
- Instance became unhealthy.
- Automatic recovery queued.
- Recovery started.
- Stop requested.
- Instance stopped.
- Start requested.
- Instance started.
- New IP obtained.
- DNS updated.
- Verification succeeded.
- Recovery succeeded.
- Recovery partially succeeded.
- Recovery failed.
- Daily limit reached.
- Repeated failures disabled automation.
- Probe agent offline.
- Credential validation failed.

Notification requirements:

- Deduplicate noisy events.
- Include instance name, provider, region, old IP, new IP, reason, and dashboard link.
- Never include secret values.
- Retry transient failures.
- Store delivery history.

Example Telegram message:

```text
✅ AWS IP recovery succeeded

Instance: aws-jp-01
Provider: Lightsail
Region: ap-northeast-1
Old IP: 13.230.x.x
New IP: 54.199.x.x
DNS: jp1.example.com
Duration: 8m 42s
Reason: 3 consecutive failed probe rounds
```

---

## 24. Logging and Audit

### 24.1 Application logs

Use structured JSON logs in production.

Fields should include:

- Timestamp.
- Level.
- Service role.
- Request ID.
- Instance ID.
- Recovery job ID.
- Check round ID.
- Provider.
- Region.
- Event name.
- Error category.

Never log:

- AWS secret keys.
- Cloudflare tokens.
- Session cookies.
- Authorization headers.
- Plain-text passwords.
- Encryption keys.

### 24.2 Audit logs

Record all administrative actions, including:

- Login and logout.
- Credential creation or change.
- Instance creation or deletion from the controller.
- Automatic recovery enable or disable.
- Manual check.
- Manual stop/start.
- Manual recovery.
- DNS synchronization.
- Policy changes.
- User and token changes.

Audit entries should be append-only through the application.

---

## 25. Metrics and Monitoring

Expose Prometheus metrics such as:

- `awsair_instances_total`
- `awsair_instance_health_state`
- `awsair_probe_runs_total`
- `awsair_probe_latency_seconds`
- `awsair_probe_failures_total`
- `awsair_recovery_jobs_total`
- `awsair_recovery_duration_seconds`
- `awsair_recovery_failures_total`
- `awsair_dns_updates_total`
- `awsair_aws_api_errors_total`
- `awsair_cloudflare_api_errors_total`
- `awsair_queue_depth`
- `awsair_probe_agents_online`

Health endpoints:

- `/healthz`: process alive.
- `/readyz`: MySQL reachable, migrations current, required dependencies available.

Readiness should not fail merely because one optional probe provider is offline.

---

## 26. Data Retention

Default retention policy:

- Raw probe results: 30 days.
- Check rounds: 90 days.
- Recovery jobs and events: 365 days.
- DNS updates: 365 days.
- Audit logs: 365 days or configurable.
- Notification attempts: 90 days.

Cleanup runs daily in bounded batches.

Never delete currently active jobs or recent audit events required for diagnosis.

---

## 27. Backup and Restore

Provide:

```text
scripts/backup.sh
scripts/restore.sh
```

### 27.1 Backup contents

- MySQL logical dump.
- `.env` with strict permissions.
- Compose files.
- Optional Caddy data and configuration.
- Application configuration exports.
- Version metadata.

Create a compressed archive with timestamp.

Example:

```text
/opt/aws-auto-ip-recovery/backups/awsair-20260710-220000.tar.gz
```

### 27.2 Backup safety

- Backup directory mode `0700`.
- Backup files mode `0600`.
- Warn that backups contain encrypted credentials and application secrets.
- Support optional GPG or age encryption.
- Keep a configurable number of backups.

### 27.3 Restore behavior

The restore script must:

- Validate archive structure.
- Stop application services.
- Back up the current state before replacement.
- Restore MySQL.
- Restore configuration.
- Run migrations if required.
- Restart services.
- Run health checks.

---

## 28. One-Command Installation

Expected command:

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/OWNER/aws-auto-ip-recovery/main/scripts/install.sh)
```

The installer must support Debian 12/13 and Ubuntu 22.04/24.04 or newer supported LTS releases.

### 28.1 Installer tasks

1. Verify root privileges.
2. Detect supported operating system and architecture.
3. Install Docker Engine and Docker Compose plugin only when missing.
4. Refuse unsupported legacy Docker versions or clearly explain upgrade requirements.
5. Create `/opt/aws-auto-ip-recovery`.
6. Download a tagged release archive or clone the requested stable tag.
7. Generate strong random values for MySQL, session, and encryption secrets.
8. Create `.env` with mode `0600`.
9. Ask only for essential values such as domain and initial admin email; support non-interactive flags.
10. Start MySQL and Redis.
11. Run migrations.
12. Start the application.
13. Wait for health checks.
14. Print the dashboard URL and initial login details.
15. Force password change at first login when an installer-generated password is used.

### 28.2 Installer flags

Support flags similar to:

```text
--domain aws.example.com
--email admin@example.com
--timezone Asia/Tokyo
--http-port 8080
--no-caddy
--non-interactive
--version v1.0.0
--data-dir /opt/aws-auto-ip-recovery
```

### 28.3 Idempotency

Running the installer again must not destroy data.

If an existing installation is detected, it should offer or automatically switch to update mode depending on flags.

---

## 29. Upgrade Process

Provide:

```bash
bash /opt/aws-auto-ip-recovery/scripts/update.sh
```

The upgrade script must:

1. Acquire an update lock.
2. Check current health.
3. Create a backup.
4. Pull the requested release images.
5. Run database migrations.
6. Recreate application containers.
7. Keep MySQL data.
8. Verify `/readyz`.
9. Show the new version.
10. Roll back application images when startup fails and schema compatibility permits.

Do not automatically delete old images until the new version is healthy.

Support:

```text
--version v1.2.3
--channel stable
--skip-backup
--force
```

`--skip-backup` must print a strong warning.

---

## 30. Uninstall

Provide `scripts/uninstall.sh`.

Default behavior:

- Stop and remove application containers.
- Preserve MySQL data and backups.
- Preserve `.env`.

Require an explicit destructive flag to remove data:

```text
--purge-data
```

The script must never delete AWS resources or Cloudflare records.

---

## 31. CLI

Provide a CLI inside the API image and optionally a host wrapper script.

Commands:

```text
awsair doctor
awsair status
awsair version
awsair migrate up
awsair migrate status
awsair instance list
awsair instance show <name-or-id>
awsair check <name-or-id>
awsair recover <name-or-id>
awsair start <name-or-id>
awsair stop <name-or-id>
awsair sync-dns <name-or-id>
awsair recovery list
awsair recovery show <id>
awsair logs --tail 100
awsair user reset-password <email>
```

For Docker deployment, document usage:

```bash
docker compose exec awsair-api awsair doctor
```

CLI commands must use the same business logic and safety checks as the API.

---

## 32. Failure Handling

### 32.1 New IP did not change

If `require_ip_change` is true and the new IP equals the old IP:

- Mark the recovery as failed or `no_ip_change`.
- Do not loop immediately.
- Enter cooldown.
- Increment recovery count.
- Notify the operator.
- Do not attempt repeated stop/start cycles beyond the configured limit.

### 32.2 Instance fails to stop

- Re-query AWS state.
- Retry bounded AWS calls.
- Do not force stop unless enabled.
- Mark failed and notify.

### 32.3 Instance fails to start

- Re-query AWS state.
- Retry the start request within a bounded policy.
- Raise a critical notification.
- Keep reconciliation enabled so a controller restart can continue safely.

### 32.4 DNS update fails

- Keep the new IP stored.
- Retry transient Cloudflare failures.
- Do not restart the instance again because DNS failed.
- Provide a “sync DNS now” action.
- Mark partial or failed according to required DNS bindings.

### 32.5 Verification fails after IP change

- Distinguish service boot delay from regional reachability failure.
- Run multiple verification attempts.
- Save individual probe results.
- Do not automatically launch another full recovery immediately.
- Enter cooldown or blocked state according to policy.

### 32.6 Controller crashes

On startup:

- Find active recovery jobs with stale heartbeat.
- Query actual AWS state.
- Resume or safely reconcile.
- Ensure stopped instances are not abandoned.
- Send a notification when a job is resumed.

---

## 33. Security Hardening

- Default bind the application to the internal Docker network.
- Expose only reverse proxy ports 80/443.
- Support IP allow lists for the dashboard.
- Support Cloudflare Access or external SSO in front of the dashboard.
- Enforce HTTPS when accessed remotely.
- Add secure headers.
- Add CSRF protection.
- Add request size limits.
- Add rate limits.
- Validate all hostnames, IPs, ports, and URLs.
- Prevent SSRF by allowing probes only to configured managed targets and explicitly approved endpoints.
- Block probes to Docker metadata, localhost, link-local, private networks, or cloud metadata endpoints unless explicitly required and authorized.
- Never allow the remote probe agent to execute arbitrary commands.
- Sign release artifacts or publish checksums.
- Run containers as non-root where practical.
- Use minimal runtime images.
- Regularly scan dependencies and container images.

Particular SSRF deny targets include:

```text
169.254.169.254
127.0.0.0/8
::1
Docker socket paths
internal MySQL and Redis hostnames
```

The system may allow private targets only through an explicit administrator setting with warnings.

---

## 34. Configuration Export and Import

Support exporting non-secret configuration as JSON or YAML:

- Instances.
- Policies.
- Probe definitions.
- DNS binding metadata without API tokens.
- Notification templates without secrets.

Support optional encrypted full export including credentials.

Imports must validate conflicts and show a dry-run preview.

---

## 35. Testing Requirements

### 35.1 Unit tests

Must cover:

- Probe aggregation.
- Failure threshold logic.
- Success hysteresis.
- Daily recovery limits.
- Cooldown logic.
- State transitions.
- Idempotency.
- IP-change validation.
- DNS partial success decisions.
- Stale-job reconciliation decisions.

### 35.2 Provider tests

Use mocked AWS and Cloudflare APIs to test:

- Lightsail success flow.
- EC2 success flow.
- Static IP or Elastic IP rejection.
- Permission denied.
- Throttling.
- Stop timeout.
- Start timeout.
- Same IP returned.
- Cloudflare record create and update.
- Cloudflare partial failure.

### 35.3 Database tests

Run migrations against MySQL in CI.

Test concurrent recovery requests and verify that only one active job is created.

### 35.4 End-to-end tests

Use fake provider implementations to simulate a complete recovery through the web API.

### 35.5 CI

GitHub Actions should run:

- Go formatting and vet.
- Go tests with race detector where practical.
- Frontend lint and build.
- MySQL migration tests.
- Docker image build.
- Trivy or equivalent image scan.
- Compose configuration validation.

---

## 36. Release Requirements

Each release should publish:

- Versioned backend image.
- Versioned frontend image if separate.
- Multi-architecture manifests.
- Source archive.
- Checksums.
- Changelog.
- Migration notes.

Version endpoint:

```json
{
  "version": "1.0.0",
  "commit": "abcdef0",
  "build_time": "2026-07-10T00:00:00Z"
}
```

---

## 37. Example Initial Setup Flow

1. Install the application with Docker Compose.
2. Sign in as the initial owner.
3. Add an AWS credential profile.
4. Test AWS credentials.
5. Add a Cloudflare token.
6. Test Cloudflare access.
7. Discover Lightsail or EC2 resources.
8. Select an instance.
9. Run eligibility preflight.
10. Add one or more DNS bindings.
11. Add controller and remote probes.
12. Run a manual check.
13. Run a DNS-only test.
14. Keep automatic recovery disabled initially.
15. Run a manual recovery during a maintenance window.
16. Confirm the IP changed and DNS synchronized.
17. Enable automatic recovery.

---

## 38. Example Instance Policy

```yaml
name: aws-jp-01
provider: lightsail
region: ap-northeast-1
aws_identifier: LightsailInstanceName
enabled: true
monitoring_enabled: true
auto_recovery_enabled: true

policy:
  check_interval_seconds: 300
  failure_threshold: 3
  success_threshold: 2
  minimum_failure_ratio: 0.5
  minimum_failed_probe_sources: 2
  stop_timeout_seconds: 300
  stop_hold_seconds: 300
  start_timeout_seconds: 300
  boot_wait_seconds: 90
  ip_change_timeout_seconds: 180
  dns_propagation_wait_seconds: 30
  verification_attempts: 6
  verification_interval_seconds: 20
  cooldown_seconds: 1800
  max_recoveries_per_day: 5
  max_consecutive_failed_recoveries: 2
  require_ip_change: true
  allow_force_stop: false

probes:
  - name: controller-tcp-443
    type: tcp
    source_type: controller
    host_mode: current_ip
    port: 443
    timeout_seconds: 8
    weight: 1

  - name: china-east-tcp-443
    type: remote
    source_type: agent
    source_ref: china-east-01
    target_mode: current_ip
    test:
      type: tcp
      port: 443
      timeout_seconds: 8
    weight: 2

  - name: china-south-tcp-8443
    type: remote
    source_type: agent
    source_ref: china-south-01
    target_mode: current_ip
    test:
      type: tcp
      port: 8443
      timeout_seconds: 8
    weight: 2

  - name: website-health
    type: http
    source_type: controller
    url: https://jp1.example.com/healthz
    expected_status_codes: [200, 204]
    timeout_seconds: 8
    weight: 1

dns_bindings:
  - record_type: A
    record_name: jp1.example.com
    proxied: false
    ttl: 60
    required_for_recovery: true
    create_if_missing: false
```

---

## 39. Example Recovery Timeline

```text
22:00:00 Scheduled check round failed
22:05:00 Scheduled check round failed
22:10:00 Scheduled check round failed
22:10:01 Instance changed from suspect to unhealthy
22:10:02 Recovery job created
22:10:03 Lock acquired
22:10:04 AWS state confirmed: running
22:10:04 Old IP recorded: 13.230.x.x
22:10:05 Stop requested
22:10:37 AWS state confirmed: stopped
22:10:37 Stop hold timer started: 300 seconds
22:15:37 Start requested
22:16:11 AWS state confirmed: running
22:17:41 Boot wait completed
22:17:42 New IP recorded: 54.199.x.x
22:17:43 Cloudflare A record updated
22:18:13 DNS resolution verified
22:18:14 Verification probes started
22:19:00 Verification passed
22:19:01 Recovery marked successful
22:19:01 Cooldown active until 22:49:01
```

---

## 40. Acceptance Criteria

The project is considered complete only when all of the following are true:

1. `docker compose up -d` starts a working application, MySQL, Redis, and optional reverse proxy.
2. The first administrator can sign in.
3. AWS and Cloudflare credentials can be added and tested.
4. Lightsail instances can be discovered and registered.
5. EC2 instances can be discovered and registered.
6. Static IP and Elastic IP configurations are detected and blocked from IP rotation.
7. Multiple probes can be configured.
8. Scheduled checks persist results in MySQL.
9. Failure thresholds and majority logic work correctly.
10. Only one recovery can run for an instance at a time.
11. A full stop/wait/start/new-IP/DNS/verification flow works with mocked providers in automated tests.
12. A real manual Lightsail recovery can be performed with valid credentials.
13. Cloudflare records can be updated or created according to policy.
14. Interrupted recovery jobs resume safely.
15. Daily limits and cooldowns prevent loops.
16. Telegram and webhook notifications work.
17. Logs and audit records contain sufficient diagnostics without leaking secrets.
18. Backup and restore scripts work.
19. Upgrade preserves data.
20. The dashboard is usable on desktop and mobile.
21. The application provides Chinese and English UI text.
22. The repository contains complete documentation and no placeholder core functions.

---

## 41. Non-Goals for Version 1

Do not add unnecessary complexity to the first stable release.

Out of scope unless implemented cleanly after all core requirements:

- Automatic purchase or release of AWS static IPs.
- AWS resource creation.
- EC2 termination.
- Security group management.
- Route53 synchronization.
- Multi-cloud support.
- Billing management.
- Arbitrary command execution on managed instances.
- Automatic Xray or Nginx reconfiguration.

A future optional node agent may report service health or restart approved local services, but the first version must work without an agent on the AWS instance.

---

## 42. Final Required Behavior

Under normal default settings, the application behaves as follows:

```text
Every 5 minutes:
    check every enabled AWS instance through configured probes

If probes are healthy:
    record results
    reset failure counters
    take no recovery action

If a majority of independent probes fail for 3 consecutive rounds:
    reconfirm AWS state
    verify safety limits and eligibility
    acquire an exclusive recovery lock
    stop the instance
    wait until stopped
    keep it stopped for 5 minutes
    start the instance
    wait until running and booted
    obtain the new public IPv4 address
    update all required Cloudflare A records
    verify DNS resolution
    verify service reachability through local and remote probes
    send a result notification
    enter cooldown

If any critical step fails:
    persist the exact failed step
    avoid an immediate restart loop
    notify the operator
    preserve enough state to resume or reconcile safely
```

The implementation must prioritize safe automation over aggressive IP rotation.
