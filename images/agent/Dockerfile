# Образ агента для Docker-сессий godpack.
#
# Образ несёт ТОЛЬКО агент-CLI и утилиты. Код godpack в образ не входит:
# Linux-бинарь `godpack-linux-<arch>` собирается из того же коммита, что
# listener, и монтируется ro в /usr/local/bin/godpack (build-hash
# handshake). Поэтому образ пересобирается только при смене pinned
# CLAUDE_CLI_VERSION/базового образа, а не на каждый коммит godpack.
#
# Сборка:  godpack image build        (или docker build …)
# Пины:    ARG CLAUDE_CLI_VERSION и ARG GO_VERSION — должны совпадать с
#          internal/container.ClaudeCLIVersion / GoVersion (пин в репо,
#          проверяется тестами).
#
# non-root обязателен: claude CLI отказывается от
# --dangerously-skip-permissions под root.
# DISABLE_AUTOUPDATER обязателен: npm-prefix у non-root не writable,
# автообновление иначе сыпет ошибкой в pane.

FROM node:22-bookworm-slim

ARG CLAUDE_CLI_VERSION=2.1.312
#: toolchain для Go-проектов — без него дети не могли
# собирать/тестировать внутри контейнера (go.mod проекта: go 1.24).
ARG GO_VERSION=1.24.10

ENV DISABLE_AUTOUPDATER=1

RUN apt-get update && apt-get install -y --no-install-recommends \
      git \
      ripgrep \
      jq \
      ca-certificates \
      curl \
      util-linux \
      procps \
      python3 \
    && rm -rf /var/lib/apt/lists/*

# Go toolchain из официального tarball (мульти-арч через TARGETARCH).
ARG TARGETARCH
RUN curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-${TARGETARCH}.tar.gz" \
      | tar -C /usr/local -xz
ENV PATH="/usr/local/go/bin:${PATH}"

RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_CLI_VERSION}"

# (аудит beta F7): setuid-бинари из базового образа (mount, su,
# passwd и пр.) агенту не нужны и с cap-drop ALL + no-new-privileges —
# мёртвый вес. Биты снимаем, утилиты остаются для tooling.
RUN find /usr/bin /bin /usr/sbin /sbin -perm /6000 -type f -exec chmod ug-s {} + 2>/dev/null || true

# uid 1000 (node) — совместим с Docker Desktop на macOS/Linux-хостах.
USER node
WORKDIR /home/node
ENV HOME=/home/node
