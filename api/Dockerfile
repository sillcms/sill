# Multi-stage build for a static, non-root CMS API/front-door binary.
FROM golang:1.26.11-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/cms-server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates \
  && addgroup -S cms \
  && adduser -S -G cms -H -h /nonexistent cms \
  && mkdir -p /data/media \
  && chown cms:cms /data/media
COPY --from=build /out/cms-server /usr/local/bin/cms-server
ENV MEDIA_DIR=/data/media
USER cms
EXPOSE 8080 8795
ENTRYPOINT ["cms-server"]
