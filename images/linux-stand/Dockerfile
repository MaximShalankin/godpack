# Linux-стенд оффлайн-приёмки godpack.
#
# Чистая Ubuntu + зависимости пакетов ОС (tmux — документированный вход
# бандла, в tarball не входит; python3 — Telegram-stub). Node/npm НЕ
# нужны: Claude CLI ставится нативным бинарём из платформенного tarball'а
# (см. install.sh шаг 4). Бандл монтируется в /bundle (ro),
# сеть у контейнера выключена (--network none): весь Telegram-трафик идёт
# в loopback-stub /stand/tg_stub.py.
#
# Сборка:   docker build -t godpack-linux-stand:local images/linux-stand
# Прогон:   scripts/tests/offline-linux-stand.sh

FROM ubuntu:24.04

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      tmux \
      curl \
      ca-certificates \
      python3 \
    && rm -rf /var/lib/apt/lists/*

# Реалистичный контур — не root.
RUN useradd -m -s /bin/bash stand
USER stand
ENV HOME=/home/stand \
    DISABLE_AUTOUPDATER=1 \
    PATH=/home/stand/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
WORKDIR /home/stand

COPY tg_stub.py /stand/tg_stub.py
COPY e2e.sh /stand/e2e.sh

CMD ["bash", "/stand/e2e.sh"]
