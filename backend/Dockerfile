FROM golang:1.26.5-alpine3.23 AS build
WORKDIR /src/backend
RUN apk add --no-cache git ca-certificates
COPY backend/go.mod backend/go.sum* ./
RUN go mod download
COPY backend/ ./
ARG APP_VERSION=dev APP_COMMIT=unknown APP_BUILD_TIME=unknown
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${APP_VERSION} -X main.commit=${APP_COMMIT} -X main.buildTime=${APP_BUILD_TIME}" -o /out/awsair ./cmd/awsair

FROM alpine:3.23.5
RUN apk add --no-cache ca-certificates tzdata wget && addgroup -S -g 10001 awsair && adduser -S -D -H -u 10001 -G awsair awsair
COPY --from=build /out/awsair /usr/local/bin/awsair
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/awsair"]
CMD ["server"]
