// Панель «Экземпляры» (§11.10): история control plane,
// статусы, spawn нового i001… через outbox. Без innerHTML — только DOM.
'use strict';

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text != null) n.textContent = text;
  return n;
}

function statusColor(status) {
  switch (status) {
    case 'active': return 'var(--ok, #2e7d32)';
    case 'failed': return 'var(--err, #c62828)';
    case 'requested':
    case 'creating': return 'var(--warn, #ef6c00)';
    default: return 'var(--muted, #777)';
  }
}

export function mount(root, api) {
  const head = el('div');
  head.style.display = 'flex';
  head.style.gap = '8px';
  head.style.alignItems = 'center';
  head.style.marginBottom = '10px';

  const title = el('h2', null, 'Экземпляры');
  title.style.margin = '0';
  const refreshBtn = el('button', null, 'Обновить');
  const taskInput = el('input');
  taskInput.placeholder = 'task';
  taskInput.style.minWidth = '180px';
  const zoneInput = el('input');
  zoneInput.placeholder = 'zone, e.g. projects/073/';
  zoneInput.style.minWidth = '180px';
  const backendInput = el('input');
  backendInput.placeholder = 'backend (наследуется)';
  backendInput.style.width = '150px';
  const harnessInput = el('input');
  harnessInput.placeholder = 'harness (наследуется)';
  harnessInput.style.width = '150px';
  const maxTokensInput = el('input');
  maxTokensInput.type = 'number';
  maxTokensInput.min = '0';
  maxTokensInput.placeholder = 'max tokens';
  maxTokensInput.style.width = '110px';
  const spawnBtn = el('button', null, 'Spawn next');
  const note = el('span', 'small muted');
  head.append(title, refreshBtn, taskInput, zoneInput, backendInput, harnessInput, maxTokensInput, spawnBtn, note);

  const list = el('div');
  list.style.display = 'grid';
  list.style.gap = '10px';
  root.append(head, list);

  async function refresh() {
    note.textContent = '';
    let data;
    try {
      data = await api.get('/api/instances');
    } catch (e) {
      note.textContent = 'registry недоступен: ' + e.message;
      return;
    }
    list.replaceChildren();
    const projects = (data && data.projects) || {};
    const names = Object.keys(projects).sort();
    if (!names.length) {
      list.append(el('div', 'small muted', 'История пуста. Spawn создаст i001.'));
      return;
    }
    for (const name of names) {
      const st = projects[name] || {};
      const card = el('section', 'card');
      card.style.padding = '10px';
      const h = el('div');
      h.style.display = 'flex';
      h.style.justifyContent = 'space-between';
      h.append(el('strong', null, name), el('span', 'small muted', 'next=' + (st.next || '—')));
      card.append(h);
      const ids = Object.keys(st.instances || {}).sort();
      if (!ids.length) {
        card.append(el('div', 'small muted', 'нет экземпляров'));
      }
      for (const id of ids) {
        const in_ = st.instances[id] || {};
        const row = el('div');
        row.style.padding = '6px 0';
        row.style.borderTop = '1px solid var(--line, #eee)';
        const line1 = el('div');
        const sid = el('strong', null, in_.id || id);
        sid.style.color = statusColor(in_.status);
        line1.append(sid, document.createTextNode('  ' + (in_.child || '')),
          el('span', 'small muted', '  ' + (in_.status || '')));
        row.append(line1);
        if (in_.path) row.append(el('div', 'small muted', in_.path));
        if (in_.reason) row.append(el('div', 'small muted', 'reason: ' + in_.reason));
        if (in_.error) row.append(el('div', 'small', 'error: ' + in_.error));
        card.append(row);
      }
      list.append(card);
    }
  }

  async function spawn() {
    const sid = api.selectedSession && api.selectedSession();
    if (!sid) {
      note.textContent = 'выбери сессию-родителя слева';
      return;
    }
    const zone = zoneInput.value.trim();
    if (!zone) {
      note.textContent = 'укажи zone (например projects/073/)';
      return;
    }
    const task = taskInput.value.trim() || 'web panel';
    spawnBtn.disabled = true;
    note.textContent = 'ставлю в outbox…';
    try {
      const body = {
        parent_session: sid,
        reason: task,
        zones: { write: [zone] },
      };
      const backend = backendInput.value.trim();
      const harness = harnessInput.value.trim();
      const maxTokens = parseInt(maxTokensInput.value, 10);
      if (backend) body.backend = backend;
      if (harness) body.harness = harness;
      if (maxTokens > 0) body.max_tokens = maxTokens;
      const r = await api.post('/api/instances', body);
      note.textContent = 'queued ' + (r && r.id ? r.id : '');
      setTimeout(refresh, 1500);
    } catch (e) {
      note.textContent = 'spawn: ' + e.message;
    } finally {
      spawnBtn.disabled = false;
    }
  }

  refreshBtn.addEventListener('click', refresh);
  spawnBtn.addEventListener('click', spawn);
  refresh();

  // Live-обновление — пин in.instance.event (Ф3): событие
  // воркера перерисовывает доску с дебаунсом. Поллинг остаётся редким
  // фолбэком на случай пропусков при реконнекте SSE.
  let off = null;
  let pending = 0;
  const scheduleRefresh = () => {
    if (pending) return;
    pending = setTimeout(() => { pending = 0; refresh(); }, 300);
  };
  if (api.on) off = api.on('in.instance.event', scheduleRefresh);
  const t = setInterval(refresh, 30000);
  return () => {
    clearInterval(t);
    if (pending) clearTimeout(pending);
    if (off) off();
  };
}
