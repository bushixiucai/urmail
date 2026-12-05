# syntax=docker/dockerfile:1.7
# urMail compose skeleton image (Phase 2, ARCH-PLAN §1.1).
# Multi-stage: web build -> Go build -> runtime (debian + postfix + dovecot).
# Single image, multiple commands: urmaild / urmailctl / urmaild-agent /
# postfix / dovecot are all provided by this image (plan §5: split services,
# same image).
#
# Build溯源边界 (plan §1.8): when the build context carries a real .git
# directory, both stages embed the true HEAD stamp / VCS metadata. In a git
# worktree checkout .git is a pointer file, git calls fail, the frontend stamp
# falls back to "compose-skeleton" and Go omits VCS stamps. upgrade.sh gate
# work (Phase 2 continuation) must build from a real clone.

# ---------------------------------------------------------------- web build
FROM node:22-alpine AS web
ARG https_proxy=""
ARG http_proxy=""
ARG NODE_OPTIONS=""
ENV https_proxy=$https_proxy http_proxy=$http_proxy NODE_OPTIONS=$NODE_OPTIONS
WORKDIR /src
COPY .git /src/.git
COPY web/package.json web/package-lock.json /src/web/
RUN apk add --no-cache git \
    && cd web && npm ci --no-audit --no-fund
COPY web/ /src/web/
# npm run build ends with `git rev-parse HEAD > dist/.build-stamp`; when the
# context carries only a worktree .git pointer file that chain fails, so fall
# back to an explicit tsc+vite run with a static stamp (see header note).
RUN cd web && (npm run build || (npx tsc -b && npx vite build && echo "compose-skeleton" > dist/.build-stamp))

# ------------------------------------------------------------- go build
FROM golang:1.27-alpine AS build
ARG VERSION=snapshot
ARG GOPROXY=https://goproxy.cn,direct
ARG GOMAXPROCS=""
ENV GOPROXY=$GOPROXY CGO_ENABLED=0 GOTOOLCHAIN=auto GOMAXPROCS=$GOMAXPROCS
RUN apk add --no-cache git bash make
WORKDIR /src
COPY . /src
COPY --from=web /src/web/dist /src/internal/web/dist
# build-go = frontend-check + compile; the frontend stamp comes from stage 1.
# Cache mounts keep the module and build caches across retries (cold networks).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    make build-go VERSION="$VERSION" DIST=/out/bin \
    && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=${VERSION}" -o /out/bin/urmail ./cmd/urmail \
    && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=${VERSION}" -o /out/bin/urmail-plugin-telegram ./plugins/telegram-bot

