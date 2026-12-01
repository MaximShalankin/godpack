# Egress-образ godpack: squid-фильтр для контейнерных
# сессий. Контейнеры агентов живут во внутренней сети godpack-agents без
# прямого egress'а; этот прокси — единственная точка выхода (CONNECT +
# plain HTTP) с ACL по адресату и access.log.
#
#: ACL/уровни НЕ зашиты в образ — squid.conf здесь лишь
# include /etc/squid/godpack/policy.conf; политику генерирует reconciler
# (internal/container/egress_policy.go) и монтирует ro каталогом.
#
# Сборка:  godpack image build-egress   (или docker build …)
# Пин:     ARG SQUID_TAG — должен совпадать с container.EgressSquidTag
#          (тот же пин в репо; проверяется тестом, как CLAUDE_CLI_VERSION).
#
# Entrypoint/Cmd базового образа НЕ переопределяем: entrypoint.sh готовит
# каталоги, дефолтный Cmd уже `-f /etc/squid/squid.conf -NYC` (foreground,
# -N). Своего CMD с daemonize быть не должно — контейнер завершится (P0
# грабля 3).

ARG SQUID_TAG=6.6-24.04_beta
FROM ubuntu/squid:${SQUID_TAG}

COPY squid.conf /etc/squid/squid.conf
