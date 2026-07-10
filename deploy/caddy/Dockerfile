FROM golang:1.26.5-alpine3.23 AS build
RUN GOBIN=/out CGO_ENABLED=0 go install github.com/caddyserver/caddy/v2/cmd/caddy@v2.11.4

FROM alpine:3.23.5
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 caddy \
    && adduser -S -D -H -u 10001 -G caddy caddy \
    && mkdir -p /data /config /etc/caddy \
    && chown -R caddy:caddy /data /config /etc/caddy
COPY --from=build /out/caddy /usr/local/bin/caddy
USER 10001:10001
ENV XDG_CONFIG_HOME=/config XDG_DATA_HOME=/data
ENTRYPOINT ["caddy"]
CMD ["run","--config","/etc/caddy/Caddyfile","--adapter","caddyfile"]
