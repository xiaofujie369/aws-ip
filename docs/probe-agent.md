# Remote probe agent

Create an agent in the dashboard and save the one-time token. Deploy in each network/geography that should participate in quorum:

```yaml
services:
  awsair-probe:
    build: ./probe-agent
    restart: unless-stopped
    read_only: true
    security_opt: [no-new-privileges:true]
    cap_drop: [ALL]
    environment:
      CONTROLLER_URL: https://aws.example.com
      PROBE_TOKEN: replace-with-one-time-token
      ALLOWED_PORTS: 80,443,8443
      ALLOW_PRIVATE_TARGETS: "false"
      POLL_INTERVAL: 5s
      HEALTH_BIND: 0.0.0.0:8090
    healthcheck:
      test: [CMD, wget, -q, -O, -, http://127.0.0.1:8090/healthz]
```

The minimal agent image does not include `wget`; use an external orchestrator check or add a suitable health client if using the example healthcheck literally. The controller considers an offline agent unavailable, not a target failure. Agent tokens are stored as SHA-256 hashes. Tasks are leased for 30 seconds, contain only test type/target/configuration, and cannot run commands. Private, loopback, link-local, metadata, multicast, and non-allowed ports are rejected by default.
