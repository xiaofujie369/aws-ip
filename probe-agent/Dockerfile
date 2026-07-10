FROM golang:1.26.5-alpine3.23 AS build
WORKDIR /src
COPY probe-agent/go.mod ./
COPY probe-agent/ ./
ARG APP_VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${APP_VERSION}" -o /out/awsair-probe ./cmd/awsair-probe
FROM alpine:3.23.5
RUN apk add --no-cache ca-certificates tzdata && addgroup -S -g 10001 probe && adduser -S -D -H -u 10001 -G probe probe
COPY --from=build /out/awsair-probe /usr/local/bin/awsair-probe
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["/usr/local/bin/awsair-probe"]
