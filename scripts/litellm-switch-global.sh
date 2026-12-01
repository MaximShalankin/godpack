#!/bin/bash
# litellm-switch-global.sh — P5: перевести глобальный ~/.claude/settings.json
# на LiteLLM-шлюз. Снимок исходника — в canary-guard (0600).
#   apply   — base/master/models на шлюз (сохраняя прочие env/hooks)
#   restore — вернуть снимок
#
# Для scratch-тестов пути и URL переопределяются GODPACK_CONFIG,
# GODPACK_CLAUDE_SETTINGS, GODPACK_SETTINGS_SNAPSHOT и GODPACK_LITELLM_URL.
set -euo pipefail

SETTINGS="${GODPACK_CLAUDE_SETTINGS:-$HOME/.claude/settings.json}"
SNAP="${GODPACK_SETTINGS_SNAPSHOT:-$HOME/.godpack-logs/canary-guard/settings.pre-litellm.json}"
GODPACK="${GODPACK_CONFIG:-$HOME/.godpack.json}"
LITELLM_URL="${GODPACK_LITELLM_URL:-http://127.0.0.1:4000}"

case "${1:-apply}" in
apply)
  [ -f "$SETTINGS" ] || { echo "нет $SETTINGS" >&2; exit 1; }
  [ -f "$GODPACK" ] || { echo "нет $GODPACK" >&2; exit 1; }
  mkdir -p "$(dirname "$SNAP")"; chmod 700 "$(dirname "$SNAP")"
  CUR_BASE="$(jq -r '.env.ANTHROPIC_BASE_URL // empty' "$SETTINGS" 2>/dev/null || true)"
  if [ "$CUR_BASE" = "$LITELLM_URL" ] && [ ! -f "$SNAP" ]; then
    echo "settings уже указывают на $LITELLM_URL, а снимка $SNAP нет — откат невозможен; передай GODPACK_SETTINGS_SNAPSHOT со старым файлом" >&2
    exit 1
  fi
  if [ "$CUR_BASE" != "$LITELLM_URL" ]; then
    # Свежий снимок именно «до переезда»; старый сохраняем с timestamp.
    if [ -f "$SNAP" ]; then cp -p "$SNAP" "$SNAP.$(date +%Y%m%d-%H%M%S)" 2>/dev/null || true; fi
    cp -p "$SETTINGS" "$SNAP"
    chmod 600 "$SNAP"
  fi
  export GODPACK_CONFIG="$GODPACK" GODPACK_CLAUDE_SETTINGS="$SETTINGS" GODPACK_LITELLM_URL="$LITELLM_URL"
  python3 - <<'PY'
import json, os, tempfile, urllib.request
cfg=json.load(open(os.environ['GODPACK_CONFIG'],encoding='utf-8'))
master=cfg['proxies']['litellm']['env']['LITELLM_MASTER_KEY']
base=os.environ['GODPACK_LITELLM_URL'].rstrip('/')
try:
    req=urllib.request.Request(base+'/health/liveliness',headers={'Authorization':'Bearer '+master})
    urllib.request.urlopen(req,timeout=2).read()
except Exception as e:
    raise SystemExit('LiteLLM health не отвечает: %s' % e)
p=os.environ['GODPACK_CLAUDE_SETTINGS']
s=json.load(open(p,encoding='utf-8'))
env=s.setdefault('env',{})
env['ANTHROPIC_BASE_URL']=base
env['ANTHROPIC_AUTH_TOKEN']=master
env.pop('ANTHROPIC_API_KEY',None)
env['ANTHROPIC_MODEL']='glm-5.1'
env['ANTHROPIC_DEFAULT_OPUS_MODEL']='glm-5.1'
env['ANTHROPIC_DEFAULT_SONNET_MODEL']='glm-5.1'
env['ANTHROPIC_DEFAULT_HAIKU_MODEL']='kimi-k2.6'
env['ANTHROPIC_SMALL_FAST_MODEL']='kimi-k2.6'
env['CLAUDE_CODE_SUBAGENT_MODEL']='glm-5.1'
fd,tmp=tempfile.mkstemp(prefix='.settings.',dir=os.path.dirname(p)); os.close(fd)
with open(tmp,'w',encoding='utf-8') as f:
    json.dump(s,f,ensure_ascii=False,indent=2); f.write('\n')
os.chmod(tmp,0o600); os.replace(tmp,p)
print('global settings -> LiteLLM (glm-5.1, haiku kimi-k2.6)')
PY
  ;;
restore)
  [ -f "$SNAP" ] || { echo "нет снимка $SNAP" >&2; exit 1; }
  cp -p "$SNAP" "$SETTINGS"; chmod 600 "$SETTINGS"
  echo "global settings restored from $SNAP"
  ;;
*)
  echo "usage: $0 apply|restore" >&2; exit 1 ;;
esac
