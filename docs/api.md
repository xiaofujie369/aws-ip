# API notes

The REST base path is `/api/v1`. Browser sessions use an HTTP-only SameSite cookie and require the `X-CSRF-Token` returned by login on every mutation. Automation uses a bearer token with the necessary scopes. Manual recover/start/stop operations require an `Idempotency-Key` header.

Recovery events are available as JSON at `GET /recoveries/{id}/events` and as server-sent events at `GET /recoveries/{id}/stream`. API errors use `{ "error": { "code": "...", "message": "..." } }`.

See `openapi.yaml` for route definitions.
