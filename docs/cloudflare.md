# Cloudflare configuration

Create an API token under **My Profile → API Tokens** with:

- Permissions: `Zone / Zone / Read`
- Permissions: `Zone / DNS / Edit`
- Resources: only the exact zones managed by AWSAIR

Copy the token once into Settings. The server encrypts it before storage. Find the zone ID on the zone overview page. Create one DNS binding per `A` or `AAAA` record; public IPv4 recovery normally uses `A`.

The updater uses the saved record ID, falls back to exact type/name lookup, and only creates a missing record when `create_if_missing=true`. It preserves configured TTL, comment, and proxy mode. Successfully updated records are not rolled back to an old dead IP if another optional record fails.

Use `proxied=false` for arbitrary TCP services unless the protocol is supported by Cloudflare Spectrum or an equivalent service. The application never silently changes proxy mode.
