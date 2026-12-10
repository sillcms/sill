# Multi-stage build for a static, non-root CMS API/front-door binary.
FROM golang:1.27.0-alpine@sha256:4c9fe60190a2a3350ddc51de80d0224b8a6698d12bdfc999fee45ea9d6c46dbc AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/cms-server ./cmd/server

FROM alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
RUN apk add --no-cache ca-certificates \
  && addgroup -S cms \
  && adduser -S -G cms -H -h /nonexistent cms \
  && mkdir -p /data/media /data/site /var/lib/cms/exports \
  && chown cms:cms /data/media /data/site /var/lib/cms/exports
COPY --from=build /out/cms-server /usr/local/bin/cms-server
ENV MEDIA_DIR=/data/media EXPORT_DIR=/var/lib/cms/exports
USER cms
EXPOSE 8080 8795
ENTRYPOINT ["cms-server"]
