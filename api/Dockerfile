# Multi-stage build for a static, non-root Sill API/front-door binary.
FROM golang:1.26.11-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/sill-server ./cmd/server

FROM alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
# pg_dump and pg_restore run the admin backups; keep them at the compose PostgreSQL major version or newer.
RUN apk add --no-cache ca-certificates postgresql17-client \
  && addgroup -S cms \
  && adduser -S -G cms -H -h /nonexistent cms \
  && mkdir -p /data/media /data/site /data/backups /var/lib/cms/exports \
  && chown cms:cms /data/media /data/site /data/backups /var/lib/cms/exports
COPY --from=build /out/sill-server /usr/local/bin/sill-server
# cms-server is the old binary name, kept for one release.
RUN ln -s sill-server /usr/local/bin/cms-server
ENV MEDIA_DIR=/data/media EXPORT_DIR=/var/lib/cms/exports BACKUP_DIR=/data/backups
USER cms
EXPOSE 8080 8795
ENTRYPOINT ["sill-server"]
