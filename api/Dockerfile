# Multi-stage build for a static, non-root Sill API/front-door binary.
FROM golang:1.26.12-alpine@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/sill-server ./cmd/server

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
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
