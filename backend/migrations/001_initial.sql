CREATE TABLE IF NOT EXISTS schema_migrations (
  version BIGINT PRIMARY KEY, applied_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE users (
  id CHAR(36) PRIMARY KEY, email VARCHAR(255) NOT NULL UNIQUE, password_hash VARCHAR(255) NOT NULL,
  role ENUM('owner','operator','viewer') NOT NULL DEFAULT 'viewer', totp_secret_encrypted TEXT NULL,
  totp_enabled BOOLEAN NOT NULL DEFAULT FALSE, is_active BOOLEAN NOT NULL DEFAULT TRUE,
  must_change_password BOOLEAN NOT NULL DEFAULT FALSE, last_login_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE sessions (
  id CHAR(36) PRIMARY KEY, user_id CHAR(36) NOT NULL, token_hash CHAR(43) NOT NULL UNIQUE,
  csrf_hash CHAR(43) NOT NULL, ip_address VARCHAR(45), user_agent VARCHAR(512), expires_at DATETIME(6) NOT NULL,
  revoked_at DATETIME(6), created_at DATETIME(6) NOT NULL, last_seen_at DATETIME(6) NOT NULL,
  INDEX idx_sessions_user(user_id), INDEX idx_sessions_expiry(expires_at),
  CONSTRAINT fk_sessions_user FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE api_tokens (
  id CHAR(36) PRIMARY KEY, user_id CHAR(36) NOT NULL, name VARCHAR(100) NOT NULL,
  token_prefix VARCHAR(20) NOT NULL, token_hash CHAR(43) NOT NULL UNIQUE, scopes JSON NOT NULL,
  last_used_at DATETIME(6), expires_at DATETIME(6), revoked_at DATETIME(6), created_at DATETIME(6) NOT NULL,
  CONSTRAINT fk_api_tokens_user FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE aws_accounts (
  id CHAR(36) PRIMARY KEY, name VARCHAR(100) NOT NULL UNIQUE,
  auth_type ENUM('access_key','session','assume_role') NOT NULL DEFAULT 'access_key',
  access_key_id_encrypted TEXT, secret_access_key_encrypted TEXT, session_token_encrypted TEXT,
  role_arn VARCHAR(2048), external_id_encrypted TEXT, default_region VARCHAR(64), enabled BOOLEAN NOT NULL DEFAULT TRUE,
  last_test_status VARCHAR(32), last_test_error TEXT, last_tested_at DATETIME(6),
  created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE cloudflare_accounts (
  id CHAR(36) PRIMARY KEY, name VARCHAR(100) NOT NULL UNIQUE, api_token_encrypted TEXT NOT NULL,
  account_id VARCHAR(64), enabled BOOLEAN NOT NULL DEFAULT TRUE, last_test_status VARCHAR(32),
  last_test_error TEXT, last_tested_at DATETIME(6), created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE instances (
  id CHAR(36) PRIMARY KEY, name VARCHAR(100) NOT NULL UNIQUE, provider ENUM('lightsail','ec2') NOT NULL,
  aws_account_id CHAR(36) NOT NULL, region VARCHAR(64) NOT NULL, aws_identifier VARCHAR(255) NOT NULL,
  enabled BOOLEAN NOT NULL DEFAULT TRUE, monitoring_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  auto_recovery_enabled BOOLEAN NOT NULL DEFAULT FALSE, maintenance_mode BOOLEAN NOT NULL DEFAULT FALSE,
  eligibility_status VARCHAR(32) NOT NULL DEFAULT 'unknown', eligibility_error TEXT, aws_state VARCHAR(32),
  health_state VARCHAR(32) NOT NULL DEFAULT 'unknown', current_public_ipv4 VARCHAR(45), previous_public_ipv4 VARCHAR(45),
  consecutive_failures INT NOT NULL DEFAULT 0, consecutive_successes INT NOT NULL DEFAULT 0,
  consecutive_failed_recoveries INT NOT NULL DEFAULT 0, last_checked_at DATETIME(6), last_success_at DATETIME(6),
  last_failure_at DATETIME(6), last_recovery_at DATETIME(6), cooldown_until DATETIME(6), next_check_at DATETIME(6),
  policy_json JSON NOT NULL, version BIGINT NOT NULL DEFAULT 1, created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL,
  UNIQUE KEY uq_provider_resource(provider,aws_account_id,region,aws_identifier), INDEX idx_instances_schedule(enabled,monitoring_enabled,next_check_at),
  CONSTRAINT fk_instances_aws FOREIGN KEY(aws_account_id) REFERENCES aws_accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE dns_bindings (
  id CHAR(36) PRIMARY KEY, instance_id CHAR(36) NOT NULL, cloudflare_account_id CHAR(36) NOT NULL,
  zone_id VARCHAR(64) NOT NULL, record_id VARCHAR(64), record_type VARCHAR(16) NOT NULL DEFAULT 'A', record_name VARCHAR(255) NOT NULL,
  proxied BOOLEAN NOT NULL DEFAULT FALSE, ttl INT NOT NULL DEFAULT 60, comment VARCHAR(255), enabled BOOLEAN NOT NULL DEFAULT TRUE,
  required_for_recovery BOOLEAN NOT NULL DEFAULT TRUE, create_if_missing BOOLEAN NOT NULL DEFAULT FALSE,
  verification_resolvers JSON, last_synced_ip VARCHAR(45), last_sync_status VARCHAR(32), last_sync_error TEXT,
  last_synced_at DATETIME(6), created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL,
  UNIQUE KEY uq_dns_record(cloudflare_account_id,zone_id,record_type,record_name),
  CONSTRAINT fk_dns_instance FOREIGN KEY(instance_id) REFERENCES instances(id) ON DELETE CASCADE,
  CONSTRAINT fk_dns_cf FOREIGN KEY(cloudflare_account_id) REFERENCES cloudflare_accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE probe_agents (
  id CHAR(36) PRIMARY KEY, name VARCHAR(100) NOT NULL UNIQUE, token_prefix VARCHAR(20) NOT NULL,
  token_hash CHAR(43) NOT NULL UNIQUE, region VARCHAR(100), labels_json JSON, enabled BOOLEAN NOT NULL DEFAULT TRUE,
  allowed_ports_json JSON, last_seen_at DATETIME(6), last_ip VARCHAR(45), version VARCHAR(64), created_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE probe_definitions (
  id CHAR(36) PRIMARY KEY, instance_id CHAR(36) NOT NULL, name VARCHAR(100) NOT NULL,
  probe_type VARCHAR(32) NOT NULL, source_type VARCHAR(32) NOT NULL DEFAULT 'controller', source_ref VARCHAR(255),
  enabled BOOLEAN NOT NULL DEFAULT TRUE, required BOOLEAN NOT NULL DEFAULT FALSE, weight DECIMAL(8,3) NOT NULL DEFAULT 1,
  config_json JSON NOT NULL, created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL,
  UNIQUE KEY uq_instance_probe(instance_id,name), CONSTRAINT fk_probe_instance FOREIGN KEY(instance_id) REFERENCES instances(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE check_rounds (
  id CHAR(36) PRIMARY KEY, instance_id CHAR(36) NOT NULL,
  trigger_type ENUM('scheduled','manual','recovery_verification','api') NOT NULL, status ENUM('running','completed','failed','cancelled') NOT NULL,
  success_weight DECIMAL(10,3) NOT NULL DEFAULT 0, failure_weight DECIMAL(10,3) NOT NULL DEFAULT 0,
  unavailable_weight DECIMAL(10,3) NOT NULL DEFAULT 0, decision VARCHAR(32), started_at DATETIME(6) NOT NULL,
  finished_at DATETIME(6), error TEXT, INDEX idx_round_instance_time(instance_id,started_at),
  CONSTRAINT fk_round_instance FOREIGN KEY(instance_id) REFERENCES instances(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE probe_results (
  id CHAR(36) PRIMARY KEY, check_round_id CHAR(36) NOT NULL, instance_id CHAR(36) NOT NULL,
  probe_definition_id CHAR(36) NOT NULL, success BOOLEAN NOT NULL, available BOOLEAN NOT NULL DEFAULT TRUE,
  latency_ms INT, resolved_ip VARCHAR(45), http_status INT, error_category VARCHAR(64), error_message TEXT,
  metadata_json JSON, checked_at DATETIME(6) NOT NULL, INDEX idx_results_instance_time(instance_id,checked_at),
  CONSTRAINT fk_result_round FOREIGN KEY(check_round_id) REFERENCES check_rounds(id) ON DELETE CASCADE,
  CONSTRAINT fk_result_instance FOREIGN KEY(instance_id) REFERENCES instances(id) ON DELETE CASCADE,
  CONSTRAINT fk_result_probe FOREIGN KEY(probe_definition_id) REFERENCES probe_definitions(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE recovery_jobs (
  id CHAR(36) PRIMARY KEY, instance_id CHAR(36) NOT NULL, idempotency_key VARCHAR(128),
  trigger_type ENUM('automatic','manual','api') NOT NULL, reason VARCHAR(64) NOT NULL, status VARCHAR(32) NOT NULL,
  current_step VARCHAR(64) NOT NULL, old_ip VARCHAR(45), new_ip VARCHAR(45), attempt INT NOT NULL DEFAULT 1,
  requested_by_user_id CHAR(36), started_at DATETIME(6) NOT NULL, finished_at DATETIME(6), heartbeat_at DATETIME(6),
  cooldown_until DATETIME(6), error_category VARCHAR(64), error_message TEXT, context_json JSON,
  active_slot TINYINT GENERATED ALWAYS AS (IF(status IN ('queued','running','verifying'),1,NULL)) STORED,
  created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL,
  UNIQUE KEY uq_recovery_idempotency(idempotency_key), UNIQUE KEY uq_active_recovery(instance_id,active_slot),
  INDEX idx_recovery_instance_time(instance_id,started_at),
  CONSTRAINT fk_recovery_instance FOREIGN KEY(instance_id) REFERENCES instances(id),
  CONSTRAINT fk_recovery_user FOREIGN KEY(requested_by_user_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE recovery_events (
  id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, recovery_job_id CHAR(36) NOT NULL, step VARCHAR(64) NOT NULL,
  status VARCHAR(32) NOT NULL, message TEXT, metadata_json JSON, created_at DATETIME(6) NOT NULL,
  INDEX idx_recovery_events(recovery_job_id,created_at), CONSTRAINT fk_event_job FOREIGN KEY(recovery_job_id) REFERENCES recovery_jobs(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE dns_updates (
  id CHAR(36) PRIMARY KEY, recovery_job_id CHAR(36), dns_binding_id CHAR(36) NOT NULL, old_ip VARCHAR(45), new_ip VARCHAR(45) NOT NULL,
  status VARCHAR(32) NOT NULL, provider_request_id VARCHAR(255), error_message TEXT, created_at DATETIME(6) NOT NULL, finished_at DATETIME(6),
  INDEX idx_dns_updates(dns_binding_id,created_at), CONSTRAINT fk_dns_update_job FOREIGN KEY(recovery_job_id) REFERENCES recovery_jobs(id),
  CONSTRAINT fk_dns_update_binding FOREIGN KEY(dns_binding_id) REFERENCES dns_bindings(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE notification_channels (
  id CHAR(36) PRIMARY KEY, name VARCHAR(100) NOT NULL, type ENUM('telegram','webhook','smtp') NOT NULL,
  config_encrypted TEXT NOT NULL, enabled BOOLEAN NOT NULL DEFAULT TRUE, events_json JSON NOT NULL,
  created_at DATETIME(6) NOT NULL, updated_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE notification_deliveries (
  id CHAR(36) PRIMARY KEY, channel_id CHAR(36) NOT NULL, event_key VARCHAR(255) NOT NULL, event_type VARCHAR(64) NOT NULL,
  status VARCHAR(32) NOT NULL, attempt INT NOT NULL DEFAULT 0, last_error TEXT, next_attempt_at DATETIME(6),
  created_at DATETIME(6) NOT NULL, delivered_at DATETIME(6), UNIQUE KEY uq_delivery_dedupe(channel_id,event_key),
  CONSTRAINT fk_delivery_channel FOREIGN KEY(channel_id) REFERENCES notification_channels(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE audit_logs (
  id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY, actor_type VARCHAR(32) NOT NULL, actor_id VARCHAR(64), action VARCHAR(128) NOT NULL,
  resource_type VARCHAR(64), resource_id VARCHAR(64), ip_address VARCHAR(45), user_agent VARCHAR(512), result VARCHAR(32) NOT NULL,
  metadata_json JSON, created_at DATETIME(6) NOT NULL, INDEX idx_audit_time(created_at), INDEX idx_audit_resource(resource_type,resource_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE idempotency_keys (
  actor_id VARCHAR(64) NOT NULL, operation VARCHAR(64) NOT NULL, idempotency_key VARCHAR(128) NOT NULL,
  status_code INT NOT NULL, response_json JSON NOT NULL, created_at DATETIME(6) NOT NULL,
  PRIMARY KEY(actor_id,operation,idempotency_key), INDEX idx_idempotency_created(created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE probe_tasks (
  id CHAR(36) PRIMARY KEY, agent_id CHAR(36) NOT NULL, probe_definition_id CHAR(36) NOT NULL, check_round_id CHAR(36) NULL,
  payload_json JSON NOT NULL, status ENUM('queued','leased','completed','expired') NOT NULL DEFAULT 'queued', lease_until DATETIME(6),
  result_json JSON, created_at DATETIME(6) NOT NULL, completed_at DATETIME(6), INDEX idx_agent_tasks(agent_id,status,created_at),
  CONSTRAINT fk_task_agent FOREIGN KEY(agent_id) REFERENCES probe_agents(id), CONSTRAINT fk_task_probe FOREIGN KEY(probe_definition_id) REFERENCES probe_definitions(id),
  CONSTRAINT fk_task_round FOREIGN KEY(check_round_id) REFERENCES check_rounds(id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
