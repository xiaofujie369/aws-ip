FROM golang:1.26.5-alpine3.23 AS gosu-build
RUN GOBIN=/out CGO_ENABLED=0 go install github.com/tianon/gosu@1.19

FROM mysql:8.4.10
USER root
# mysqlsh is not used by the server/backup workflow and currently carries unrelated
# Python CVEs. Replace the entrypoint's gosu helper with a Go 1.26.5 build.
RUN rm -rf /usr/lib/mysqlsh
COPY --from=gosu-build /out/gosu /usr/local/bin/gosu
USER mysql