# ------------------------------------------------------------- pg16 client tools
FROM postgres:16-bookworm AS pg16
RUN mkdir -p /out/pg16/bin /out/pg16/lib \
    && cp -a /usr/lib/postgresql/16/bin/pg_dump /usr/lib/postgresql/16/bin/pg_restore /out/pg16/bin/ \
    && cp -a /usr/lib/*-linux-gnu/libpq.so.5* /out/pg16/lib/

# ------------------------------------------------------------- runtime
FROM debian:bookworm-slim AS runtime
ARG https_proxy=""
ARG http_proxy=""
RUN apt-get update \
    && env https_proxy=$https_proxy http_proxy=$http_proxy \
       apt-get install -y --no-install-recommends \
         ca-certificates curl bash openssl libpq5 python3 \
         postfix dovecot-core dovecot-imapd dovecot-pop3d dovecot-lmtpd dovecot-sieve \
         dovecot-managesieved dovecot-pgsql \
    && rm -rf /var/lib/apt/lists/* \
    && /usr/bin/python3 -I -c "import json, os, signal, socket, sys"

COPY --from=pg16 /out/pg16/bin/ /usr/bin/
COPY --from=pg16 /out/pg16/lib/ /usr/local/lib/
RUN echo "/usr/local/lib" > /etc/ld.so.conf.d/urmail-pg16.conf \
    && ldconfig \
    && /usr/bin/pg_dump --version | grep -q ' 16\.' \
    && /usr/bin/pg_restore --version | grep -q ' 16\.'

# Reserved uid/gid for the Maildir owner mapping (plan §5 待拍板项): keep a
# stable vmail identity so /srv/urmail/data/mail ownership survives upgrades.
# compose.yaml runs urmaild as 5000:5000, and internal/agentd/peercred.go only
# admits the agent's own euid plus the uid of the "mailinabox" account, so the
# runtime stage must carry that account name on the same reserved uid. The
# dovecot configs keep addressing the mail owner as "vmail", hence a non-unique
# uid alias instead of a rename. Do not relax the peer policy instead.
RUN groupadd -g 5000 vmail && groupadd -o -g 5000 mailinabox \
    && groupadd -g 5001 urmail-mail \
    && useradd -u 5000 -g 5000 -M -N -s /usr/sbin/nologin vmail \
    && useradd -o -u 5000 -g 5000 -M -N -s /usr/sbin/nologin mailinabox \
    && usermod -aG urmail-mail vmail \
    && usermod -aG urmail-mail mailinabox \
    && usermod -aG urmail-mail postfix \
    && usermod -aG urmail-mail dovecot \
    && usermod -aG urmail-mail mail \
    && test "$(id -u mailinabox)" = "5000" && getent passwd mailinabox >/dev/null \
    && test "$(getent group mailinabox | cut -d: -f3)" = "5000" \
    && test "$(getent group urmail-mail | cut -d: -f3)" = "5001" \
    && mkdir -p /srv/urmail/config /srv/urmail/data /srv/urmail/data/mail /srv/urmail/data/sieve /var/lib/urmail /var/lib/urmail-agent /run/urmail \
    && mkdir -p /run/urmail-policy /var/log/urmail \
    && chown 5000:5000 /run/urmail /var/lib/urmail \
    && chown 5000:5001 /run/urmail-policy && chmod 0750 /run/urmail-policy \
    && chown 0:5001 /var/log/urmail && chmod 0750 /var/log/urmail \
    && install -d -o 0 -g 0 -m 0700 /etc/urmail \
    && install -o 0 -g 0 -m 0600 /dev/null /etc/urmail/agent.env

COPY --from=build /out/bin/urmaild /usr/local/bin/urmaild
COPY --from=build /out/bin/urmail /usr/local/bin/urmail
COPY --from=web /src/web/dist /srv/urmail/web
# The cluster bootstrap SQL is read by the PostgreSQL process (uid 70) from a
# bind mount or /usr/share/urmail; a restrictive checkout umask must not make it
# unreadable, so pin the mode in the image and assert it here.
COPY --chmod=0644 internal/db/bootstrap.sql /usr/share/urmail/bootstrap.sql
RUN test "$(stat -c '%a' /usr/share/urmail/bootstrap.sql)" = "644" \
    && test -s /usr/share/urmail/bootstrap.sql
COPY --from=build /out/bin/urmailctl /usr/local/bin/urmailctl
COPY --from=build /out/bin/urmaild-agent /usr/local/bin/urmaild-agent
COPY --from=build /out/bin/urmail-milter /usr/local/bin/urmail-milter
RUN chmod 0755 /usr/local/bin/urmail-milter
COPY --from=build /out/bin/urmail-readproxy /usr/local/bin/urmail-readproxy
RUN chmod 0755 /usr/local/bin/urmail-readproxy
COPY --from=build /out/bin/urmail-plugin-telegram /usr/local/bin/urmail-plugin-telegram
RUN chmod 0755 /usr/local/bin/urmail-plugin-telegram
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod 0755 /usr/local/bin/docker-entrypoint.sh /usr/local/bin/urmaild \
    /usr/local/bin/urmail /usr/local/bin/urmailctl /usr/local/bin/urmaild-agent \
    && ln -sf /usr/local/bin/urmailctl /usr/bin/urmailctl

ENV URMAIL_CONFIG_DIR=/srv/urmail/config
WORKDIR /srv/urmail
# urmaild (no args) serves API+webmail; other services override `command`.
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["urmaild"]
