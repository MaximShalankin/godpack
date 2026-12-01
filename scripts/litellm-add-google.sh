#!/bin/bash
# litellm-add-google.sh — добавить backend Google (Gemini) в LiteLLM
#. Идемпотентно; ключ читается только из env и не печатается.
#   GEMINI_API_KEY=... scripts/litellm-add-google.sh [--no-restart]
set -euo pipefail

CFG="${GODPACK_CONFIG:-$HOME/.godpack.json}"
YAML_FILE="${LITELLM_YAML:-$HOME/.godpack-services/litellm.yaml}"
MODEL="${GEMINI_MODEL:-gemini-4-carbon}"
NO_RESTART="${NO_RESTART:-0}"
[ "${1:-}" = "--no-restart" ] && NO_RESTART=1
[ -n "${GEMINI_API_KEY:-}" ] || { echo "GEMINI_API_KEY не задан в env" >&2; exit 1; }
[ -f "$CFG" ] || { echo "нет $CFG" >&2; exit 1; }
[ -f "$YAML_FILE" ] || { echo "нет $YAML_FILE" >&2; exit 1; }

export CFG YAML_FILE MODEL GEMINI_API_KEY
python3 - <<'PY'
import json, os, tempfile, time
cfg_path=os.environ['CFG']; yaml_path=os.environ['YAML_FILE']; model=os.environ['MODEL']
key=os.environ['GEMINI_API_KEY']
cfg=json.load(open(cfg_path,encoding='utf-8'))
proxy=cfg.get('proxies',{}).get('litellm')
if not proxy:
    raise SystemExit('нет proxies.litellm — сначала настройте шлюз')
env=proxy.setdefault('env',{})
master=env.get('LITELLM_MASTER_KEY','')
if not master:
    raise SystemExit('нет proxies.litellm.env.LITELLM_MASTER_KEY')
env['GEMINI_API_KEY']=key
cfg.setdefault('backends',{})['google']={
    'ANTHROPIC_BASE_URL':'http://127.0.0.1:4000',
    'ANTHROPIC_AUTH_TOKEN':master,
    'ANTHROPIC_MODEL':model,
    'ANTHROPIC_DEFAULT_OPUS_MODEL':model,
    'ANTHROPIC_DEFAULT_SONNET_MODEL':model,
    'ANTHROPIC_DEFAULT_HAIKU_MODEL':model,
    'CLAUDE_CODE_SUBAGENT_MODEL':model,
    'DISABLE_PROMPT_CACHING':'1',
    '_note':'Google Gemini via LiteLLM',
}
ts=time.strftime('%Y%m%d-%H%M%S')
cfg_bak=cfg_path+'.bak.'+ts
import shutil
shutil.copy2(cfg_path,cfg_bak); os.chmod(cfg_bak,0o600)
fd,tmp=tempfile.mkstemp(prefix='.godpack.json.',dir=os.path.dirname(cfg_path)); os.close(fd)
with open(tmp,'w',encoding='utf-8') as f:
    json.dump(cfg,f,ensure_ascii=False,indent=2); f.write('\n')
os.chmod(tmp,0o600); os.replace(tmp,cfg_path)

text=open(yaml_path,encoding='utf-8').read()
marker='model_name: '+model
if marker in text:
    print('litellm.yaml: deployment уже есть — пропускаю')
else:
    block=(f"  - model_name: {model}\n"
           f"    litellm_params:\n"
           f"      model: gemini/{model}\n"
           f"      api_key: os.environ/GEMINI_API_KEY\n"
           f"      reasoning_effort: medium\n")
    markers=['\nlitellm_settings:', '\ngeneral_settings:', '\nrouter_settings:']
    idxs=[text.find(m) for m in markers if text.find(m)>=0]
    if idxs:
        i=min(idxs)
        text=text[:i]+'\n'+block+text[i:]
    else:
        text=text.rstrip()+'\n\n'+block
    yaml_bak=yaml_path+'.bak.'+ts
    shutil.copy2(yaml_path,yaml_bak); os.chmod(yaml_bak,0o600)
    fd,tmp=tempfile.mkstemp(prefix='.litellm.',dir=os.path.dirname(yaml_path)); os.close(fd)
    with open(tmp,'w',encoding='utf-8') as f: f.write(text)
    os.chmod(tmp,0o600); os.replace(tmp,yaml_path)
    print('litellm.yaml: добавлен deployment',model)
print('config: backends.google + proxies.env.GEMINI_API_KEY; backup',cfg_bak)
PY

if [ "$NO_RESTART" = "1" ]; then
  echo "NO_RESTART: перезапустите LiteLLM вручную"
  exit 0
fi
# рестарт шлюза — через единый владелец launchd-хирургии.
BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
"$BIN" platform ensure-job com.godpack.litellm --restart
echo "LiteLLM restarted via launchd (com.godpack.litellm)"
