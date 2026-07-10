# Security policy

Report vulnerabilities privately to the repository owner. Do not include credentials, session cookies, provider tokens, database dumps, or live instance identifiers in a public issue.

The application encrypts provider credentials with AES-256-GCM. Keep `ENCRYPTION_KEY`, `.env`, and backups outside source control and restrict them to mode `0600`. Rotate a provider credential immediately if exposure is suspected. Changing `ENCRYPTION_KEY` without re-encrypting stored data makes existing credentials unreadable.

Run the public dashboard only behind HTTPS, restrict access with firewall rules or an identity-aware proxy where practical, and keep MySQL and Redis on the private Compose network. Use least-privilege AWS and Cloudflare tokens. Never add EC2 terminate, volume, security-group, address-release, or Lightsail resource-deletion permissions.

Supported releases receive security fixes on the latest minor version. Dependency and image scanning run in CI.
