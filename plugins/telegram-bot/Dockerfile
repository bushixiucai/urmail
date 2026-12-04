# syntax=docker/dockerfile:1.7
# Multi-stage build for the official urMail.cn Telegram Bot out-of-container plugin.

FROM golang:1.27-alpine AS builder
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=$GOPROXY CGO_ENABLED=0 GOTOOLCHAIN=auto
RUN apk add --no-cache ca-certificates
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY plugins/telegram-bot/ ./plugins/telegram-bot/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/telegram-bot ./plugins/telegram-bot

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S urmail \
    && adduser -S -G urmail -H -D urmail-plugin

COPY --from=builder /out/telegram-bot /usr/local/bin/telegram-bot
COPY plugins/telegram-bot/manifest.json /etc/urmail-plugin/manifest.json

USER urmail-plugin
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/telegram-bot"]
