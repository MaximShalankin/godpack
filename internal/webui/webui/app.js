'use strict';

//: сервер подставляет в этот файл собственную сборку бинаря
// (handleAsset заменяет плейсхолдер при отдаче). КЭШИРОВАННЫЙ app.js несёт
// СВОЙ старый build — watchdog сравнивает его с /api/health.build и
// перезагружает вкладку, а бейдж в топбаре показывает версию глазами.
const OWN_BUILD = '__GODPACK_BUILD__';
// Версия статики из свежего (no-store) HTML — для cache-busting URL
// динамических импортов (ES-модули аддонов).
const ASSET_V = (() => {
  try {
    const m = document.querySelector('meta[name="godpack-asset-v"]');
    return (m && m.content) || '';
  } catch (_) { return ''; }
})();
// ES-модули аддонов тоже версионируются: встроенные аддоны — часть бинаря,
// без ?v= их кэш переживает деплой (дисковым не мешает: у них max-age=60).
function addonModuleURL(id, entry) {
  const base = `/addons/${id}/${entry}`;
  return ASSET_V ? base + '?v=' + encodeURIComponent(ASSET_V) : base;
}

//: токен больше не встраивается в HTML. Источники по приоритету:
// #token= в URL (от `godpack ui`; сразу вычищается из адресной строки) →
// localStorage → форма логина. Токен owner/observer определяет сервер.
let TOKEN = '';
try { TOKEN = localStorage.getItem('godpack.token') || ''; } catch (_) { /* noop */ }
(function bootstrapToken() {
  const h = location.hash || '';
  const m = h.match(/(?:^#|&)token=([^&]+)/);
  if (!m) return;
  TOKEN = decodeURIComponent(m[1]);
  try { localStorage.setItem('godpack.token', TOKEN); } catch (_) { /* noop */ }
  // вычистить токен из hash, сохранив прочие параметры (#view=…)
  const rest = h.replace(/([#&])token=[^&]*/, '$1').replace(/^#&/, '#').replace(/[#&]$/, '');
  history.replaceState(null, '', location.pathname + location.search + (rest === '#' ? '' : rest));
})();

//: токен обновили/очистили в другой вкладке того же профиля —
// эта не должна доживать на старом токене в памяти (401-петля). Перезаход
// перечитает localStorage. Событие storage приходит только ДРУГИМ вкладкам.
try {
  window.addEventListener('storage', (e) => {
    if (e.key === 'godpack.token') location.reload();
  });
} catch (_) { /* noop */ }

const $ = (sel) => document.querySelector(sel);

// renderLogin — экран ввода токена (owner-токен из ~/.godpack/api-token
// или observer-токен от владельца). Показывается когда токена нет или
// API ответил 401.
function renderLogin(msg) {
  const app = $('#app');
  if (!app) return;
  //: форма уже показана — НЕ перерисовываем. Параллельные
  // поллеры (sessions/events/detail) при протухшем токене ловят 401
  // почти одновременно; перерисовка сбрасывала уже введённый токен, и
  // «login не помогал».
  const shown = app.querySelector('.login-box');
  if (shown) {
    if (msg) {
      const p = shown.querySelector('p');
      if (p) p.textContent = msg;
    }
    return;
  }
  app.innerHTML = '';
  const box = document.createElement('div');
  box.className = 'login-box';
  const h = document.createElement('h2');
  h.textContent = 'godpack console';
  const p = document.createElement('p');
  p.textContent = msg || 'Введите токен доступа (owner — из ~/.godpack/api-token, observer — выдан владельцем):';
  const form = document.createElement('form');
  const input = document.createElement('input');
  input.type = 'password';
  input.placeholder = 'токен';
  input.autocomplete = 'off';
  input.size = 50;
  const btn = document.createElement('button');
  btn.type = 'submit';
  btn.textContent = 'Войти';
  form.append(input, btn);
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    const t = input.value.trim();
    if (!t) return;
    try { localStorage.setItem('godpack.token', t); } catch (_) { /* noop */ }
    location.reload();
  });
  box.append(h, p, form);
  app.appendChild(box);
}

let actionPoll = null;
let actionAudio = { source: '', blob: null, url: '', name: '' };
let actionAudioRequest = 0;

const state = {
  sessions: [],
  backends: [],
  // Дерево «провайдер → модели» для группировки выбора.
  backendModels: {},
  scheduleSession: null,
  // Форма автоматизаций (slice 7): схема действий приходит из
  // /api/automations/schema; состояние действия — отдельно от DOM, чтобы
  // форма и JSON были одним черновиком.
  automationSchema: null,
  scheduleAction: {},
  scheduleExtras: { top: {}, action: {} },
  scheduleRawTrigger: null,
  schedulePreset: '',
  scheduleSuggestedName: '',
  scheduleValidate: false,
  scheduleErrors: [],
  scheduleJSONValid: true,
  scheduleJSONDirty: false,
  scheduleJSONTimer: null,
  settingsBackend: '',
  feed: null,
  selected: null,
  detail: null,
  events: new Map(),
  lastEventSeq: 0,
  oldestSeq: 0,
  hasMore: false,
  pendingKey: null,
  filter: 'active',
  search: '',
  loadingSessions: false,
  // sid запроса в полёте ('' — нет). Не bool: ответ старой сессии не должен
  // ни попадать в таймлайн новой, ни сбрасывать её guard.
  eventsFor: '',
  detailFor: '',
  // Поколение запросов: ответ прошлой загрузки (даже той же сессии после
  // A→B→A) не должен применяться поверх более свежего.
  eventsReq: 0,
  detailReq: 0,
  attachments: [],
  filePreview: null,
  fileViewAttachment: null,
  fileViewMarkdown: false,
  view: 'overview',
  inspectorHidden: false,
  inlineResults: [],
  lastLoadedAt: 0,
  fatal: '',
  // Страница «Пины» (Ф3).
  pins: {
    catalog: [], wires: [], streamPin: '', streamOff: null,
    streamEvents: 0, editing: null,
  },
};

// Единый словарь состояний (P4.2): человекочитаемый русский
// текст для всех экранов; сырой id остаётся в title/tooltip.
const STATE_RU = {
  question: 'вопрос',
  error: 'ошибка',
  working: 'работает',
  draft: 'черновик',
  idle: 'простой',
  done: 'готово',
  unknown: 'неизвестно',
};

function stateRu(st) {
  return STATE_RU[st] || STATE_RU.unknown;
}

// --- P4: командная палитра (Ctrl/Cmd+K) -------------------
// Единый словарь команд сессии (P4.3): палитра, чипсы composer и подписи
// кнопок инспектора берут команды отсюда — чтобы состав не расходился.
// chip: показывать в slash-bar; short: подпись кнопки инспектора.
const SESSION_COMMANDS = [
  { cmd: '/pwd', label: 'Рабочий каталог', action: 'pwd', chip: true, short: 'Каталог' },
  { cmd: '/last', label: 'Последний ответ', action: 'last', chip: true, short: 'Ответ' },
  { cmd: '/compact', label: 'Сжать контекст', action: 'compact', chip: true, short: 'Сжать' },
  { cmd: '/context', label: 'Контекст сессии', action: 'context', chip: true, short: 'Контекст' },
  { cmd: '/stats', label: 'Статистика', action: 'stats', chip: true, short: 'Статистика' },
  { cmd: '/diff', label: 'Дифф изменений', action: 'diff', chip: false, short: 'Дифф' },
  { cmd: '/backend', label: 'Сменить backend (аргумент)', action: null, chip: true, short: null },
];

// P4.3: чипсы композера и подписи инспектора из словаря, не из HTML.
function renderCommandSurfaces() {
  const bar = document.querySelector('.slash-bar');
  if (bar) {
    bar.replaceChildren();
    for (const c of SESSION_COMMANDS.filter((x) => x.chip)) {
      const b = el('button', '', c.cmd);
      b.type = 'button';
      b.dataset.cmd = c.cmd;
      b.title = c.label;
      addIconTo(b, c.cmd.replace(/^\//, ''));
      b.addEventListener('click', () => {
        const input = $('#input');
        input.value = c.cmd + ' ';
        input.focus();
      });
      bar.appendChild(b);
    }
  }
  for (const btn of document.querySelectorAll('.actions-grid button[data-action]')) {
    const c = SESSION_COMMANDS.find((x) => x.action === btn.dataset.action);
    if (c && c.short) btn.textContent = c.short;
  }
}

function el(tag, cls, text) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

// ---: pixel icons (design assets, light/dark) -------------
const BACKEND_ICON_SIGN = {
  ds: 'deepseek', deepseek: 'deepseek',
  claude: 'claude', codex: 'codex', opencode: 'opencode',
  qwen: 'qwen', kimi: 'kimi', glm: 'glm',
  lmstudio: 'lmstudio', omlx: 'omlx', gpu: 'gpu',
  generic: 'generic',
};
const HARNESS_ICON_SIGN = {
  '': 'claude', claudecode: 'claude', opencode: 'opencode', generic: 'generic',
};

// Порядок колонок в tgtmux-sprite.webp (design manifest, 11×2).
const ICON_COL = {
  codex: 0, claude: 1, deepseek: 2, opencode: 3, qwen: 4, kimi: 5,
  glm: 6, lmstudio: 7, omlx: 8, gpu: 9, generic: 10,
};

function iconNode(sign, cls) {
  const wrap = el('span', cls || 'backend-icon');
  wrap.style.setProperty('--icon-col', String(ICON_COL[sign] ?? ICON_COL.generic));
  wrap.title = sign;
  wrap.setAttribute('role', 'img');
  wrap.setAttribute('aria-label', sign);
  return wrap;
}

function backendIconNode(backend) {
  const key = String(backend || '').toLowerCase();
  return iconNode(BACKEND_ICON_SIGN[key] || 'generic', 'backend-icon');
}

function harnessIconNode(harness) {
  const key = String(harness || '').toLowerCase();
  return iconNode(HARNESS_ICON_SIGN[key] || 'generic', 'harness-icon');
}

// ---: navigation/action icons (one WebP sprite 25×2) ---
const UI_ICON_COL = {
  overview: 0, sessions: 1, pins: 2, city: 3, instances: 4, tickets: 5, waves: 18,
  settings: 6, theme: 7, schedule: 8, inspector: 9, stop: 10,
  refresh: 11, search: 12, plus: 13, send: 14, pwd: 15, last: 16,
  compact: 17, context: 18, stats: 19, enter: 20, attach: 21,
  photo: 22, voice: 23, backend: 24,
};

function uiIconNode(name) {
  const wrap = el('span', 'ui-icon');
  wrap.style.setProperty('--ui-col', String(UI_ICON_COL[name] ?? 0));
  wrap.title = name;
  wrap.setAttribute('role', 'img');
  wrap.setAttribute('aria-label', name);
  return wrap;
}

function addIconTo(node, name, opts = {}) {
  if (!node || UI_ICON_COL[name] === undefined) return;
  if (node.querySelector(':scope > .ui-icon')) return;
  node.classList.add('with-icon');
  if (opts.replace) node.textContent = '';
  node.prepend(uiIconNode(name));
}

function wrapSelectWithIcon(selector, name) {
  const sel = document.querySelector(selector);
  if (!sel || sel.closest('.select-with-icon')) return;
  const wrap = el('span', 'select-with-icon');
  sel.parentNode.insertBefore(wrap, sel);
  wrap.appendChild(uiIconNode(name));
  wrap.appendChild(sel);
}

function decorateUiIcons() {
  addIconTo($('#tab-overview'), 'overview');
  addIconTo($('#tab-sessions'), 'sessions');
  addIconTo($('#tab-pins'), 'pins');
  addIconTo($('#tab-automations'), 'schedule');
  for (const tab of document.querySelectorAll('#tabs .tab[data-pagekey]')) {
    const sign = String(tab.dataset.pagekey || '').split(':')[0];
    addIconTo(tab, sign);
  }

  addIconTo($('#settings-open'), 'settings');
  addIconTo($('#theme-toggle'), 'theme');

  addIconTo($('#schedule-header-open'), 'schedule');
  addIconTo($('#inspector-toggle'), 'inspector');
  addIconTo($('#stop'), 'stop');
  addIconTo($('#refresh'), 'refresh');

  const search = $('#search');
  if (search && !search.parentNode.querySelector(':scope > .search-icon')) {
    const icon = uiIconNode('search');
    icon.classList.add('search-icon');
    search.parentNode.insertBefore(icon, search);
  }
  addIconTo($('#new-session'), 'plus', { replace: true });
  addIconTo($('#send'), 'send');

  for (const btn of document.querySelectorAll('.slash-bar button[data-cmd]')) {
    addIconTo(btn, String(btn.dataset.cmd || '').replace(/^\//, ''));
  }
  for (const btn of document.querySelectorAll('.actions-grid button[data-action]')) {
    addIconTo(btn, String(btn.dataset.action || ''));
  }
  addIconTo($('#attach'), 'attach');
  addIconTo($('#send-file'), 'photo');
  wrapSelectWithIcon('#audio-select', 'voice');
  wrapSelectWithIcon('#backend-select', 'backend');
}

function fmtAge(iso) {
  if (!iso) return '—';
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return '—';
  let d = Math.max(0, Date.now() - t) / 1000;
  if (d < 60) return `${Math.floor(d)}с`;
  if (d < 3600) return `${Math.floor(d / 60)}м`;
  if (d < 86400) return `${Math.floor(d / 3600)}ч${String(Math.floor(d / 60) % 60).padStart(2, '0')}м`;
  return `${Math.floor(d / 86400)}д`;
}

function fmtTime(iso) {
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return '';
  return new Date(t).toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

function fmtCount(n) {
  if (!Number.isFinite(n)) return '—';
  return Number(n).toLocaleString('ru-RU');
}

function fmtTokens(n) {
  if (!Number.isFinite(n) || n <= 0) return '0';
  if (n >= 1e9) return (n / 1e9).toFixed(2).replace(/\.?0+$/, '') + 'B';
  if (n >= 1e6) return (n / 1e6).toFixed(2).replace(/\.?0+$/, '') + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(n >= 1e5 ? 0 : 1).replace(/\.0$/, '') + 'k';
  return String(Math.round(n));
}


function plural(n, one, few, many) {
  const a = Math.abs(n) % 100;
  const b = a % 10;
  if (a >= 11 && a <= 14) return many;
  if (b === 1) return one;
  if (b >= 2 && b <= 4) return few;
  return many;
}

function fmtDurationSince(iso) {
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return '—';
  const s = Math.max(0, (Date.now() - t) / 1000);
  if (s < 60) return `${Math.floor(s)}с`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}м`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}ч ${m % 60}м`;
  return `${Math.floor(h / 24)}д ${h % 24}ч`;
}

function metricsOf(s) {
  return (s && s.metrics) || {};
}

function metricsReady(s) {
  return !!(s && s.metrics && s.metrics.ready);
}

function metricsLine(s) {
  const m = metricsOf(s);
  if (!metricsReady(s)) {
    return (s.state === 'done' || s.state === 'idle') ? '—' : 'метрики…';
  }
  return `${fmtCount(m.actions || 0)}д · ${fmtTokens(m.tokens_in)}/${fmtTokens(m.tokens_out)}`;
}

function isAttention(s) {
  return s.state === 'question' || s.state === 'error' || isUnread(s);
}

function attentionRank(s) {
  if (s.state === 'error') return 0;
  if (s.state === 'question') return 1;
  return 2;
}

function statusDotClass(s) {
  switch (s.state) {
    case 'question': return 'q';
    case 'error': return 'err';
    case 'working':
    case 'draft': return 'work';
    case 'done': return 'done';
    case 'idle': return 'idle';
    default: return 'unread';
  }
}

function activityText(s) {
  if (s.state === 'question') return '? ждёт ответа';
  if (s.state === 'error') return '! ' + (s.last_result || 'ошибка');
  if (s.current_activity) return s.current_activity;
  if (s.last_result) return plainPreview(s.last_result, 90);
  return s.tmux_alive ? 'активности нет' : 'сессия не запущена';
}

// Короткое plain-превью для списка сессий: markdown-маркеры убираем, чтобы
// в сайдбаре не было «**design**» и бэктиков (timeline рендерится нормально).
function plainPreview(text, max) {
  let s = String(text || '');
  s = s.replace(/```[\s\S]*?```/g, ' [код] ');
  s = s.replace(/!\[[^\]]*\]\([^)]*\)/g, '');
  s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1');
  // Серверный preview склеивает строки в одну, поэтому заголовок может
  // оказаться в середине строки после пробела.
  s = s.replace(/(^|\s)#{1,6}\s+/g, '$1');
  s = s.replace(/^\s*>\s?/gm, '');
  s = s.replace(/^\s*[-*+]\s+/gm, '• ');
  s = s.replace(/^\s*\d+[.)]\s+/gm, '');
  s = s.replace(/[*_~`]+/g, '');
  s = s.replace(/\s+/g, ' ').trim();
  if (max && s.length > max) s = s.slice(0, max).trimEnd() + '…';
  return s;
}

function toast(message, bad) {
  const box = $('#toast');
  box.textContent = message;
  box.className = 'toast' + (bad ? ' bad' : '');
  box.hidden = false;
  clearTimeout(toast._timer);
  toast._timer = setTimeout(() => { box.hidden = true; }, 4200);
}

// handleAuthFailure — 401 на любом запросе: останавливаем
// поллинг (иначе каждый тик перерисовывал логин и долбил сервер), чистим
// токен и показываем форму один раз. Восстановление — submit логина
// (перезаписывает localStorage-ключ и делает reload → ВСЕ запросы уходят
// с новым токеном) либо storage-sync из другой вкладки.
function handleAuthFailure() {
  stopPolling();
  try { localStorage.removeItem('godpack.token'); } catch (_) { /* noop */ }
  state.fatal = 'Токен отклонён (401) — требуется повторный вход.';
  renderLogin(state.fatal);
  toast(state.fatal, true);
}

async function api(path, opts = {}) {
  const headers = Object.assign({ 'X-Godpack-Token': TOKEN }, opts.headers || {});
  if (opts.body && !headers['Content-Type']) headers['Content-Type'] = 'application/json';
  //: таймаут запроса. Без него зависший fetch навсегда
  // оставлял state.loadingSessions=true — поллинг сессий молча умирал,
  // и вкладка показывала протухшие данные без единой ошибки. GET-поллинг
  // режем жёстко (15с), мутациям даём серверные 60с (WriteTimeout).
  const isGet = !opts.method || opts.method === 'GET';
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), opts.timeoutMs || (isGet ? 15000 : 60000));
  let res;
  try {
    // cache: 'no-store' — страховка от движков/прокси, игнорирующих
    // серверный Cache-Control на GET (данные вкладки не должны уметь
    // протухать из кэша).
    res = await fetch(path, Object.assign({}, opts, { headers, signal: ctrl.signal, cache: 'no-store' }));
  } catch (err) {
    if (err && err.name === 'AbortError') throw new Error('таймаут запроса');
    throw err;
  } finally {
    clearTimeout(timer);
  }
  let data = {};
  try { data = await res.json(); } catch (_) { /* пустой ответ */ }
  if (!res.ok) {
    const msg = (data && data.error && data.error.message) || `HTTP ${res.status}`;
    if (res.status === 401) {
      // токен отозван/протух — чистим и показываем логин (
      // перезагрузка сама по себе токен не восстановит).
      handleAuthFailure();
    }
    const err = new Error(msg);
    err.code = (data && data.error && data.error.code) || '';
    err.status = res.status;
    throw err;
  }
  return data;
}

function readKey(session) { return `godpack.read.${session}`; }

function getReadSeq(session) {
  try {
    const raw = localStorage.getItem(readKey(session));
    if (raw === null) return null;
    const v = Number(raw);
    return Number.isFinite(v) ? v : null;
  } catch (_) {
    return null;
  }
}

function setReadSeq(session, seq) {
  if (!session || !Number.isFinite(seq)) return;
  try {
    localStorage.setItem(readKey(session), String(seq));
  } catch (_) {
    // приватный режим/запрет storage — просто без unread-курсора
  }
}

function ensureReadSeq(session, lastSeq) {
  if (getReadSeq(session) === null) setReadSeq(session, lastSeq || 0);
}

// appendBackendOptions — селект выбора бэкенда: дерево
// «провайдер → модели». Бэкенд без моделей — плоская опция; с моделями —
// optgroup с самим бэкендом и адресами "backend/alias".
function appendBackendOptions(select) {
  const def = el('option', '', 'по умолчанию');
  def.value = '';
  select.appendChild(def);
  for (const b of state.backends || []) {
    if (b.includes('/')) continue; // адрес модели — внутри своей группы
    const models = state.backendModels[b] || [];
    const opt = el('option', '', b);
    opt.value = b;
    if (!models.length) {
      select.appendChild(opt);
      continue;
    }
    const group = document.createElement('optgroup');
    group.label = b;
    group.appendChild(opt);
    for (const alias of models) {
      const mo = el('option', '', b + '/' + alias);
      mo.value = b + '/' + alias;
      group.appendChild(mo);
    }
    select.appendChild(group);
  }
}

function isUnread(s) {
  const read = getReadSeq(s.session);
  return read !== null && (s.last_seq || 0) > read;
}

function syncBackendSelect(data) {
  const sel = $('#backend-select');
  if (!sel) return;
  const list = data.backends || [];
  const key = list.join(',') + '|' + (data.default_backend || '');
  if (sel.dataset.key === key) return;
  sel.dataset.key = key;
  sel.replaceChildren();
  const placeholder = el('option', '', 'backend…');
  placeholder.value = '';
  sel.appendChild(placeholder);
  for (const b of list) {
    const opt = el('option', '', b);
    opt.value = b;
    sel.appendChild(opt);
  }
  const def = el('option', '', 'default');
  def.value = 'default';
  sel.appendChild(def);
}

function clearActionPoll() {
  if (actionPoll) {
    clearInterval(actionPoll);
    actionPoll = null;
  }
}

function renderRichText(node, text) {
  if (!node) return;
  const src = text == null ? '' : String(text);
  if (node.dataset && node.dataset.mdSource === src) return;
  if (node.dataset) node.dataset.mdSource = src;
  if (typeof window.renderMarkdown === 'function') {
    renderMarkdown(src, node);
  } else {
    node.textContent = src;
  }
}

function showActionOutput(title, text, bad, audioURL) {
  const box = $('#action-output');
  if (!box) return;
  if (state.view !== 'sessions') setView('sessions');
  if (state.inspectorHidden) setInspectorHidden(false);
  const section = $('#action-output-section');
  if (section) section.hidden = false;
  box.hidden = false;
  box.classList.toggle('bad', !!bad);
  $('#action-output-title').textContent = title;
  renderRichText($('#action-output-text'), text || '…');
  setActionAudio(audioURL || '');
  if ($('#detail').hidden) toast(text || title, bad);
}

function resetActionAudio() {
  actionAudioRequest++;
  if (actionAudio.url) URL.revokeObjectURL(actionAudio.url);
  actionAudio = { source: '', blob: null, url: '', name: '' };
  const audio = $('#action-output-audio');
  if (audio) {
    audio.pause();
    audio.removeAttribute('src');
    audio.load();
    audio.hidden = true;
  }
  const dl = $('#action-output-download');
  if (dl) dl.hidden = true;
}

// setActionAudio подтягивает озвучку через fetch→blob: токен не попадает
// в src/URL, а blob переиспользуется кнопкой «Скачать».
async function setActionAudio(source) {
  const audio = $('#action-output-audio');
  const dl = $('#action-output-download');
  if (!audio || !dl) return;
  if (!source) {
    resetActionAudio();
    return;
  }
  if (actionAudio.source === source && actionAudio.url) {
    audio.hidden = false;
    dl.hidden = false;
    return;
  }
  resetActionAudio();
  const req = ++actionAudioRequest;
  dl.hidden = false;
  try {
    const res = await fetch(source, { headers: { 'X-Godpack-Token': TOKEN } });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const blob = await res.blob();
    if (req !== actionAudioRequest) return;
    actionAudio = {
      source,
      blob,
      url: URL.createObjectURL(blob),
      name: `godpack-voice-${Date.now()}.ogg`,
    };
    audio.src = actionAudio.url;
    audio.hidden = false;
  } catch (err) {
    if (req !== actionAudioRequest) return;
    dl.hidden = true;
    toast(`Аудио: ${err.message}`, true);
  }
}

function renderActionJob(job, name) {
  const messages = job.messages || [];
  const stateText = job.status === 'interrupted'
    ? 'прервано'
    : job.done ? (job.error ? 'ошибка' : 'готово') : 'выполняется…';
  showActionOutput(`${name} · ${stateText}`, messages.join('\n\n'), !!job.error, job.audio_url || '');
}

function refreshAfterAction() {
  loadSessions();
  if (state.selected) {
    loadEvents(false);
    loadDetail();
    loadAttachments();
  }
}

async function runGlobalAction(name, args = '') {
  clearActionPoll();
  showActionOutput(`${name} · выполняется…`, '', false);
  const selected = state.sessions.find(s => s.sid === state.selected);
  try {
    const data = await api(`/api/actions/${encodeURIComponent(name)}`, {
      method: 'POST',
      body: JSON.stringify({ session: selected ? selected.session : '', args }),
    });
    renderActionJob(data, name);
    if (data.done) { refreshAfterAction(); return; }
    actionPoll = setInterval(async () => {
      try {
        const job = await api(`/api/jobs/${encodeURIComponent(data.job_id)}`);
        renderActionJob(job, name);
        if (job.done) { clearActionPoll(); refreshAfterAction(); }
      } catch (err) {
        clearActionPoll();
        showActionOutput(`${name} · ошибка`, err.message, true);
      }
    }, 1000);
  } catch (err) {
    showActionOutput(`${name} · ошибка`, err.message, true);
  }
}

async function runAction(name, args = '') {
  if (!state.selected) return;
  clearActionPoll();
  const sid = state.selected;
  const status = $('#send-status');
  status.className = 'send-status';
  status.textContent = `${name} · выполняется…`;
  try {
    const data = await api(`/api/sessions/${encodeURIComponent(sid)}/actions/${encodeURIComponent(name)}`, {
      method: 'POST',
      body: JSON.stringify({ args }),
    });
    handleCommandResponse(name, data);
  } catch (err) {
    status.className = 'send-status bad';
    status.textContent = err.message;
    toast(`${name}: ${err.message}`, true);
  }
}

function setView(view, opts = {}) {
  if (view !== 'pins') stopPinsStream();
  // Слот page: view вида 'page:<addon>:<idx>' — полноэкранная
  // страница аддона со своим табом в навигации.
  const isPage = typeof view === 'string' && view.startsWith('page:');
  const pageKey = isPage ? view.slice(5) : null;
  if (isPage && !document.querySelector(`#view-addonpage .addon-page[data-pagekey="${CSS.escape(pageKey)}"]`)) {
    // Страница не смонтирована (аддон выключен/удалён) — откат в Обзор.
    view = 'overview';
  } else if (isPage) {
    state.view = view;
    try { localStorage.setItem('godpack.view', state.view); } catch (_) { /* noop */ }
    $('#view-overview').hidden = true;
    $('#view-sessions').hidden = true;
    $('#view-pins').hidden = true;
    $('#view-automations').hidden = true;
    $('#view-addonpage').hidden = false;
    $('#tab-overview').classList.toggle('on', false);
    $('#tab-sessions').classList.toggle('on', false);
    $('#tab-pins').classList.toggle('on', false);
    $('#tab-automations').classList.toggle('on', false);
    for (const b of document.querySelectorAll('#tabs .tab[data-pagekey]')) {
      b.classList.toggle('on', b.dataset.pagekey === pageKey);
    }
    for (const d of document.querySelectorAll('#view-addonpage .addon-page')) {
      d.hidden = d.dataset.pagekey !== pageKey;
    }
    return;
  }
  if (view === 'automations') {
    // P6.1: страница управления автоматиками — владелец видит
    // все расписания и управляет ими без модалки «Расписания».
    state.view = 'automations';
    try { localStorage.setItem('godpack.view', state.view); } catch (_) { /* noop */ }
    $('#view-overview').hidden = true;
    $('#view-sessions').hidden = true;
    $('#view-addonpage').hidden = true;
    $('#view-pins').hidden = true;
    $('#view-automations').hidden = false;
    $('#tab-overview').classList.toggle('on', false);
    $('#tab-sessions').classList.toggle('on', false);
    $('#tab-pins').classList.toggle('on', false);
    $('#tab-automations').classList.toggle('on', true);
    for (const b of document.querySelectorAll('#tabs .tab[data-pagekey]')) {
      b.classList.toggle('on', false);
    }
    loadAutomationsPage();
    return;
  }
  if (view === 'pins') {
    state.view = 'pins';
    try { localStorage.setItem('godpack.view', state.view); } catch (_) { /* noop */ }
    $('#view-overview').hidden = true;
    $('#view-sessions').hidden = true;
    $('#view-addonpage').hidden = true;
    $('#view-automations').hidden = true;
    $('#view-pins').hidden = false;
    $('#tab-overview').classList.toggle('on', false);
    $('#tab-sessions').classList.toggle('on', false);
    $('#tab-pins').classList.toggle('on', true);
    $('#tab-automations').classList.toggle('on', false);
    for (const b of document.querySelectorAll('#tabs .tab[data-pagekey]')) {
      b.classList.toggle('on', false);
    }
    loadPinsPage();
    return;
  }
  state.view = view === 'sessions' ? 'sessions' : 'overview';
  try { localStorage.setItem('godpack.view', state.view); } catch (_) { /* noop */ }
  $('#view-overview').hidden = state.view !== 'overview';
  $('#view-sessions').hidden = state.view !== 'sessions';
  $('#view-pins').hidden = true;
  $('#view-automations').hidden = true;
  $('#view-addonpage').hidden = true;
  $('#tab-overview').classList.toggle('on', state.view === 'overview');
  $('#tab-sessions').classList.toggle('on', state.view === 'sessions');
  $('#tab-pins').classList.toggle('on', false);
  $('#tab-automations').classList.toggle('on', false);
  for (const b of document.querySelectorAll('#tabs .tab[data-pagekey]')) {
    b.classList.toggle('on', false);
  }
  if (state.view === 'overview') {
    renderOverview();
    return;
  }
  if (opts.skipAuto) return;
  if (state.selected) {
    loadEvents(false);
    loadDetail();
  } else if (state.sessions.length) {
    const first = state.sessions.find((s) => s.tmux_alive) || state.sessions[0];
    selectSession(first.sid);
  }
}

function openSession(sid) {
  setView('sessions', { skipAuto: true });
  selectSession(sid);
}

function setInspectorHidden(hidden) {
  state.inspectorHidden = !!hidden;
  $('#view-sessions').classList.toggle('inspector-hidden', state.inspectorHidden);
  try { localStorage.setItem('godpack.inspectorHidden', state.inspectorHidden ? '1' : '0'); } catch (_) { /* noop */ }
}

// loadAddonsState — состояние аддонов с сервера (Р4.5); сбой сети не ломает UI.
// Панели аддонов монтируются/демонтируются по факту состояния.
async function loadAddonsState() {
  try {
    const data = await api('/api/addons');
    state.addons = Array.isArray(data.addons) ? data.addons : [];
  } catch (_) { /* noop */ }
  // await важен для init: восстановленный вид page:... должен увидеть
  // смонтированную страницу.
  await syncAddonPanels();
}

// toggleAddon — переключатель аддона (POST /api/addons/<id>).
async function toggleAddon(id, enabled, cb) {
  try {
    const data = await api('/api/addons/' + encodeURIComponent(id), {
      method: 'POST',
      body: JSON.stringify({ enabled }),
    });
    state.addons = Array.isArray(data.addons) ? data.addons : [];
    syncAddonPanels();
    toast(`Аддон ${id}: ${enabled ? 'включён' : 'выключен'}`);
  } catch (err) {
    if (cb) cb.checked = !enabled;
    toast('Не удалось переключить аддон: ' + err.message);
  }
}

// --- панели аддонов (§2.3, порция 4.1) ---
// Аддон объявляет панели в манифесте (slot/title/entry); здесь они
// монтируются в слоты-зоны (#addon-slot-<slot>) как ES-модули с
// конвенцией mount(el, api) → cleanup-fn. Выключение аддона демонтирует
// его панели без перезагрузки страницы.
const addonRuntime = { mounted: [], pending: new Set(), selectSubs: [] };

// addonApiFor — JS API панели (§2.3):
//   get/post              — сырой доступ к /api/* (4.1)
//   sessions()            — список сессий (rich-строки)
//   selectedSession()     — sid выбранной сессии или null
//   onSessionSelect(cb)   — подписка на смену выбора; → unsubscribe
//   subscribe(sid, cb, opts) — события сессии (polling, сырой курсор); → unsubscribe (4.2)
//   act(sid, action, args)   — вызов action с догоном job'а до done (4.2)
function addonApiFor(id) {
  return {
    id,
    get: (path) => api(path),
    post: (path, body) => api(path, { method: 'POST', body: JSON.stringify(body || {}) }),
    put: (path, body) => api(path, { method: 'PUT', body: JSON.stringify(body || {}) }),
    del: (path) => api(path, { method: 'DELETE' }),
    sessions: () => addonPinState('in.sessions.snapshot'),
    selectedSession: () => state.selected,
    onSessionSelect: (cb) => {
      addonRuntime.selectSubs.push(cb);
      return () => {
        addonRuntime.selectSubs = addonRuntime.selectSubs.filter((f) => f !== cb);
      };
    },
    subscribe: addonSubscribe,
    act: addonAct,
    // Пины (Ф3): подписка/вызов/снимок состояния.
    on: addonPinStream,
    call: addonPinCall,
    state: addonPinState,
    settings: addonSettings,
    // Темы: панель узнаёт текущую тему и подписывается на
    // смену. HTML-хром аддона должен использовать var(--…) токены.
    theme: themeManager() ? () => themeManager().get() : () => null,
    onThemeChange: (cb) => (themeManager() ? themeManager().onChange(cb) : () => {}),
  };
}

// addonSettings — настройки аддона: без values — чтение {schema, values},
// с values — сохранение (валидация схемой манифеста на сервере).
function addonSettings(id, values) {
  const path = `/api/addons/${encodeURIComponent(id)}/settings`;
  if (values === undefined) return api(path);
  return api(path, { method: 'POST', body: JSON.stringify({ values }) });
}

// --- пины в браузере (Ф3) ---

// addonPinCall — вызвать выходной пин из панели аддона.
// Возвращает результат шины: {ok, results, error…}.
function addonPinCall(pin, payload) {
  return api(`/api/pins/call/${encodeURIComponent(pin)}`, {
    method: 'POST',
    body: JSON.stringify(payload || {}),
  });
}

// parseSSEFrame — один SSE-блок "event: …\ndata: …" → {event, id, data}.
function parseSSEFrame(raw) {
  const out = { event: 'message', id: '', data: '' };
  for (const line of raw.split('\n')) {
    if (!line || line.startsWith(':')) continue;
    const idx = line.indexOf(':');
    const field = idx >= 0 ? line.slice(0, idx) : line;
    let value = idx >= 0 ? line.slice(idx + 1) : '';
    if (value.startsWith(' ')) value = value.slice(1);
    if (field === 'event') out.event = value;
    else if (field === 'id') out.id = value;
    else if (field === 'data') out.data = out.data ? `${out.data}\n${value}` : value;
  }
  return out;
}

// addonPinStream — SSE-подписка на входной пин через fetch: EventSource не
// умеет заголовок токена, поэтому читаем поток сами и переподключаемся с
// экспоненциальной паузой. cb(data, {type, id}); возвращает unsubscribe.
//
///: один HTTP-поток на пин на всю страницу. До этого
// каждая панель (mascot/city/hello/waves/…), подписанная на
// in.sessions.snapshot, открывала свой SSE, браузер упирался в лимит
// 6 соединений на хост, и обычные POST-запросы (переключатели, команды)
// вставали в очередь навсегда. Подписчики делят одно соединение.
const pinStreams = new Map(); // pin -> {subs, stopped, controller, maxBackoff}

function addonPinStream(pin, cb, opts = {}) {
  let entry = pinStreams.get(pin);
  if (!entry) {
    entry = {
      subs: new Set(),
      stopped: false,
      controller: new AbortController(),
      maxBackoff: opts.maxBackoffMs || 30000,
    };
    pinStreams.set(pin, entry);
    void runPinStream(pin, entry);
  }
  const sub = { cb };
  entry.subs.add(sub);
  return () => {
    entry.subs.delete(sub);
    if (entry.subs.size === 0) {
      entry.stopped = true;
      try { entry.controller.abort(); } catch (_) { /* noop */ }
      pinStreams.delete(pin);
    }
  };
}

async function runPinStream(pin, entry) {
  let attempt = 0;
  while (!entry.stopped) {
    try {
      const res = await fetch(`/api/pins/stream?pin=${encodeURIComponent(pin)}`, {
        headers: { 'X-Godpack-Token': TOKEN, 'Accept': 'text/event-stream' },
        signal: entry.controller.signal,
        cache: 'no-store',
      });
      if (res.status === 401) {
        //: со старым токеном ретраить бесполезно — поток не
        // проходит через api(), поэтому врубаем общий auth-флоу сами и
        // гасим стрим (после логина страница перезагрузится).
        entry.stopped = true;
        pinStreams.delete(pin);
        handleAuthFailure();
        break;
      }
      if (!res.ok || !res.body) throw new Error(`pins stream: HTTP ${res.status}`);
      attempt = 0;
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buf = '';
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          const frame = parseSSEFrame(buf.slice(0, idx));
          buf = buf.slice(idx + 2);
          if (!frame.data) continue;
          let data = {};
          try { data = JSON.parse(frame.data); } catch (_) { continue; }
          for (const sub of [...entry.subs]) {
            try { sub.cb(data, { type: frame.event, id: frame.id }); } catch (err) { console.error(err); }
          }
        }
      }
    } catch (_) {
      if (entry.stopped) break;
    }
    if (entry.stopped) break;
    attempt = Math.min(attempt + 1, 6);
    await new Promise((r) => setTimeout(r, Math.min(entry.maxBackoff, 1000 * 2 ** attempt)));
  }
}

// addonPinState — снимок state-пина. С cb — живая подписка на snapshot/
// delta/event (возвращает unsubscribe); без cb — Promise с первым снимком
// (таймаут 5 с, чтобы панель не висела). В cb/resolve отдаётся payload
// события: конверт шины ({pin, ts, payload, …}) разворачивается, чтобы
// панель работала с данными (например snap.sessions), а не с обёрткой.
function addonPinState(pin, cb) {
  const pick = (data, meta) => meta.type === 'snapshot' || meta.type === 'delta' || meta.type === 'event';
  const payloadOf = (ev) => (ev && ev.pin && ev.payload !== undefined ? ev.payload : ev);
  if (cb) {
    return addonPinStream(pin, (ev, meta) => { if (pick(ev, meta)) cb(payloadOf(ev), meta); });
  }
  return new Promise((resolve, reject) => {
    let off = () => {};
    const timer = setTimeout(() => {
      off();
      reject(new Error(`pins state: timeout ${pin}`));
    }, 5000);
    off = addonPinStream(pin, (ev, meta) => {
      if (!pick(ev, meta)) return;
      clearTimeout(timer);
      off();
      resolve(payloadOf(ev));
    });
  });
}

// addonSubscribe — подписка панели на события сессии: polling
// /api/sessions/<sid>/events с сырым курсором (last_seq); первый poll
// (cursor=0) возвращает хвост. cb(events, meta{lastSeq,more,gap}).
// Пауза на скрытом табе; ошибки (сессия исчезла) молча переживаются.
function addonSubscribe(sid, cb, opts = {}) {
  const interval = opts.intervalMs || 2000;
  const types = Array.isArray(opts.types) && opts.types.length
    ? '&types=' + opts.types.map(encodeURIComponent).join(',') : '';
  const limit = opts.limit || 50;
  let cursor = 0;
  let stopped = false;
  const poll = async () => {
    if (stopped || document.hidden) return;
    try {
      const data = await api(`/api/sessions/${encodeURIComponent(sid)}/events?after_seq=${cursor}&limit=${limit}${types}`);
      if (typeof data.last_seq === 'number') cursor = data.last_seq;
      if (Array.isArray(data.events) && data.events.length) {
        cb(data.events, { lastSeq: data.last_seq, more: !!data.more, gap: !!data.gap });
      }
    } catch (_) { /* noop */ }
  };
  poll();
  const timer = setInterval(poll, interval);
  return () => { stopped = true; clearInterval(timer); };
}

// addonAct — вызов action из панели: POST actions/<name>, при running —
// догон job'а до done (cap ~120с). Резолвит финальный snapshot
// (ok/done/status/messages/error/audio_url).
async function addonAct(sid, action, args) {
  const resp = await api(`/api/sessions/${encodeURIComponent(sid)}/actions/${encodeURIComponent(action)}`, {
    method: 'POST',
    body: JSON.stringify({ args: args || '' }),
  });
  if (resp.done || !resp.job_id) return resp;
  for (let i = 0; i < 120; i++) {
    await new Promise((r) => setTimeout(r, 1000));
    const j = await api('/api/jobs/' + encodeURIComponent(resp.job_id));
    if (j.done) return j;
  }
  return resp;
}

// notifyAddonSessionSelect — смена выбранной сессии (зовётся из
// selectSession ядра); панель решает сама, реагировать ли.
function notifyAddonSessionSelect(sid) {
  for (const cb of addonRuntime.selectSubs) {
    try { cb(sid); } catch (_) { /* noop */ }
  }
}

// RAW_SLOTS — слоты без card-chrome (4.3): панель монтируется
// прямо в контейнер (hero — колонка обзора, brand — иконка шапки);
// при демонтаже контейнер очищается.
const RAW_SLOTS = { hero: true, brand: true };

async function mountAddonPanels(addon) {
  const panels = Array.isArray(addon.panels) ? addon.panels : [];
  for (const [idx, p] of panels.entries()) {
    if (!p.entry) continue;
    if (p.slot === 'page') {
      await mountAddonPage(addon, p, idx);
      continue;
    }
    const slot = document.getElementById('addon-slot-' + p.slot);
    if (!slot) continue;
    const raw = !!RAW_SLOTS[p.slot];
    let section, body;
    if (raw) {
      section = null;
      body = slot;
    } else if (p.slot === 'inspector') {
      section = el('section', 'insp-section addon-panel');
      section.appendChild(el('h3', '', p.title || addon.title || addon.id));
      body = el('div', 'addon-panel-body');
      section.appendChild(body);
    } else {
      section = el('section', 'card panel addon-panel');
      const head = el('header', 'panel-head');
      head.appendChild(el('h2', '', p.title || addon.title || addon.id));
      section.appendChild(head);
      body = el('div', 'addon-panel-body');
      section.appendChild(body);
    }
    if (section) slot.appendChild(section);
    let cleanup = null;
    try {
      const mod = await import(addonModuleURL(addon.id, p.entry));
      if (mod && typeof mod.mount === 'function') {
        const ret = mod.mount(body, addonApiFor(addon.id));
        if (typeof ret === 'function') cleanup = ret;
      } else if (!raw) {
        body.appendChild(el('div', 'tiny muted', 'панель без mount()'));
      }
    } catch (err) {
      // В raw-слотах (шапка/hero) не рисуем ошибку — только консоль.
      if (raw) console.warn(`addon ${addon.id}:`, err.message);
      else body.appendChild(el('div', 'tiny muted', 'панель не загрузилась: ' + err.message));
    }
    addonRuntime.mounted.push({ id: addon.id, node: section, slot: raw ? slot : null, cleanup });
  }
}

// mountAddonPage — панель слота page: полноэкранная страница
// в #view-addonpage + свой таб в навигации. Видимость страницы управляется
// setView('page:<id>:<idx>'); сама страница монтируется один раз.
async function mountAddonPage(addon, p, idx) {
  const host = $('#view-addonpage');
  if (!host) return;
  const key = `${addon.id}:${idx}`;
  const page = el('div', 'addon-page');
  page.dataset.pagekey = key;
  page.hidden = true;
  host.appendChild(page);
  const tabs = $('#tabs');
  let tab = null;
  if (tabs) {
    tab = el('button', 'tab', p.title || addon.title || addon.id);
    tab.type = 'button';
    tab.dataset.pagekey = key;
    tab.setAttribute('role', 'tab');
    tab.addEventListener('click', () => setView('page:' + key));
    tabs.appendChild(tab);
    addIconTo(tab, addon.id);
  }
  let cleanup = null;
  try {
    const mod = await import(addonModuleURL(addon.id, p.entry));
    if (mod && typeof mod.mount === 'function') {
      const ret = mod.mount(page, addonApiFor(addon.id));
      if (typeof ret === 'function') cleanup = ret;
    } else {
      page.appendChild(el('div', 'tiny muted', 'страница без mount()'));
    }
  } catch (err) {
    page.appendChild(el('div', 'tiny muted', 'страница не загрузилась: ' + err.message));
  }
  addonRuntime.mounted.push({ id: addon.id, node: page, tab, cleanup, pagekey: key });
  // Если эта страница — восстановленный из localStorage стартовый вид —
  // показать её сразу.
  if (state.view === 'page:' + key) setView(state.view);
}

function unmountAddonPanels(id) {
  addonRuntime.mounted = addonRuntime.mounted.filter((m) => {
    if (m.id !== id) return true;
    try { if (m.cleanup) m.cleanup(); } catch (_) { /* noop */ }
    if (m.node) m.node.remove();
    if (m.slot) m.slot.replaceChildren();
    if (m.tab) m.tab.remove();
    if (m.pagekey && state.view === 'page:' + m.pagekey) setView('overview');
    return false;
  });
}

// syncAddonPanels — довести смонтированные панели до состояния
// переключателей (state.addons). Идемпотентно.
async function syncAddonPanels() {
  const addons = Array.isArray(state.addons) ? state.addons : [];
  for (const a of addons) {
    const has = addonRuntime.mounted.some((m) => m.id === a.id) || addonRuntime.pending.has(a.id);
    if (a.enabled && !has) {
      addonRuntime.pending.add(a.id);
      try { await mountAddonPanels(a); } finally { addonRuntime.pending.delete(a.id); }
    } else if (!a.enabled && addonRuntime.mounted.some((m) => m.id === a.id)) {
      unmountAddonPanels(a.id);
    }
  }
}

function addInlineResult(action, job) {
  const messages = Array.isArray(job.messages) ? job.messages.filter(Boolean) : [];
  const text = messages.join('\n\n').trim() || (job.error || 'готово');
  state.inlineResults.push({
    ts: new Date().toISOString(),
    action,
    text,
    error: !!job.error,
    status: job.status || '',
  });
  renderTimeline();
}

function handleCommandResponse(name, data) {
  const status = $('#send-status');
  const finish = (job) => {
    if (job.audio_url) {
      showActionOutput(`${name} · готово`, (job.messages || []).join('\n\n'), !!job.error, job.audio_url);
    } else {
      addInlineResult(name, job);
    }
    status.className = job.error ? 'send-status bad' : 'send-status ok';
    status.textContent = job.error || 'готово';
    refreshAfterAction();
  };
  if (data.done) {
    finish(data);
    return;
  }
  status.className = 'send-status';
  status.textContent = `${name} · выполняется…`;
  actionPoll = setInterval(async () => {
    try {
      const job = await api(`/api/jobs/${encodeURIComponent(data.job_id)}`);
      if (job.done) {
        clearActionPoll();
        finish(job);
      } else {
        status.textContent = `${name} · ${(job.messages || []).slice(-1)[0] || 'выполняется…'}`;
      }
    } catch (err) {
      clearActionPoll();
      status.className = 'send-status bad';
      status.textContent = err.message;
    }
  }, 1000);
}

function renderFeed() {
  const box = $('#feed');
  if (state.fatal) {
    box.textContent = state.fatal;
    box.className = 'feed bad';
    return;
  }
  const f = state.feed;
  if (!f) { box.textContent = 'фида: —'; return; }
  const age = f.status === 'ok' ? '' : ` · ${f.age_s}s`;
  box.textContent = `фида: ${f.status}${age} · ${f.sessions} ${plural(f.sessions || 0, 'сессия', 'сессии', 'сессий')}`;
  box.className = 'feed' + (f.status === 'ok' ? '' : ' bad');
}

function renderFeedBanner() {
  const box = $('#feed-banner');
  if (state.fatal) {
    box.hidden = false;
    box.className = 'banner bad';
    box.textContent = state.fatal;
    return;
  }
  const f = state.feed;
  if (!f || f.status === 'ok') {
    box.hidden = true;
    return;
  }
  box.hidden = false;
  box.className = 'banner' + (f.status === 'stale' ? '' : ' bad');
  const reason = f.reason ? `: ${f.reason}` : '';
  box.textContent = f.status === 'stale'
    ? `Данные фиды устарели (${f.age_s} с)${reason}`
    : `Фида ${f.status} (${f.age_s} с)${reason}`;
}

function renderSideSummary() {
  const box = $('#side-summary');
  const working = state.sessions.filter((s) => s.state === 'working' || s.state === 'draft').length;
  const questions = state.sessions.filter((s) => s.state === 'question').length;
  const errors = state.sessions.filter((s) => s.state === 'error').length;
  const unread = state.sessions.filter(isUnread).length;
  box.replaceChildren();
  if (working) box.appendChild(el('span', 'pill green', `${working} ${plural(working, 'работает', 'работают', 'работают')}`));
  if (questions) box.appendChild(el('span', 'pill yellow', `${questions} ${plural(questions, 'вопрос', 'вопроса', 'вопросов')}`));
  if (errors) box.appendChild(el('span', 'pill red', `${errors} ${plural(errors, 'ошибка', 'ошибки', 'ошибок')}`));
  if (unread) box.appendChild(el('span', 'pill blue', `${unread} ${plural(unread, 'новый', 'новых', 'новых')}`));
}

function renderList() {
  const list = $('#session-list');
  const scrollTop = list.scrollTop;
  list.replaceChildren();
  const query = state.search.trim().toLowerCase();
  const matches = (s) => !query || `${s.name} ${s.session} ${s.path || ''} ${s.backend || ''} ${s.state || ''} ${s.last_result || ''}`.toLowerCase().includes(query);

  const filtered = state.sessions.filter(matches);
  const countBox = $('#search-count');
  if (countBox) {
    if (query) {
      countBox.hidden = false;
      countBox.textContent = `${filtered.length} ${plural(filtered.length, 'результат', 'результата', 'результатов')} из ${state.sessions.length}`;
    } else {
      countBox.hidden = true;
      countBox.textContent = '';
    }
  }
  const attention = filtered.filter(isAttention)
    .sort((a, b) => attentionRank(a) - attentionRank(b) || (Date.parse(b.last_event_at) || 0) - (Date.parse(a.last_event_at) || 0));
  const attentionSet = new Set(attention.map((s) => s.sid));
  const working = filtered.filter((s) => !attentionSet.has(s.sid) && (s.state === 'working' || s.state === 'draft'))
    .sort((a, b) => (Date.parse(a.state_since) || 0) - (Date.parse(b.state_since) || 0));
  const workingSet = new Set(working.map((s) => s.sid));
  const recent = filtered.filter((s) => !attentionSet.has(s.sid) && !workingSet.has(s.sid))
    .sort((a, b) => (Date.parse(b.last_event_at || b.last_result_at) || 0) - (Date.parse(a.last_event_at || a.last_result_at) || 0));

  const groups = [
    { title: 'Требуют внимания', items: attention },
    { title: 'Работают', items: working },
    { title: 'Недавние', items: recent },
  ];

  let shown = 0;
  for (const group of groups) {
    if (group.items.length === 0) continue;
    const block = el('div', 'session-group');
    const head = el('div', 'group-head');
    head.appendChild(document.createTextNode(group.title));
    head.appendChild(el('span', 'n', String(group.items.length)));
    block.appendChild(head);

    for (const s of group.items) {
      shown++;
      const row = el('div', 'srow' + (state.selected === s.sid ? ' on' : '') +
        (s.state === 'question' ? ' question' : '') + (s.state === 'error' ? ' error' : ''));
      row.setAttribute('role', 'listitem');
      row.dataset.sid = s.sid;
      row.title = s.path || s.session;
      row.addEventListener('click', () => openSession(s.sid));

      row.appendChild(el('i', `sdot ${statusDotClass(s)}`));
      const mid = el('div');
      const name = el('div', 'sname');
      // Слева показываем harness (Клод/OpenCode/generic), а не backend.
      name.appendChild(harnessIconNode(s.harness || 'claudecode'));
      appendHighlighted(name, s.name, query);
      if (isUnread(s)) name.appendChild(el('span', 'unread'));
      mid.appendChild(name);
      const line = el('div', 'sline');
      appendHighlighted(line, activityText(s), query);
      mid.appendChild(line);
      row.appendChild(mid);

      const stack = el('div', 'sstack');
      stack.appendChild(el('div', 'sage', fmtAge(s.last_event_at || s.state_since)));
      stack.appendChild(el('div', 'smetrics', metricsLine(s)));
      row.appendChild(stack);
      block.appendChild(row);
    }
    list.appendChild(block);
  }

  if (shown === 0) {
    const empty = el('div', 'empty', state.search ? 'Ничего не найдено' : 'Нет сессий');
    empty.style.padding = '20px 10px';
    list.appendChild(empty);
  }
  list.scrollTop = scrollTop;
  renderSideSummary();
  const active = state.sessions.filter((s) => ['working', 'draft', 'question', 'error'].includes(s.state)).length;
  $('#side-foot').textContent = `${state.sessions.length} ${plural(state.sessions.length, 'сессия', 'сессии', 'сессий')} · ${active} ${plural(active, 'активна', 'активны', 'активны')}`;
}


function overviewActivityNode(text) {
  const node = el('div', 'work-activity');
  const m = String(text || '').match(/^(\S+)\s*(.*)$/);
  if (m && /^[A-Za-z]+$/.test(m[1])) {
    node.appendChild(el('code', '', m[1]));
    if (m[2]) node.appendChild(document.createTextNode(' ' + m[2]));
  } else {
    node.textContent = text || '—';
  }
  return node;
}

function renderOverview() {
  if (!state.sessions) return;
  const sessions = state.sessions;
  const working = sessions.filter((s) => s.state === 'working' || s.state === 'draft');
  const questions = sessions.filter((s) => s.state === 'question');
  const errors = sessions.filter((s) => s.state === 'error');
  const done = sessions.filter((s) => s.state === 'done');
  const idle = sessions.filter((s) => s.state === 'idle');
  const active = working.length + questions.length + errors.length;

  // Hero — единственный канонический ряд счётчиков: подписи склоняются,
  // нуль не окрашивается тревожным цветом (ревью 2026-11-12, находки 2/6).
  $('#ov-count-working').textContent = String(working.length);
  $('#ov-count-question').textContent = String(questions.length);
  $('#ov-count-error').textContent = String(errors.length);
  $('#ov-count-done').textContent = String(done.length);
  $('#ov-label-working').textContent = plural(working.length, 'работает', 'работают', 'работают');
  $('#ov-label-question').textContent = plural(questions.length, 'ждёт ответа', 'ждут ответа', 'ждут ответа');
  $('#ov-label-error').textContent = plural(errors.length, 'ошибка', 'ошибки', 'ошибок');
  $('#ov-count-question').parentElement.classList.toggle('zero', questions.length === 0);
  $('#ov-count-error').parentElement.classList.toggle('zero', errors.length === 0);

  const now = new Date();
  const day = now.toLocaleDateString('ru-RU', { day: 'numeric', month: 'long' });
  const updated = state.lastLoadedAt ? `обновлено ${fmtAge(new Date(state.lastLoadedAt).toISOString())} назад` : 'обновляю…';
  $('#ov-sub').textContent = `сегодня, ${day} · ${updated}`;

  let actions = 0;
  let tokensIn = 0;
  let tokensOut = 0;
  let cacheRead = 0;
  let readyCount = 0;
  for (const s of sessions) {
    if (!metricsReady(s)) continue;
    readyCount++;
    const m = metricsOf(s);
    actions += m.today_actions || 0;
    tokensIn += m.today_tokens_in || 0;
    tokensOut += m.today_tokens_out || 0;
    cacheRead += m.today_cache_read || 0;
  }
  const noMetrics = readyCount === 0;
  $('#ov-actions').textContent = noMetrics ? '…' : fmtCount(actions);
  $('#ov-actions-scope').textContent = noMetrics ? 'считаю…' : `по активным · ${readyCount}`;
  $('#ov-actions-scope').title = 'Метрики считаются для активных сессий; остальные — при открытии сессии.';
  $('#ov-actions-sub').textContent = noMetrics ? 'считаю метрики…' : 'tool-вызовы активных сессий';
  $('#ov-tokens-in').textContent = noMetrics ? '…' : fmtTokens(tokensIn);
  $('#ov-tokens-in-sub').textContent = noMetrics ? 'input + cache' : `cache read ${fmtTokens(cacheRead)}`;
  $('#ov-tokens-out').textContent = noMetrics ? '…' : fmtTokens(tokensOut);
  $('#ov-tokens-out-sub').textContent = noMetrics ? 'output' : 'за сегодня';
  $('#ov-active').textContent = String(active);
  $('#ov-active-sub').textContent = `${working.length} ${plural(working.length, 'работает', 'работают', 'работают')} · ${questions.length} ${plural(questions.length, 'вопрос', 'вопроса', 'вопросов')} · ${errors.length} ${plural(errors.length, 'ошибка', 'ошибки', 'ошибок')}`;

  // Attention queue.
  const attention = sessions.filter(isAttention)
    .sort((a, b) => attentionRank(a) - attentionRank(b) || (Date.parse(b.last_event_at) || 0) - (Date.parse(a.last_event_at) || 0));
  $('#ov-attention-count').textContent = String(attention.length);
  const attBox = $('#ov-attention');
  attBox.replaceChildren();
  if (attention.length === 0) {
    attBox.appendChild(el('div', 'empty-inline', 'Ничего не требует внимания.'));
  }
  for (const s of attention.slice(0, 6)) {
    const kind = s.state === 'error' ? 'error' : s.state === 'question' ? 'question' : 'unread';
    const row = el('div', `attn-row attn-${kind}`);
    row.dataset.sid = s.sid;
    row.appendChild(el('div', `attn-glyph attn-${kind}`, kind === 'error' ? '!' : kind === 'question' ? '?' : '●'));
    const mid = el('div', 'attn-body');
    const title = el('div', 'attn-title');
    title.appendChild(el('span', 'attn-name', s.name));
    const pill = el('span', `pill ${kind === 'error' ? 'red' : kind === 'question' ? 'yellow' : 'blue'}`, stateRu(s.state));
    pill.title = s.state;
    title.appendChild(pill);
    mid.appendChild(title);
    const text = s.last_result ? plainPreview(s.last_result, 140) : (kind === 'question' ? 'Вопрос ждёт ответа' : kind === 'error' ? 'Ошибка в сессии' : 'Новый результат');
    mid.appendChild(el('div', 'attn-text', text));
    mid.appendChild(el('div', 'attn-meta', `${fmtAge(s.last_event_at || s.state_since)} · ${metricsReady(s) ? `${fmtCount(metricsOf(s).actions || 0)} д · ${fmtTokens(metricsOf(s).tokens_in)}/${fmtTokens(metricsOf(s).tokens_out)}` : 'метрики…'}`));
    row.appendChild(mid);
    const actionsBox = el('div', 'attn-actions');
    const btn = el('button', 'btn small primary', kind === 'question' ? 'Ответить →' : 'Открыть →');
    btn.type = 'button';
    btn.addEventListener('click', () => openSession(s.sid));
    actionsBox.appendChild(btn);
    row.appendChild(actionsBox);
    row.addEventListener('click', (e) => { if (e.target !== btn) openSession(s.sid); });
    attBox.appendChild(row);
  }

  // Working table.
  const busy = working.slice().sort((a, b) => (Date.parse(a.state_since) || 0) - (Date.parse(b.state_since) || 0));
  $('#ov-working-count').textContent = String(busy.length);
  const wbody = $('#ov-working');
  wbody.replaceChildren();
  if (busy.length === 0) {
    const tr = el('tr');
    const td = el('td', 'dim', 'Сейчас никто не работает.');
    td.colSpan = 6;
    tr.appendChild(td);
    wbody.appendChild(tr);
  }
  for (const s of busy) {
    const m = metricsOf(s);
    const tr = el('tr');
    tr.dataset.sid = s.sid;
    const proj = el('td');
    const p = el('div', 'work-proj');
    p.appendChild(el('i', `sdot ${statusDotClass(s)}`));
    p.appendChild(document.createTextNode(s.name));
    proj.appendChild(p);
    const workSub = el('div', 'work-sub');
    if (s.backend) workSub.appendChild(backendIconNode(s.backend));
    workSub.appendChild(document.createTextNode(` ${s.backend || '—'} · topic ${s.topic_id || '—'}`));
    proj.appendChild(workSub);
    tr.appendChild(proj);
    const act = el('td');
    act.appendChild(overviewActivityNode(s.current_activity || activityText(s)));
    tr.appendChild(act);
    tr.appendChild(el('td', 'r num', fmtDurationSince(s.state_since)));
    tr.appendChild(el('td', 'r num', metricsReady(s) ? fmtCount(m.actions || 0) : '…'));
    tr.appendChild(el('td', 'r num', metricsReady(s) ? `${fmtTokens(m.tokens_in)} / ${fmtTokens(m.tokens_out)}` : '…'));
    tr.appendChild(el('td', 'r dim', '→'));
    tr.addEventListener('click', () => openSession(s.sid));
    wbody.appendChild(tr);
  }

  // Status list.
  const total = sessions.length || 1;
  const statuses = [
    ['Работают', working.length, 'var(--green)'],
    ['Ждут ответа', questions.length, 'var(--yellow)'],
    ['Ошибки', errors.length, 'var(--red)'],
    ['Простой', idle.length, 'var(--muted)'],
    ['Готово', done.length, 'var(--dim)'],
  ];
  const max = Math.max(1, ...statuses.map((x) => x[1]));
  const stBox = $('#ov-statuses');
  stBox.replaceChildren();
  for (const [label, count, color] of statuses) {
    const row = el('div', 'status-row');
    row.appendChild(el('span', 'k', label));
    const bar = el('div', 'status-bar');
    const fill = el('i');
    fill.style.width = `${Math.round((count / max) * 100)}%`;
    fill.style.background = color;
    bar.appendChild(fill);
    row.appendChild(bar);
    row.appendChild(el('span', 'n', String(count)));
    stBox.appendChild(row);
  }
  $('#ov-total').textContent = `${total} сессий`;
  const legend = el('div', 'status-legend', `${active} ${plural(active, 'активна', 'активны', 'активны')} · ${done.length} готовы · ${idle.length} в простое`);

  // Replace legend if present.
  const existingLegend = stBox.parentElement.querySelector('.status-legend');
  if (existingLegend) existingLegend.remove();
  stBox.parentElement.appendChild(legend);

  // Recent results.
  const recent = sessions.filter((s) => s.last_result && s.last_result_at)
    .sort((a, b) => (Date.parse(b.last_result_at) || 0) - (Date.parse(a.last_result_at) || 0))
    .slice(0, 4);
  const recentBox = $('#ov-recent');
  recentBox.replaceChildren();
  if (recent.length === 0) {
    recentBox.appendChild(el('div', 'empty-inline', 'Результатов пока нет.'));
  }
  for (const s of recent) {
    const row = el('div', 'recent-row');
    row.dataset.sid = s.sid;
    const head = el('div', 'recent-head');
    head.appendChild(el('i', `sdot ${statusDotClass(s)}`));
    head.appendChild(el('span', 'name', s.name));
    head.appendChild(el('span', 'time', fmtAge(s.last_result_at)));
    row.appendChild(head);
    row.appendChild(el('div', 'recent-text', plainPreview(s.last_result, 180)));
    row.addEventListener('click', () => openSession(s.sid));
    recentBox.appendChild(row);
  }
}


function updateSelectedFromList() {
  if (!state.selected) return;
  const s = state.sessions.find(x => x.sid === state.selected);
  if (s) {
    state.detail = Object.assign({}, state.detail || {}, { session: s });
    renderHeader(s);
  }
}

async function loadSessions() {
  if (state.loadingSessions || state.fatal) return;
  state.loadingSessions = true;
  try {
    const data = await api('/api/sessions');
    state.sessions = data.sessions || [];
    state.backends = data.backends || [];
    state.backendModels = data.backend_models || {};
    state.feed = data.feed || null;
    state.lastLoadedAt = Date.now();
    for (const s of state.sessions) ensureReadSeq(s.session, s.last_seq);
    syncBackendSelect(data);
    renderFeed();
    renderFeedBanner();
    renderOverview();
    renderList();
    updateSelectedFromList();
    if (state.view === 'sessions' && !state.selected && state.sessions.length) {
      const first = state.sessions.find((s) => s.tmux_alive) || state.sessions[0];
      selectSession(first.sid);
    }
  } catch (err) {
    if (!state.fatal) toast(`Список сессий: ${err.message}`, true);
  } finally {
    state.loadingSessions = false;
  }
}

function renderInspector(s) {
  if (!s) return;
  const m = metricsOf(s);
  const ready = metricsReady(s);
  const st = $('#insp-state');
  st.className = `v state-${s.state}`;
  st.textContent = stateRu(s.state);
  st.title = s.state;
  $('#insp-duration').textContent = `${fmtDurationSince(s.state_since)} в состоянии`;
  const backendEl = $('#insp-backend');
  backendEl.replaceChildren();
  if (s.backend) {
    backendEl.appendChild(backendIconNode(s.backend));
    backendEl.appendChild(document.createTextNode(' ' + s.backend));
  } else {
    backendEl.textContent = '—';
  }
  const harnessEl = $('#insp-harness');
  const harnessName = s.harness || 'claudecode';
  harnessEl.replaceChildren(
    harnessIconNode(harnessName),
    document.createTextNode(' ' + harnessName),
  );
  $('#insp-topic').textContent = s.topic_id ? String(s.topic_id) : '—';
  $('#insp-actions').textContent = ready ? fmtCount(m.actions || 0) : '…';
  const pathEl = $('#insp-path');
  pathEl.textContent = s.path || '—';
  pathEl.title = s.path || '';
  $('#insp-tokens-in').textContent = ready ? fmtTokens(m.tokens_in) : '…';
  $('#insp-tokens-out').textContent = ready ? fmtTokens(m.tokens_out) : '…';
  $('#insp-cache').textContent = ready
    ? `cache read ${fmtTokens(m.cache_read)} · create ${fmtTokens(m.cache_create)}`
    : (m.error || 'считаю метрики…');
}

function renderHeader(s) {
  $('#empty').hidden = true;
  $('#detail').hidden = false;
  //: имя может усекаться ellipsis'ом на узких экранах — полное
  // имя доступно в title (информация не теряется).
  const nameEl = $('#session-name');
  nameEl.textContent = s.name;
  nameEl.title = s.name;
  const meta = $('#session-meta');
  meta.replaceChildren();
  const statePill = el('span', `pill state-${s.state}`, stateRu(s.state));
  statePill.title = s.state;
  meta.appendChild(statePill);
  meta.appendChild(el('span', '', fmtDurationSince(s.state_since)));
  // В чате порядок: сначала harness, затем его backend.
  const harnessName = s.harness || 'claudecode';
  const harnessSpan = el('span', '');
  harnessSpan.appendChild(harnessIconNode(harnessName));
  harnessSpan.appendChild(document.createTextNode(` ${harnessName}`));
  meta.appendChild(harnessSpan);
  if (s.backend) {
    const backendSpan = el('span', '');
    backendSpan.appendChild(backendIconNode(s.backend));
    backendSpan.appendChild(document.createTextNode(` backend ${s.backend}${s.peak ? ' ▲ пик' : ''}`));
    meta.appendChild(backendSpan);
  }
  if (metricsReady(s)) {
    const actN = metricsOf(s).actions || 0;
    meta.appendChild(el('span', '', `${fmtCount(actN)} ${plural(actN, 'действие', 'действия', 'действий')}`));
    meta.appendChild(el('span', '', `${fmtTokens(metricsOf(s).tokens_in)} / ${fmtTokens(metricsOf(s).tokens_out)} токенов`));
  } else {
    meta.appendChild(el('span', 'dim', 'метрики считаются…'));
  }
  if (s.topic_id) meta.appendChild(el('span', '', `topic ${s.topic_id}`));
  if (s.path) {
    const path = el('code', '', s.path);
    path.title = s.path;
    meta.appendChild(path);
  }
  $('#stop').disabled = false;
  renderInspector(s);
}

async function submitPendingAnswer(body) {
  if (!state.selected) return;
  try {
    await api(`/api/sessions/${encodeURIComponent(state.selected)}/answer`, {
      method: 'POST',
      body: JSON.stringify(body),
    });
    toast('Ответ отправлен');
    state.pendingKey = null;
    if (state.detail) state.detail.pending = null;
    renderPending();
    setTimeout(() => { loadEvents(false); loadDetail(); loadSessions(); }, 500);
  } catch (err) {
    toast(`Ответ: ${err.message}`, true);
  }
}

// --- gated-разрешения в инспекторе (Ф2) ---

async function submitPermissionAnswer(id, decision) {
  const post = () => api(`/api/permissions/${encodeURIComponent(id)}/answer`, {
    method: 'POST', body: JSON.stringify({ decision }),
  });
  try {
    await post();
    toast(decision === 'allow' ? 'Разрешено' : 'Запрещено');
    loadDetail();
  } catch (err) {
    if (err.code === 'needs_confirm') {
      if (!window.confirm('Запрос устарел (>1 ч). Подтвердить решение ещё раз?')) return;
      try {
        await post();
        toast(decision === 'allow' ? 'Разрешено' : 'Запрещено');
        loadDetail();
      } catch (e2) {
        toast(`Разрешение: ${e2.message}`, true);
      }
      return;
    }
    toast(`Разрешение: ${err.message}`, true);
  }
}

function renderPendingPermissions() {
  const box = $('#pending-perms');
  if (!box) return;
  const list = (state.detail && state.detail.permissions) || [];
  if (!list.length) {
    box.hidden = true;
    return;
  }
  box.hidden = false;
  box.replaceChildren();
  for (const p of list) {
    const title = el('div', 'pending-title',
      `🔐 ${p.tool}` + (p.stale ? ' · ⚠️ запрос устарел' : ''));
    box.appendChild(title);
    if (p.summary) box.appendChild(el('div', 'pending-question-text', p.summary));
    box.appendChild(el('div', 'tiny muted', `запрос ${ageLabel(p.age_s)} назад`));
    const actions = el('div', 'pending-actions');
    const allow = el('button', 'primary', '✅ Разрешить');
    allow.type = 'button';
    allow.addEventListener('click', () => submitPermissionAnswer(p.id, 'allow'));
    const deny = el('button', 'danger', '⛔ Запретить');
    deny.type = 'button';
    deny.addEventListener('click', () => submitPermissionAnswer(p.id, 'deny'));
    actions.append(allow, deny);
    box.appendChild(actions);
  }
}

function ageLabel(sec) {
  const s = Math.max(0, Number(sec) || 0);
  if (s < 60) return `${Math.floor(s)} с`;
  if (s < 3600) return `${Math.floor(s / 60)} мин`;
  return `${Math.floor(s / 3600)} ч`;
}

function renderPending() {
  const box = $('#pending');
  const q = state.detail && state.detail.pending;
  if (!q) {
    state.pendingKey = null;
    box.hidden = true;
    return;
  }
  const key = `${state.selected}|${q.index}|${q.text}`;
  if (state.pendingKey === key && !box.hidden) return;
  state.pendingKey = key;
  box.hidden = false;
  box.replaceChildren();

  const title = q.total > 1
    ? `❓ ${q.header || 'Вопрос'} · ${q.index + 1}/${q.total}`
    : `❓ ${q.header || 'Вопрос ждёт ответа'}`;
  box.appendChild(el('div', 'pending-title', title));
  const questionText = el('div', 'pending-question-text');
  renderRichText(questionText, q.text);
  box.appendChild(questionText);

  const actions = el('div', 'pending-actions');
  if (q.options && q.options.length) {
    if (q.multi_select) {
      const list = el('div', 'pending-checks');
      q.options.forEach((opt, idx) => {
        const label = el('label', 'pending-check');
        const cb = el('input');
        cb.type = 'checkbox';
        cb.value = String(idx);
        label.appendChild(cb);
        label.appendChild(el('span', '', opt.label + (opt.description ? ` — ${opt.description}` : '')));
        list.appendChild(label);
      });
      box.appendChild(list);
      const submit = el('button', 'primary', 'Отправить выбранное');
      submit.type = 'button';
      submit.addEventListener('click', () => {
        const selected = [...box.querySelectorAll('.pending-check input:checked')].map(x => Number(x.value));
        if (selected.length === 0) { toast('Выбери хотя бы один вариант', true); return; }
        submitPendingAnswer({ question_index: q.index, selected, multi_select: true });
      });
      actions.appendChild(submit);
    } else {
      const list = el('div', 'pending-options-btns');
      q.options.forEach((opt, idx) => {
        const b = el('button', 'pending-option-btn', opt.label);
        b.type = 'button';
        if (opt.description) b.title = opt.description;
        b.addEventListener('click', () => submitPendingAnswer({ question_index: q.index, option_index: idx }));
        list.appendChild(b);
      });
      box.appendChild(list);
      const row = el('div', 'pending-text-row');
      const input = el('input', 'pending-text');
      input.type = 'text';
      input.placeholder = 'или текстовый ответ…';
      const send = el('button', '', 'Ответить текстом');
      send.type = 'button';
      const sendText = () => {
        const text = input.value.trim();
        if (!text) return;
        submitPendingAnswer({ question_index: q.index, text });
      };
      send.addEventListener('click', sendText);
      input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); sendText(); } });
      row.appendChild(input);
      row.appendChild(send);
      actions.appendChild(row);
    }
  }
  const skip = el('button', 'skip-btn', '⏭ Skip');
  skip.type = 'button';
  skip.addEventListener('click', () => submitPendingAnswer({ skip: true }));
  actions.appendChild(skip);
  box.appendChild(actions);
}

async function loadDetail() {
  const sid = state.selected;
  if (!sid || state.detailFor || state.fatal) return;
  const req = ++state.detailReq;
  state.detailFor = sid;
  try {
    const data = await api(`/api/sessions/${encodeURIComponent(sid)}`);
    // Ответ чужой сессии или устаревший (после A→B→A) — выбрасываем.
    if (state.selected !== sid || state.detailReq !== req) return;
    state.detail = data;
    if (data.feed) state.feed = data.feed;
    renderFeed();
    renderFeedBanner();
    renderHeader(data.session);
    renderPending();
    renderPendingPermissions();
  } catch (err) {
    if (state.selected === sid) toast(`Сессия: ${err.message}`, true);
  } finally {
    // Только свой запрос снимает guard: stale-ответ того же sid не должен
    // открывать окно для поллинга и инвалидировать свежую загрузку.
    if (state.detailFor === sid && state.detailReq === req) state.detailFor = '';
  }
}

function eventTypeClass(ev) {
  switch (ev.type) {
    case 'user_message': return 'user';
    case 'assistant_message': return 'assistant';
    case 'assistant_note': return 'assistant note';
    case 'tool_started':
    case 'tool_finished': return 'tool';
    case 'question': return 'question';
    case 'answer': return 'answer';
    case 'attachment': return 'attachment';
    default: return 'system';
  }
}

function addMetaRow(row, ev) {
  if (!ev.meta) return;
  if (ev.type === 'tool_started' || ev.type === 'tool_finished') {
    const details = el('details');
    details.dataset.seq = String(ev.seq);
    const summary = el('summary', '', `🔧 ${ev.meta.tool || ev.text || 'tool'}`);
    details.appendChild(summary);
    if (ev.meta.input) {
      const pre = el('pre', '', ev.meta.input);
      details.appendChild(pre);
    }
    if (ev.meta.output) {
      const pre = el('pre', '', ev.meta.output);
      details.appendChild(pre);
    }
    row.appendChild(details);
    return;
  }
  if (ev.type === 'question' && Array.isArray(ev.meta.options)) {
    const ol = el('ol', 'pending-options');
    for (const opt of ev.meta.options) {
      if (opt && opt.label) ol.appendChild(el('li', '', opt.label));
    }
    row.appendChild(ol);
  }
}

function renderTimeline(preserveScroll = false) {
  const box = $('#timeline');
  const atBottom = !preserveScroll && box.scrollTop + box.clientHeight >= box.scrollHeight - 50;
  const openSeqs = new Set();
  for (const d of box.querySelectorAll('details[data-seq]')) {
    if (d.open) openSeqs.add(d.dataset.seq);
  }
  box.replaceChildren();
  const events = Array.from(state.events.values()).sort((a, b) => {
    const ta = Date.parse(a.ts) || 0;
    const tb = Date.parse(b.ts) || 0;
    if (ta !== tb) return ta - tb;
    return (a.seq || 0) - (b.seq || 0);
  });
  if (events.length === 0 && state.inlineResults.length === 0) {
    box.appendChild(el('div', 'timeline-empty', 'Событий пока нет. История подтянется из транскрипта при первом открытии.'));
    return;
  }
  if (state.hasMore) {
    const more = el('div', 'timeline-more');
    const btn = el('button', '', 'Загрузить более старые');
    btn.type = 'button';
    btn.addEventListener('click', loadOlder);
    more.appendChild(btn);
    box.appendChild(more);
  }

  for (const ev of events) {
    // container_stats — телеметрия, в таймлайне не рендерится.
    if (ev.type === 'container_stats') continue;
    const cls = eventTypeClass(ev);
    const row = el('div', `event ${cls}`);
    const head = el('div', 'event-head');
    let who = 'system';
    if (ev.type === 'user_message') who = 'you';
    else if (ev.type === 'assistant_message' || ev.type === 'assistant_note') who = 'assistant';
    else if (ev.type === 'answer') who = 'answer';
    else if (ev.type === 'question') who = 'question';
    else if (ev.type === 'attachment') who = 'вложение';
    else if (ev.type === 'tool_started' || ev.type === 'tool_finished') who = 'tool';
    head.appendChild(el('span', '', who));
    head.appendChild(el('span', '', fmtTime(ev.ts)));
    if (ev.type === 'assistant_message' && ev.meta && ev.meta.final) {
      head.appendChild(el('span', 'final-badge', 'результат'));
    }
    if (ev.type === 'assistant_note') head.appendChild(el('span', '', 'промежуточно'));
    if (ev.meta && ev.meta.backfill) head.appendChild(el('span', '', 'история'));
    row.appendChild(head);

    const body = el('div', 'event-body');
    if (ev.type === 'attachment') {
      body.appendChild(attachmentEventBody(ev));
      row.appendChild(body);
      box.appendChild(row);
      continue;
    }
    if (ev.type === 'tool_started' || ev.type === 'tool_finished') {
      addMetaRow(body, ev);
    } else {
      renderRichText(body, ev.text || '');
      row.appendChild(body);
      addMetaRow(row, ev);
      box.appendChild(row);
      continue;
    }
    row.appendChild(body);
    box.appendChild(row);
  }

  for (const r of state.inlineResults) {
    const row = el('div', 'event command' + (r.error ? ' error' : ''));
    const head = el('div', 'event-head');
    head.appendChild(el('span', '', 'команда'));
    head.appendChild(el('span', '', r.action));
    head.appendChild(el('span', '', fmtTime(r.ts)));
    if (r.error) head.appendChild(el('span', 'final-badge', 'ошибка'));
    row.appendChild(head);
    const body = el('div', 'event-body');
    renderRichText(body, r.text || '');
    row.appendChild(body);
    box.appendChild(row);
  }

  for (const d of box.querySelectorAll('details[data-seq]')) {
    if (openSeqs.has(d.dataset.seq)) d.open = true;
  }
  if (atBottom) box.scrollTop = box.scrollHeight;
}

async function loadEvents(initial) {
  const sid = state.selected;
  if (!sid || state.fatal) return;
  // Polling не наслаивается, но initial-load новой сессии не глотаем:
  // selectSession сбрасывает eventsFor.
  if (!initial && state.eventsFor) return;
  const req = ++state.eventsReq;
  state.eventsFor = sid;
  try {
    let changed = false;
    let initialLoad = initial || state.lastEventSeq <= 0;
    for (;;) {
      if (initialLoad) {
        const data = await api(`/api/sessions/${encodeURIComponent(sid)}/events?limit=200`);
        // Ответ чужой сессии или устаревший (после A→B→A) — выбрасываем.
        if (state.selected !== sid || state.eventsReq !== req) return;
        state.events = new Map();
        for (const ev of data.events || []) state.events.set(ev.seq, ev);
        state.lastEventSeq = data.last_seq || 0;
        state.oldestSeq = oldestEventSeq();
        state.hasMore = !!data.more || (data.events || []).length >= 200;
        changed = true;
        break;
      }
      const data = await api(`/api/sessions/${encodeURIComponent(sid)}/events?after_seq=${state.lastEventSeq}&limit=200`);
      if (state.selected !== sid || state.eventsReq !== req) return;
      if (data.gap) {
        // Перечитываем хвост целиком, не отпуская eventsFor.
        initialLoad = true;
        continue;
      }
      const incoming = data.events || [];
      for (const ev of incoming) state.events.set(ev.seq, ev);
      state.lastEventSeq = Math.max(state.lastEventSeq, data.last_seq || 0);
      changed = incoming.length > 0;
      break;
    }
    setReadSeq(sid, state.lastEventSeq);
    if (changed) renderTimeline();
  } catch (err) {
    if (state.selected === sid) toast(`События: ${err.message}`, true);
  } finally {
    // Только свой запрос снимает guard: stale-ответ того же sid не должен
    // открывать окно для поллинга и инвалидировать свежую загрузку.
    if (state.eventsFor === sid && state.eventsReq === req) state.eventsFor = '';
  }
}

function oldestEventSeq() {
  let min = 0;
  for (const ev of state.events.values()) {
    if (!min || ev.seq < min) min = ev.seq;
  }
  return min;
}

async function loadOlder() {
  const sid = state.selected;
  if (!sid || !state.hasMore) return;
  const box = $('#timeline');
  const beforeHeight = box.scrollHeight;
  const beforeTop = box.scrollTop;
  const beforeSeq = state.oldestSeq || oldestEventSeq();
  if (!beforeSeq) { state.hasMore = false; renderTimeline(true); return; }
  try {
    const data = await api(`/api/sessions/${encodeURIComponent(sid)}/events?before_seq=${beforeSeq}&limit=200`);
    if (state.selected !== sid) return; // сессия сменилась — ответ чужой
    const incoming = data.events || [];
    for (const ev of incoming) state.events.set(ev.seq, ev);
    state.oldestSeq = oldestEventSeq();
    state.hasMore = !!data.more && incoming.length > 0;
    renderTimeline(true);
    box.scrollTop = beforeTop + (box.scrollHeight - beforeHeight);
  } catch (err) {
    if (state.selected === sid) toast(`История: ${err.message}`, true);
  }
}

async function selectSession(sid) {
  if (state.selected === sid && state.detail) return;
  state.selected = sid;
  state.detail = null;
  state.events = new Map();
  state.lastEventSeq = 0;
  state.oldestSeq = 0;
  state.hasMore = false;
  // Новая сессия начинает свою загрузку, даже если запрос предыдущей ещё
  // в полёте; его ответ отбросит sid-check после await.
  state.eventsFor = '';
  state.detailFor = '';
  state.pendingKey = null;
  state.attachments = [];
  state.inlineResults = [];
  closeFileView();
  clearActionPoll();
  resetActionAudio();
  const known = state.sessions.find(x => x.sid === sid);
  setReadSeq(sid, known ? (known.last_seq || 0) : 0);
  renderList();
  renderPending();
  renderPendingPermissions();
  renderAttachments();
  notifyAddonSessionSelect(sid); // панели аддонов (4.2)
  $('#action-output').hidden = true;
  $('#timeline').replaceChildren();
  await Promise.all([loadDetail(), loadEvents(true), loadAttachments()]);
  if (state.detail && state.detail.session) setReadSeq(sid, state.lastEventSeq);
  renderList();
}

function insertNewlineAtCursor(input) {
  if (!input) return;
  const s = input.selectionStart ?? input.value.length;
  const epos = input.selectionEnd ?? s;
  input.value = input.value.slice(0, s) + '\n' + input.value.slice(epos);
  input.selectionStart = input.selectionEnd = s + 1;
}

async function sendMessage(evt) {
  evt.preventDefault();
  const input = $('#input');
  const text = input.value;
  if (!text.trim()) return;
  const btn = $('#send');
  const status = $('#send-status');
  clearActionPoll();
  btn.disabled = true;
  status.className = 'send-status';
  status.textContent = 'отправляю…';
  try {
    const data = await api(`/api/sessions/${encodeURIComponent(state.selected)}/send`, {
      method: 'POST',
      body: JSON.stringify({ text }),
    });
    input.value = '';
    if (data.delivery === 'action') {
      // Известная команда godpack (/pwd, /last, /compact, …) — результат
      // встраивается в timeline, как обычное сообщение.
      handleCommandResponse(data.action || 'command', data);
      return;
    }
    const delivery = data.delivery === 'answer_saved' ? 'ответ сохранён' : data.delivery === 'started' ? 'сессия запущена, сообщение отправлено' : 'отправлено';
    status.className = 'send-status ok';
    status.textContent = delivery;
    setTimeout(() => { loadSessions(); loadEvents(false); loadDetail(); }, 400);
  } catch (err) {
    status.className = 'send-status bad';
    status.textContent = err.message;
    toast(`Отправка: ${err.message}`, true);
  } finally {
    btn.disabled = false;
  }
}

async function stopSession() {
  if (!state.selected) return;
  $('#stop').disabled = true;
  try {
    await api(`/api/sessions/${encodeURIComponent(state.selected)}/stop`, { method: 'POST', body: '{}' });
    toast('Escape отправлен');
    setTimeout(() => { loadSessions(); loadEvents(false); loadDetail(); }, 300);
  } catch (err) {
    toast(`Stop: ${err.message}`, true);
  } finally {
    $('#stop').disabled = false;
  }
}

// ---: in-page new session ---------------------------------

function openNewSessionModal() {
  const modal = $('#new-session-modal');
  $('#ns-error').hidden = true;
  $('#ns-error').textContent = '';
  $('#ns-name').value = '';
  $('#ns-path').value = '';
  $('#ns-topic').checked = true;

  const harness = $('#ns-harness');
  harness.value = 'claudecode';

  const backend = $('#ns-backend');
  backend.replaceChildren();
  appendBackendOptions(backend);

  const names = $('#ns-names');
  names.replaceChildren();
  const seen = new Set();
  for (const s of state.sessions) {
    for (const value of [s.session, s.path]) {
      if (!value || seen.has(value)) continue;
      seen.add(value);
      const opt = document.createElement('option');
      opt.value = value;
      names.appendChild(opt);
    }
  }

  modal.hidden = false;
  $('#ns-name').focus();
}

function closeNewSessionModal() {
  $('#new-session-modal').hidden = true;
}

function newSessionError(message) {
  const box = $('#ns-error');
  box.textContent = message || '';
  box.hidden = !message;
}

async function submitNewSession(evt) {
  if (evt) evt.preventDefault();
  const name = $('#ns-name').value.trim();
  if (!name) {
    newSessionError('Укажите имя или путь сессии.');
    $('#ns-name').focus();
    return;
  }
  const payload = {
    name,
    harness: $('#ns-harness').value,
    create_topic: $('#ns-topic').checked,
  };
  const path = $('#ns-path').value.trim();
  if (path) payload.path = path;
  const backend = $('#ns-backend').value;
  if (backend) payload.backend = backend;

  const createBtn = $('#ns-create');
  createBtn.disabled = true;
  newSessionError('');
  try {
    const data = await api('/api/actions/new', {
      method: 'POST',
      body: JSON.stringify({ args: JSON.stringify(payload) }),
    });
    if (data.error) throw new Error(data.error);
    closeNewSessionModal();
    toast(`Сессия «${name}» создана`);
    await loadSessions();
    const shortName = name.split(/[\\/]/).filter(Boolean).pop() || name;
    const created = state.sessions.find((s) => s.session === shortName || s.name === shortName);
    if (created) openSession(created.sid);
  } catch (err) {
    newSessionError(err.message || String(err));
  } finally {
    createBtn.disabled = false;
  }
}

// appendHighlighted — безопасная подсветка совпадения в тексте.
function appendHighlighted(parent, text, query) {
  const q = String(query || '').trim();
  if (!q) {
    parent.appendChild(document.createTextNode(text));
    return;
  }
  const source = String(text || '');
  const lower = source.toLowerCase();
  const needle = q.toLowerCase();
  let i = 0;
  while (i < source.length) {
    const pos = lower.indexOf(needle, i);
    if (pos < 0) {
      parent.appendChild(document.createTextNode(source.slice(i)));
      break;
    }
    if (pos > i) parent.appendChild(document.createTextNode(source.slice(i, pos)));
    parent.appendChild(el('mark', '', source.slice(pos, pos + q.length)));
    i = pos + q.length;
  }
}

function bind() {
  $('#search').addEventListener('input', (e) => {
    state.search = e.target.value;
    renderList();
  });
  $('#search').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      const first = document.querySelector('#session-list .srow');
      if (first) first.click();
      return;
    }
    if (e.key === 'Escape') {
      e.preventDefault();
      $('#search').value = '';
      state.search = '';
      renderList();
      $('#search').blur();
    }
  });
  $('#tab-overview').addEventListener('click', () => setView('overview'));
  $('#tab-automations').addEventListener('click', () => setView('automations'));
  $('#tab-sessions').addEventListener('click', () => setView('sessions'));
  $('#tab-pins').addEventListener('click', () => setView('pins'));
  $('#wire-add').addEventListener('click', () => openWireEditor(null));
  $('#wire-save').addEventListener('click', saveWire);
  $('#wire-match-add').addEventListener('click', () => { addWireMatchRow('', 'eq', ''); syncWireJSON(); });
  $('#wire-payload-add').addEventListener('click', () => { addWirePayloadRow('', ''); syncWireJSON(); });
  for (const id of ['wire-id', 'wire-title', 'wire-target', 'wire-max']) {
    const node = $('#' + id);
    if (node) node.addEventListener('input', syncWireJSON);
  }
  for (const id of ['wire-enabled', 'wire-replay']) {
    const node = $('#' + id);
    if (node) node.addEventListener('change', syncWireJSON);
  }
  $('#wire-from').addEventListener('change', syncWireJSON);
  $('#wire-to').addEventListener('change', () => { updateWireTargets(); syncWireJSON(); });
  $('#wire-editor').addEventListener('input', () => {
    clearTimeout(wireJSONTimer);
    wireJSONTimer = setTimeout(applyWireJSON, 350);
  });
  $('#wire-export').addEventListener('click', exportPinsWires);
  $('#wire-import').addEventListener('click', () => $('#wire-import-file').click());
  $('#wire-import-file').addEventListener('change', importPinsWires);
  $('#inspector-toggle').addEventListener('click', () => setInspectorHidden(!state.inspectorHidden));
  $('#inspector-close').addEventListener('click', () => setInspectorHidden(true));
  $('#insp-schedule-open').addEventListener('click', () => { $('#settings').hidden = true; openSchedule(selectedSessionName()); });
  renderCommandSurfaces();
  $('#composer').addEventListener('submit', sendMessage);
  //: Enter = отправка; Shift+Enter = стандартный перенос;
  // Cmd/Ctrl+Enter = перенос (выбор владельца). IME-композиция Enter не
  // отправляет (иначе ломается ввод нелатиницей).
  $('#input').addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.isComposing || e.keyCode === 229) return;
    if (e.metaKey || e.ctrlKey) {
      e.preventDefault();
      insertNewlineAtCursor(e.target);
      return;
    }
    if (e.shiftKey) return; // браузер сам вставит перенос
    e.preventDefault();
    sendMessage(e);
  });
  $('#stop').addEventListener('click', stopSession);
  $('#schedule-header-open').addEventListener('click', () => openSchedule(selectedSessionName()));
  $('#new-session').addEventListener('click', openNewSessionModal);
  $('#ns-form').addEventListener('submit', submitNewSession);
  $('#ns-cancel').addEventListener('click', closeNewSessionModal);
  $('#ns-close').addEventListener('click', closeNewSessionModal);
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !$('#new-session-modal').hidden) {
      e.preventDefault();
      closeNewSessionModal();
      return;
    }
    if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return;
    const t = e.target;
    if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable)) return;
    if (!$('#settings').hidden || !$('#schedule').hidden || !$('#new-session-modal').hidden) return;
    e.preventDefault();
    setView('sessions');
    $('#search').focus();
    $('#search').select();
  });
  for (const btn of document.querySelectorAll('.actions-grid button[data-action]')) {
    btn.addEventListener('click', () => runAction(btn.dataset.action));
  }
  $('#backend-select').addEventListener('change', (e) => {
    const value = e.target.value;
    e.target.value = '';
    if (value) runAction('backend', value);
  });
  $('#attach').addEventListener('click', () => $('#upload').click());
  $('#audio-select').addEventListener('change', (e) => {
    const value = e.target.value;
    e.target.value = '';
    if (value) runAction(value);
  });
  $('#send-file').addEventListener('click', () => {
    const path = window.prompt('Путь к локальному файлу/фото (можно с caption через пробел):');
    if (!path || !path.trim()) return;
    const first = path.trim().split(/\s+/)[0];
    const action = /\.(jpe?g|png)$/i.test(first) ? 'photo' : 'file';
    runAction(action, path.trim());
  });
  $('#upload').addEventListener('change', async (e) => {
    const file = e.target.files && e.target.files[0];
    e.target.value = '';
    if (!file || !state.selected) return;
    const sid = state.selected;
    const fd = new FormData();
    fd.append('file', file);
    showActionOutput('upload · выполняется…', '', false);
    try {
      const res = await fetch(`/api/sessions/${encodeURIComponent(sid)}/upload`, {
        method: 'POST',
        headers: { 'X-Godpack-Token': TOKEN },
        body: fd,
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error((data && data.error && data.error.message) || `HTTP ${res.status}`);
      showActionOutput('upload · готово', data.path || '', false);
      refreshAfterAction();
    } catch (err) {
      showActionOutput('upload · ошибка', err.message, true);
    }
  });
  $('#action-output-close').addEventListener('click', () => {
    clearActionPoll();
    resetActionAudio();
    $('#action-output').hidden = true;
    const section = $('#action-output-section');
    if (section) section.hidden = true;
  });
  $('#action-output-download').addEventListener('click', () => {
    if (actionAudio.blob) downloadBlob(actionAudio.blob, actionAudio.name);
  });
  $('#file-view-close').addEventListener('click', closeFileView);
  $('#file-view').addEventListener('click', (e) => { if (e.target === $('#file-view')) closeFileView(); });
  $('#file-view-download').addEventListener('click', downloadFileView);
  $('#file-view-md-toggle').addEventListener('click', toggleFileViewMarkdown);
  $('#refresh').addEventListener('click', () => {
    loadSessions();
    loadDetail();
    loadEvents(false);
    loadAttachments();
  });
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) {
      loadSessions();
      if (state.selected) loadEvents(false);
    }
  });
  decorateUiIcons();
}

// pollTimers — id интервалов поллинга: при 401 их нужно
// остановить (см. handleAuthFailure), иначе каждый тик долбит сервер и
// перерисовывает форму логина.
const pollTimers = [];
function stopPolling() {
  while (pollTimers.length) clearInterval(pollTimers.pop());
}

function startPolling() {
  pollTimers.push(
    setInterval(() => { if (!document.hidden) loadSessions(); }, 2000),
    setInterval(() => { if (!document.hidden && state.selected) loadEvents(false); }, 1000),
    setInterval(() => { if (!document.hidden && state.selected) loadDetail(); }, 5000),
  );
}

// watchServerGeneration — самооздоровление вкладки после деплоя: пока
// вкладка открыта, listener может перезапуститься (новый бинарь) — SSE
// умирает, in-memory состояние протухает. /api/health отдаёт started_at
// поколения сервера: сменилось → перезагружаемся (view восстановится из
// localStorage). Тихо: ошибки сети/401 обрабатывает остальной UI.
//
//: одного started_at недостаточно. Вкладка может выполнять
// app.js СТАРЕЕ сервера (кэш статики прошлых поколений): тогда первый же
// check запоминает ТЕКУЩИЙ started_at как базовый, и reload не случится
// никогда — именно так watchdog «не лечил» залипшую вкладку. Поэтому
// сверяем ещё и сборку: OWN_BUILD (вшита в этот app.js при отдаче) ≠
// health.build → немедленный reload (HTML no-store → свежие ?v= → новый
// JS). Dev-сборки ('dev'/плейсхолдер) не сравниваем — был бы вечный reload.
let serverGeneration = '';
function buildComparable() {
  return !!(OWN_BUILD && OWN_BUILD !== 'dev' && !OWN_BUILD.startsWith('__'));
}
function watchServerGeneration() {
  const check = async () => {
    try {
      const res = await fetch('/api/health', { headers: { 'X-Godpack-Token': TOKEN }, cache: 'no-store' });
      if (!res.ok) return;
      const d = await res.json();
      updateBuildBadge(d);
      const gen = d.started_at || '';
      if (gen) {
        if (!serverGeneration) serverGeneration = gen;
        else if (gen !== serverGeneration) { location.reload(); return; }
      }
      if (buildComparable() && d.build && d.build !== OWN_BUILD) location.reload();
    } catch (_) { /* сервер недоступен — попробуем на следующем тике */ }
  };
  check();
  setInterval(check, 30000);
}

// updateBuildBadge (проблема 2) — «build <хэш>» в топбаре:
// актуальную версию сборки видно глазами, а расхождение вкладки и сервера
// подсвечивается (клик = reload).
function shortBuild(b) {
  const s = String(b || '');
  return s.length > 12 ? s.slice(0, 7) : s;
}
function updateBuildBadge(health) {
  const b = $('#build-badge');
  if (!b) return;
  const own = buildComparable() ? OWN_BUILD : 'dev';
  const srvBuild = (health && health.build) || '';
  const stale = !!(srvBuild && buildComparable() && srvBuild !== OWN_BUILD);
  b.textContent = stale
    ? `build ${shortBuild(own)} (сервер: ${shortBuild(srvBuild)})`
    : `build ${shortBuild(own)}`;
  b.classList.toggle('stale', stale);
  b.title = stale
    ? 'Вкладка выполняет старую сборку UI — нажмите, чтобы обновить'
    : `Сборка UI: ${own}${health && health.version ? ` · версия ${health.version}` : ''}`;
  b.onclick = stale ? () => location.reload() : null;
}

async function init() {
  if (!TOKEN) {
    renderLogin();
    return;
  }
  bind();
  //: версия сборки видна сразу, даже если /api/health ещё
  // не ответил (или недоступен) — «залипшую» вкладку видно глазами.
  updateBuildBadge(null);
  watchServerGeneration();
  let startView = 'overview';
  try {
    startView = localStorage.getItem('godpack.startView') || localStorage.getItem('godpack.view') || 'overview';
  } catch (_) { /* noop */ }
  // Deep link: #view=<view> (например #view=page:city:0) перекрывает
  // сохранённый вид только на этот заход (не записывается).
  const h = (location.hash || '').match(/^#view=(.+)$/);
  if (h && h[1]) {
    startView = decodeURIComponent(h[1]);
    try { localStorage.removeItem('godpack.startView'); } catch (_) { /* noop */ }
  }
  // Восстановленная страница аддона (page:...) требует смонтированных
  // панелей — ждём загрузки аддонов; обычные виды не блокируем.
  if (typeof startView === 'string' && startView.startsWith('page:')) {
    await loadAddonsState();
  } else {
    loadAddonsState();
  }
  state.inspectorHidden = false;
  try { state.inspectorHidden = localStorage.getItem('godpack.inspectorHidden') === '1'; } catch (_) { /* noop */ }
  // P5.1: на узком экране (<1024) инспектор автосворачивается — центр
  // не должен проигрывать борьбу за ширину. Только прятать: ручное
  // раскрытие владельца не откатываем до следующего пересечения порога.
  const narrow = matchMedia('(max-width: 1024px)');
  const autoCollapseInspector = () => { if (narrow.matches) setInspectorHidden(true); };
  narrow.addEventListener('change', autoCollapseInspector);
  if (narrow.matches) state.inspectorHidden = true;
  setInspectorHidden(state.inspectorHidden);
  setView(startView, { skipAuto: true });
  await loadSessions();
  startPolling();
}

init();

// --- theme ---
// Управление — через реестр window.godpackTheme (webui/theme.js):
// режимы auto/light/dark, событие godpack:themechange, дефолт — светлая.
function themeManager() { return window.godpackTheme || null; }

function syncThemeControls() {
  const mgr = themeManager();
  const cur = mgr ? mgr.get() : { id: 'light', resolved: document.documentElement.dataset.theme || 'light' };
  const btn = $('#theme-toggle');
  if (btn) {
    //: иконка темы из спрайта;: не затирать подпись.
    if (!btn.querySelector('.ui-icon') && !btn.querySelector('.btn-label')) {
      btn.textContent = cur.resolved === 'light' ? '🌙' : '☀️';
    }
    btn.title = cur.resolved === 'light' ? 'Тёмная тема' : 'Светлая тема';
  }
  for (const r of document.querySelectorAll('input[name="theme"]')) r.checked = r.value === cur.id;
}

function setTheme(mode) {
  const mgr = themeManager();
  if (mgr) mgr.set(mode);
  else document.documentElement.dataset.theme = mode === 'dark' ? 'dark' : 'light';
  syncThemeControls();
}

function toggleTheme() {
  const mgr = themeManager();
  const resolved = mgr ? mgr.get().resolved : (document.documentElement.dataset.theme || 'light');
  setTheme(resolved === 'light' ? 'dark' : 'light');
}

// Список тем в настройках строится из реестра: добавление темы не требует
// правок HTML/компонентов.
function renderThemeChoices() {
  const box = $('#set-themes');
  if (!box) return;
  const mgr = themeManager();
  const list = mgr ? mgr.list()
    : [{ id: 'light', label: 'Светлая' }, { id: 'dark', label: 'Тёмная' }];
  if (box.dataset.rendered !== '1') {
    box.replaceChildren();
    for (const t of list) {
      const lab = el('label', 'theme-choice');
      const r = el('input');
      r.type = 'radio';
      r.name = 'theme';
      r.value = t.id;
      r.addEventListener('change', () => { if (r.checked) setTheme(t.id); });
      lab.appendChild(r);
      lab.appendChild(document.createTextNode(' ' + t.label));
      box.appendChild(lab);
    }
    box.dataset.rendered = '1';
  }
  syncThemeControls();
}

function initTheme() {
  renderThemeChoices();
  if (themeManager()) themeManager().onChange(syncThemeControls);
}

// --- settings / personal cabinet ---
function settingsKV(label, value) {
  const k = el('div', 'k', label);
  const v = el('div', 'v', value === undefined || value === null || value === '' ? '—' : String(value));
  return [k, v];
}

function renderSettings(data) {
  const inst = $('#settings-instance');
  inst.replaceChildren();
  const kv = [
    ['версия', data.version],
    ['сборка', data.build],
    ['PID listener', data.pid],
    ['listener с', data.listener_started_at],
    ['конфиг', data.config_path],
    ['event log', data.event_log_dir],
    ['сессий', data.sessions],
    ['фида', data.feed ? `${data.feed.status} · ${data.feed.sessions} сессий` : '—'],
    ['UI', `${data.ui.port} · retention ${data.ui.event_retention_days} дн.`],
  ];
  for (const [k, v] of kv) {
    const [a, b] = settingsKV(k, v);
    inst.appendChild(a);
    inst.appendChild(b);
  }
  $('#set-enabled').checked = !!data.enabled;
  $('#set-interp').checked = !!(data.interpreter && data.interpreter.enabled);
  $('#set-interp-model').textContent = data.interpreter ? `модель: ${data.interpreter.model}` : '';

  const backendBox = $('#set-default-backend');
  backendBox.replaceChildren();
  state.settingsBackend = data.default_backend || '';
  const backendOptions = (data.backends || []).map((b) => [b, b]);
  if (!backendOptions.length) {
    backendBox.appendChild(el('div', 'settings-hint', 'Backend’ы не настроены — добавь их в ~/.godpack.json.'));
  }
  for (const [value, label] of backendOptions) {
    const labelNode = el('label', 'backend-choice');
    const radio = el('input');
    radio.type = 'radio';
    radio.name = 'default-backend';
    radio.value = value;
    radio.checked = value === state.settingsBackend;
    radio.addEventListener('change', () => {
      if (!radio.checked) return;
      state.settingsBackend = value;
      applySettings();
    });
    labelNode.appendChild(radio);
    if (value) labelNode.appendChild(backendIconNode(value));
    labelNode.appendChild(el('span', '', label));
    backendBox.appendChild(labelNode);
  }
  let startView = 'overview';
  try {
    startView = localStorage.getItem('godpack.startView') || 'overview';
  } catch (_) { /* noop */ }
  $('#set-start-view').value = startView;

  // Р4.5: аддоны (серверные переключатели).
  const box = $('#settings-addons');
  box.replaceChildren();
  for (const a of data.addons || []) {
    const row = el('label', 'settings-row');
    row.appendChild(el('span', '', (a.title || a.id) + (a.version ? ' · v' + a.version : '')));
    const cb = el('input');
    cb.type = 'checkbox';
    cb.checked = !!a.enabled;
    cb.addEventListener('change', () => {
      // Гранты дисковых аддонов — advisory (§6): показываем декларацию
      // пинов и спрашиваем подтверждение при включении.
      const grants = addonGrantText(a);
      if (cb.checked && a.external && grants &&
          !window.confirm(`Дисковый аддон ${a.id} объявляет доступ:\n${grants}\n\nВключить?`)) {
        cb.checked = false;
        return;
      }
      toggleAddon(a.id, cb.checked, cb);
    });
    row.appendChild(cb);
    box.appendChild(row);
    if (a.description) box.appendChild(el('div', 'settings-hint', a.description));
    const grants = addonGrantText(a);
    // Декларация доступа — только для дисковых аддонов (внешний код).
    // У встроенных аддонов это технический шум: они часть ядра.
    if (grants && a.external) {
      box.appendChild(el('div', 'settings-hint', `дисковый аддон · ${grants}`));
    }
  }
  if (!data.addons || data.addons.length === 0) {
    box.appendChild(el('div', 'settings-hint', 'аддонов нет'));
  }
  renderThemeChoices();
  $('#settings-status').textContent = '';
  $('#settings-status').className = '';
}

// addonGrantText — декларация доступа аддона (Ф3, advisory):
// pins.uses/provides и capabilities из манифеста v2.
function addonGrantText(a) {
  const parts = [];
  const uses = (a.pins && a.pins.uses) || [];
  const provides = (a.pins && a.pins.provides) || [];
  if (uses.length) parts.push('читает: ' + uses.join(', '));
  if (provides.length) parts.push('поставляет: ' + provides.join(', '));
  if (Array.isArray(a.capabilities) && a.capabilities.length) {
    parts.push('возможности: ' + a.capabilities.join(', '));
  }
  return parts.join(' · ');
}

// --- Доступы: политика и внешние токены (Ф3) ---

async function loadAccessSettings() {
  const box = $('#settings-access');
  if (!box) return;
  try {
    const data = await api('/api/access');
    renderAccessSettings(data);
  } catch (err) {
    box.replaceChildren(el('div', 'settings-hint bad', 'Доступы: ' + err.message));
  }
}

async function accessApply(payload) {
  try {
    await api('/api/access', { method: 'POST', body: JSON.stringify(payload) });
    toast('Политика обновлена');
    await loadAccessSettings();
  } catch (err) {
    toast('Доступы: ' + err.message, true);
  }
}

async function accessCreateToken(labelInput, projectInput, pinInput, out) {
  const label = labelInput.value.trim();
  const project = projectInput.value.trim();
  const pin = pinInput.value.trim();
  if (!label || !pin) { toast('Нужны label и pin', true); return; }
  try {
    const data = await api('/api/access/tokens', {
      method: 'POST',
      body: JSON.stringify({ label, projects: project ? [project] : [], pins: pin ? [pin] : [] }),
    });
    out.hidden = false;
    out.textContent = 'токен (показывается один раз): ' + data.token;
    projectInput.value = ''; pinInput.value = '';
    await loadAccessSettings();
  } catch (err) {
    toast('Токен: ' + err.message, true);
  }
}

async function accessRevokeToken(id) {
  if (!window.confirm(`Отозвать токен ${id}?`)) return;
  try {
    await api('/api/access/tokens/' + encodeURIComponent(id), { method: 'DELETE' });
    toast('Токен отозван');
    await loadAccessSettings();
  } catch (err) {
    toast('Токен: ' + err.message, true);
  }
}

function renderAccessSettings(data) {
  const box = $('#settings-access');
  if (!box) return;
  box.replaceChildren();
  const projects = (data && data.permissions && data.permissions.projects) || {};
  const names = Object.keys(projects).sort();
  if (!names.length) {
    box.appendChild(el('div', 'settings-hint', 'Правил пока нет — дефолты: full, safe-пины разрешены, опасные запрещены.'));
  }
  for (const name of names) {
    const p = projects[name] || {};
    const row = el('div', 'settings-row');
    row.appendChild(el('span', '', name));
    const sel = el('select');
    for (const v of ['full', 'gated']) {
      const o = el('option', '', v);
      o.value = v;
      sel.appendChild(o);
    }
    sel.value = (p.agent && p.agent.autonomy) || 'full';
    sel.addEventListener('change', () => accessApply({ action: 'set_agent', project: name, agent: sel.value }));
    row.appendChild(sel);
    box.appendChild(row);
    const bits = [];
    if (p.pins && p.pins.deny && p.pins.deny.length) bits.push('deny: ' + p.pins.deny.join(', '));
    if (p.pins && p.pins.dangerous && p.pins.dangerous.length) bits.push('опасные: ' + p.pins.dangerous.join(', '));
    for (const sname of Object.keys(p.sessions || {}).sort()) {
      const a = (p.sessions[sname] && p.sessions[sname].agent) || {};
      bits.push(`сессия ${sname}: ${a.autonomy || 'наследует'}`);
    }
    if (bits.length) box.appendChild(el('div', 'settings-hint', bits.join(' · ')));
  }

  // Форма изменений: проект/сессия/пин.
  const form = el('div', 'settings-row');
  const projectInput = el('input');
  projectInput.placeholder = 'проект';
  projectInput.style.minWidth = '120px';
  const sessionInput = el('input');
  sessionInput.placeholder = 'сессия (опц.)';
  sessionInput.style.minWidth = '120px';
  const pinInput = el('input');
  pinInput.placeholder = 'пин (опц.)';
  pinInput.style.minWidth = '200px';
  pinInput.setAttribute('list', 'access-danger-pins');
  form.append(projectInput, sessionInput, pinInput);
  box.appendChild(form);
  const list = el('datalist');
  list.id = 'access-danger-pins';
  for (const pin of (data && data.dangerous_pins) || []) {
    const o = el('option');
    o.value = pin;
    list.appendChild(o);
  }
  box.appendChild(list);

  const actions = el('div', 'settings-row');
  const mk = (label, cls, fn) => {
    const b = el('button', cls || '', label);
    b.type = 'button';
    b.addEventListener('click', fn);
    return b;
  };
  const payload = (action, extra = {}) => Object.assign({
    action,
    project: projectInput.value.trim(),
    session: sessionInput.value.trim(),
    pin: pinInput.value.trim(),
  }, extra);
  actions.append(
    mk('Ограниченный (gated)', '', () => accessApply(payload('set_agent', { agent: 'gated' }))),
    mk('Полный (full)', '', () => accessApply(payload('set_agent', { agent: 'full' }))),
    mk('разрешить опасный', '', () => accessApply(payload('grant'))),
    mk('запретить', '', () => accessApply(payload('deny'))),
    mk('снять запрет', '', () => accessApply(payload('allow'))),
    mk('снять грант/запрет', '', () => accessApply(payload('revoke'))),
  );
  box.appendChild(actions);

  // Внешние токены.
  box.appendChild(el('div', 'settings-hint', 'Внешние токены (доступ к проекту и пину):'));
  for (const t of (data && data.tokens) || []) {
    const row = el('div', 'settings-row');
    const scope = [
      (t.scopes.projects || []).join(',') || 'все проекты',
      (t.scopes.pins || []).join(','),
    ].join(' · ');
    row.appendChild(el('span', '', `${t.id}${t.label ? ' · ' + t.label : ''} — ${scope}`));
    row.appendChild(mk('отозвать', 'danger', () => accessRevokeToken(t.id)));
    box.appendChild(row);
  }
  const tokenForm = el('div', 'settings-row');
  const labelInput = el('input');
  labelInput.placeholder = 'метка (латиницей)';
  labelInput.style.minWidth = '140px';
  const tProject = el('input');
  tProject.placeholder = 'проект';
  tProject.style.minWidth = '100px';
  const tPin = el('input');
  tPin.placeholder = 'пин';
  tPin.style.minWidth = '160px';
  const out = el('div', 'settings-hint mono');
  out.hidden = true;
  tokenForm.append(labelInput, tProject, tPin,
    mk('выпустить', '', () => accessCreateToken(labelInput, tProject, tPin, out)));
  box.appendChild(tokenForm);
  box.appendChild(out);
}

function fmtTokens(n) {
  n = Number(n) || 0;
  if (Math.abs(n) < 1000) return String(n);
  if (Math.abs(n) < 1e6) return (n / 1e3).toFixed(1) + 'k';
  if (Math.abs(n) < 1e9) return (n / 1e6).toFixed(1) + 'M';
  return (n / 1e9).toFixed(1) + 'B';
}

async function loadUsageSettings() {
  const box = $('#settings-usage');
  const sel = $('#usage-window');
  if (!box || !sel) return;
  box.textContent = 'загружаю…';
  try {
    const rep = await api('/api/usage?window=' + encodeURIComponent(sel.value || 'today'));
    const items = rep.items || [];
    if (!items.length) {
      box.textContent = 'нет данных — usage-файлы ещё не наполнены';
      return;
    }
    const lines = items.map((a) =>
      `${a.project} · ${a.backend}: ${a.calls} calls · in ${fmtTokens(a.in)} · cr ${fmtTokens(a.cache_read)} · out ${fmtTokens(a.out)}` +
      (a.cache_write ? ` · cw ${fmtTokens(a.cache_write)}` : ''));
    const t = rep.totals || {};
    lines.push(`итого: ${t.calls || 0} calls · in ${fmtTokens(t.in)} · cr ${fmtTokens(t.cache_read)} · cw ${fmtTokens(t.cache_write)} · out ${fmtTokens(t.out)}`);
    box.textContent = lines.join('\n');
  } catch (err) {
    box.textContent = 'Токены: ' + err.message;
  }
}

// Settings nav (P3): вкладки по группам + живой поиск.
// Поиск фильтрует секции по тексту (всё уже в DOM), скрывает пустые
// группы и раскрывает details при совпадении.
const SETTINGS_TABS = [
  { id: 'all', label: 'Все' },
  { id: 'general', label: 'Общие' },
  { id: 'extensions', label: 'Расширения' },
  { id: 'connection', label: 'Подключение' },
  { id: 'access', label: 'Доступы' },
  { id: 'diagnostics', label: 'Техника' },
];

let settingsActiveTab = 'all';

function settingsGroups() {
  return Array.from(document.querySelectorAll('.settings-group[data-group]'));
}

function applySettingsFilter() {
  const q = ($('#settings-search').value || '').trim().toLowerCase();
  const tab = settingsActiveTab;
  for (const group of settingsGroups()) {
    if (tab !== 'all' && group.dataset.group !== tab) { group.hidden = true; continue; }
    if (!q) {
      group.hidden = false;
      for (const sec of group.querySelectorAll('.settings-section')) sec.hidden = false;
      continue;
    }
    let any = false;
    for (const sec of group.querySelectorAll('.settings-section')) {
      const hit = sec.textContent.toLowerCase().includes(q)
        || (group.querySelector('.settings-group-title, summary') || {}).textContent?.toLowerCase().includes(q);
      sec.hidden = !hit;
      if (hit) any = true;
    }
    group.hidden = !any;
    if (any && group.tagName === 'DETAILS') group.open = true;
  }
}

function initSettingsNav() {
  const tabsBox = $('#settings-tabs');
  if (!tabsBox || tabsBox.childElementCount) return;
  for (const t of SETTINGS_TABS) {
    const b = el('button', 'settings-tab' + (t.id === settingsActiveTab ? ' on' : ''), t.label);
    b.type = 'button';
    b.addEventListener('click', () => {
      settingsActiveTab = t.id;
      for (const x of tabsBox.children) x.classList.toggle('on', x === b);
      applySettingsFilter();
    });
    tabsBox.appendChild(b);
  }
  $('#settings-search').addEventListener('input', applySettingsFilter);
  $('#settings-open').addEventListener('click', () => {
    // при каждом открытии — чистый взгляд: без фильтра
    $('#settings-search').value = '';
    applySettingsFilter();
  });
}

let paletteSel = 0;

function paletteItems() {
  const items = [
    { label: 'Обзор', kind: 'Переход', run: () => setView('overview') },
    { label: 'Сессии', kind: 'Переход', run: () => setView('sessions') },
    { label: 'Пины', kind: 'Переход', run: () => setView('pins') },
    { label: 'Автоматизации', kind: 'Переход', run: () => setView('automations') },
    { label: 'Новая сессия', kind: 'Действие', run: openNewSessionModal },
    { label: 'Настройки', kind: 'Действие', run: openSettings },
    { label: 'Расписания', kind: 'Действие', run: () => openSchedule(selectedSessionName()) },
    { label: 'Переключить тему', kind: 'Действие', run: () => $('#theme-toggle').click() },
    { label: 'Горячие клавиши', kind: 'Справка', hint: '?', run: openShortcuts },
  ];
  const sel = selectedSessionName();
  if (sel) {
    for (const c of SESSION_COMMANDS) {
      items.push({
        label: c.label, kind: `Сессия · ${sel}`, hint: c.cmd,
        // Команды с аргументом (action=null) — в composer, остальные — сразу.
        run: () => {
          setView('sessions');
          if (c.action) { runAction(c.action); return; }
          const input = $('#input');
          input.value = c.cmd + ' ';
          input.focus();
        },
      });
    }
  }
  return items;
}

// Fuzzy: подстрока в начале > подстрока > подпоследовательность.
function fuzzyScore(query, text) {
  const q = query.toLowerCase(), t = text.toLowerCase();
  if (!q) return 1;
  const i = t.indexOf(q);
  if (i === 0) return 3;
  if (i > 0) return 2;
  let ti = 0;
  for (const ch of q) {
    ti = t.indexOf(ch, ti);
    if (ti < 0) return 0;
    ti++;
  }
  return 1;
}

function paletteFiltered() {
  const q = $('#palette-input').value.trim();
  return paletteItems()
    .map((it) => ({ it, score: Math.max(fuzzyScore(q, it.label), fuzzyScore(q, it.hint || ''), fuzzyScore(q, it.kind || '') / 2) }))
    .filter((x) => x.score > 0)
    .sort((a, b) => b.score - a.score)
    .map((x) => x.it);
}

function renderPalette() {
  const items = paletteFiltered();
  if (paletteSel >= items.length) paletteSel = Math.max(0, items.length - 1);
  const box = $('#palette-list');
  box.textContent = '';
  if (!items.length) {
    box.appendChild(el('div', 'palette-empty', 'Ничего не найдено.'));
    return;
  }
  items.forEach((it, i) => {
    const row = el('div', 'palette-item' + (i === paletteSel ? ' sel' : ''));
    row.setAttribute('role', 'option');
    if (i === paletteSel) row.setAttribute('aria-selected', 'true');
    row.appendChild(el('span', 'pl-label', it.label));
    if (it.hint) row.appendChild(el('span', 'pl-hint', it.hint));
    row.appendChild(el('span', 'pl-kind', it.kind || ''));
    row.addEventListener('click', () => runPaletteItem(items, i));
    row.addEventListener('mousemove', () => { if (paletteSel !== i) { paletteSel = i; renderPalette(); } });
    box.appendChild(row);
  });
}

function runPaletteItem(items, i) {
  closePalette();
  const it = items[i];
  if (it && typeof it.run === 'function') it.run();
}

function openPalette() {
  $('#palette').hidden = false;
  $('#palette-input').value = '';
  paletteSel = 0;
  renderPalette();
  $('#palette-input').focus();
}

function closePalette() {
  $('#palette').hidden = true;
}

function bindPalette() {
  $('#palette-input').addEventListener('input', () => { paletteSel = 0; renderPalette(); });
  $('#palette-input').addEventListener('keydown', (e) => {
    const items = paletteFiltered();
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (!items.length) return;
      paletteSel = (paletteSel + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length;
      renderPalette();
      $('#palette-list').querySelector('.palette-item.sel')?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter') {
      e.preventDefault();
      runPaletteItem(items, paletteSel);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      closePalette();
    }
  });
  // Клик в затемнение закрывает; клик в карточку — нет.
  $('#palette').addEventListener('mousedown', (e) => {
    if (e.target === $('#palette')) closePalette();
  });
  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && (e.key === 'k' || e.key === 'K')) {
      e.preventDefault();
      if ($('#palette').hidden) openPalette(); else closePalette();
    } else if (e.key === 'Escape' && !$('#palette').hidden) {
      closePalette();
    }
  });
}

// --- P4.4: справочник горячих клавиш («?») -----------------
function openShortcuts() {
  $('#shortcuts').hidden = false;
}
function closeShortcuts() {
  $('#shortcuts').hidden = true;
}
function bindShortcutsHelp() {
  $('#shortcuts-close').addEventListener('click', closeShortcuts);
  $('#shortcuts').addEventListener('mousedown', (e) => {
    if (e.target === $('#shortcuts')) closeShortcuts();
  });
  document.addEventListener('keydown', (e) => {
    // «?» = Shift+/; не срабатывает в полях ввода и при открытых модалках.
    if (e.key !== '?' || e.metaKey || e.ctrlKey || e.altKey) return;
    const t = e.target;
    if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable)) return;
    if (!$('#settings').hidden || !$('#schedule').hidden || !$('#new-session-modal').hidden || !$('#palette').hidden) return;
    e.preventDefault();
    if ($('#shortcuts').hidden) openShortcuts(); else closeShortcuts();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !$('#shortcuts').hidden) closeShortcuts();
  });
}
bindShortcutsHelp();

async function openSettings() {
  $('#settings').hidden = false;
  $('#settings-status').textContent = 'загружаю…';
  $('#settings-status').className = '';
  try {
    const data = await api('/api/settings');
    renderSettings(data);
    loadAccessSettings();
    loadUsageSettings();
  } catch (err) {
    $('#settings-status').textContent = err.message;
    $('#settings-status').className = 'bad';
  }
}

function closeSettings() {
  $('#settings').hidden = true;
}

// applySettings — сохраняет изменения сразу при переключении.
// Одна модель для всех настроек: никакой кнопки «Сохранить» и скрытого
// черновика; активные сессии подхватывают backend после рестарта.
let settingsApplySeq = 0;
// P5.9: подтверждение у самой изменённой строки — видно, что именно
// сохранилось, без поиска статус-строки в подвале модалки.
function flashSavedRow(target) {
  if (!target || !target.closest) return;
  const row = target.closest('.settings-row');
  if (!row) return;
  for (const n of row.querySelectorAll('.save-flash')) n.remove();
  const f = el('span', 'save-flash', 'сохранено ✓');
  row.appendChild(f);
  setTimeout(() => f.remove(), 2000);
}
async function applySettings(ev) {
  const status = $('#settings-status');
  const seq = ++settingsApplySeq;
  status.textContent = 'сохраняю…';
  status.className = '';
  try {
    const data = await api('/api/settings', {
      method: 'POST',
      body: JSON.stringify({
        enabled: $('#set-enabled').checked,
        default_backend: state.settingsBackend,
        interpreter_enabled: $('#set-interp').checked,
      }),
    });
    if (seq !== settingsApplySeq) return;
    state.settingsBackend = data.default_backend || state.settingsBackend;
    status.textContent = 'сохранено · активные сессии — после рестарта';
    status.className = 'ok';
    flashSavedRow(ev && ev.target);
  } catch (err) {
    if (seq !== settingsApplySeq) return;
    status.textContent = err.message;
    status.className = 'bad';
  }
}

function bindSettings() {
  //: на login-экране #app вычищен и топбара нет — падение
  // $('#theme-toggle').addEventListener глотало всю инициализацию.
  if (!$('#theme-toggle')) return;
  initTheme();
  $('#theme-toggle').addEventListener('click', toggleTheme);
  initSettingsNav();
  $('#settings-open').addEventListener('click', openSettings);
  $('#settings-close').addEventListener('click', closeSettings);
  for (const sel of ['#set-enabled', '#set-interp']) {
    const node = $(sel);
    if (node) node.addEventListener('change', applySettings);
  }
  $('#schedule-open').addEventListener('click', () => { $('#settings').hidden = true; openSchedule(selectedSessionName()); });
  $('#usage-window').addEventListener('change', loadUsageSettings);
  $('#usage-refresh').addEventListener('click', loadUsageSettings);
  $('#schedule-close').addEventListener('click', closeSchedule);
  $('#schedule-form').addEventListener('submit', submitScheduleForm);
  $('#schedule-json-add').addEventListener('click', addScheduleJSON);
  $('#schedule-json-apply').addEventListener('click', () => {
    applyScheduleJSON($('#schedule-json').value, { announce: true });
  });
  $('#schedule-json').addEventListener('input', onScheduleJSONInput);
  $('#schedule-json').addEventListener('blur', () => {
    if (!state.scheduleJSONTimer) return;
    clearTimeout(state.scheduleJSONTimer);
    state.scheduleJSONTimer = null;
    applyScheduleJSON($('#schedule-json').value, { announce: true });
  });
  $('#schedule-all').addEventListener('change', () => {
    state.scheduleSession = $('#schedule-all').checked ? null : (selectedSessionName() || null);
    renderScheduleContext();
    loadSchedule();
  });
  $('#sch-scope').addEventListener('change', () => {
    syncScheduleFormVisibility();
    onScheduleDraftChanged();
  });
  $('#sch-days-mode').addEventListener('change', () => {
    syncScheduleFormVisibility();
    onScheduleDraftChanged();
  });
  $('#sch-at').addEventListener('input', onScheduleDraftChanged);
  $('#sch-name').addEventListener('input', onScheduleDraftChanged);
  $('#schedule-schema-fields').addEventListener('input', onScheduleFieldInput);
  $('#schedule-schema-fields').addEventListener('change', onScheduleFieldInput);
  for (const d of ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']) {
    $('#sch-day-' + d).addEventListener('change', onScheduleDraftChanged);
  }
  $('#sch-project').addEventListener('change', onScheduleProjectChange);
  $('#schedule-trigger-reset').addEventListener('click', resetScheduleTrigger);
  $('#schedule').addEventListener('click', (e) => { if (e.target === $('#schedule')) closeSchedule(); });
  $('#auth-start').addEventListener('click', () => { closeSettings(); runGlobalAction('auth'); });
  $('#auth-cancel').addEventListener('click', () => { closeSettings(); runGlobalAction('auth', 'cancel'); });
  $('#auth-submit').addEventListener('click', () => {
    const code = $('#auth-code').value.trim();
    if (!code) return;
    $('#auth-code').value = '';
    closeSettings();
    runGlobalAction('auth', code);
  });
  $('#set-start-view').addEventListener('change', (e) => {
    try { localStorage.setItem('godpack.startView', e.target.value); } catch (_) { /* noop */ }
    toast('Стартовый экран сохранён');
  });
  $('#settings').addEventListener('click', (e) => { if (e.target === $('#settings')) closeSettings(); });
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    if (!$('#file-view').hidden) { closeFileView(); return; }
    if (!$('#schedule').hidden) { closeSchedule(); return; }
    if (!$('#settings').hidden) closeSettings();
  });
}

bindSettings();
bindPalette();

// --- schedule panel ---
function fmtDateTime(iso) {
  if (!iso) return '—';
  const t = Date.parse(iso);
  return Number.isFinite(t) ? new Date(t).toLocaleString('ru-RU') : '—';
}

// selectedSessionName — имя (не sid) выбранной сессии.
function selectedSessionName() {
  const s = state.sessions.find((x) => x.sid === state.selected);
  return s ? s.session : '';
}

function sessionPath(name) {
  const s = state.sessions.find((x) => x.session === name);
  return s && s.path ? s.path : '';
}

// scheduleAction возвращает true, если команда дошла без ошибки.
async function scheduleAction(args) {
  const status = $('#schedule-status');
  status.textContent = 'выполняю…';
  status.className = '';
  try {
    const data = await api('/api/actions/schedule', {
      method: 'POST',
      body: JSON.stringify({ args }),
    });
    if (data.done) {
      const failed = !!data.error;
      status.textContent = data.error || (data.messages || []).join(' ') || 'готово';
      status.className = failed ? 'bad' : 'ok';
      await loadSchedule();
      return !failed;
    }
    if (data.job_id) {
      return await new Promise((resolve) => {
        const poll = setInterval(async () => {
          try {
            const job = await api(`/api/jobs/${encodeURIComponent(data.job_id)}`);
            status.textContent = (job.messages || []).join(' ') || 'выполняю…';
            if (job.done) {
              clearInterval(poll);
              status.className = job.error ? 'bad' : 'ok';
              await loadSchedule();
              resolve(!job.error);
            }
          } catch (err) {
            clearInterval(poll);
            status.textContent = err.message;
            status.className = 'bad';
            resolve(false);
          }
        }, 1000);
      });
    }
    return true;
  } catch (err) {
    status.textContent = err.message;
    status.className = 'bad';
    return false;
  }
}

function scheduleCard(a) {
  const card = el('div', 'schedule-item');
  const head = el('div', 'schedule-item-head');
  head.appendChild(el('strong', '', a.name));
  head.appendChild(el('span', a.enabled ? 'state-working' : 'state-done', a.enabled ? 'включена' : 'выключена'));
  card.appendChild(head);
  const scopeLabel = a.scope === 'project' ? `проект ${a.project || '?'}` : 'личный';
  card.appendChild(el('div', 'schedule-meta', `[${scopeLabel}] ${a.schedule} → ${a.action_type} ${a.session}`));
  const flags = [];
  if (a.backend) flags.push('backend: ' + a.backend);
  if (a.avoid_peak) flags.push('avoid_peak');
  if (a.max_late_min) flags.push('max_late ' + a.max_late_min + 'м');
  if (flags.length) card.appendChild(el('div', 'schedule-meta', flags.join(' · ')));
  card.appendChild(el('div', 'schedule-meta', `последний: ${fmtDateTime(a.last_due)}${a.last_outcome ? ' · ' + a.last_outcome : ''}`));
  card.appendChild(el('div', 'schedule-meta', `следующий: ${fmtDateTime(a.next_run)}`));

  const actions = el('div', 'schedule-actions');
  const mk = (label, cmd) => {
    const b = el('button', '', label);
    b.type = 'button';
    b.addEventListener('click', () => {
      if (typeof cmd === 'function') cmd();
      else scheduleAction(cmd);
    });
    actions.appendChild(b);
  };
  mk('▶ Run', 'run ' + a.name);
  mk(a.enabled ? '⏸ Off' : '▶ On', (a.enabled ? 'off ' : 'on ') + a.name);
  mk('✎ Edit', () => {
    const raw = window.prompt('field value (time|days|backend|workdir|avoid_peak|max_late):');
    if (!raw) return;
    const [field, ...rest] = raw.trim().split(/\s+/);
    if (!field || !rest.length) return;
    scheduleAction('edit ' + a.name + ' ' + field + ' ' + rest.join(' '));
  });
  mk('✎ Prompt', () => {
    const text = window.prompt('Новый prompt:');
    if (text && text.trim()) scheduleAction('prompt ' + a.name + ' ' + text.trim());
  });
  const del = el('button', 'danger', '🗑');
  del.type = 'button';
  del.title = 'Удалить';
  del.addEventListener('click', () => {
    if (window.confirm(`Удалить автоматику ${a.name}?`)) scheduleAction('del ' + a.name);
  });
  actions.appendChild(del);
  card.appendChild(actions);
  return card;
}

async function loadSchedule() {
  const box = $('#schedule-cards');
  try {
    const q = state.scheduleSession ? `?session=${encodeURIComponent(state.scheduleSession)}` : '';
    const data = await api('/api/schedule' + q);
    box.replaceChildren();
    const list = data.automations || [];
    if (!list.length) {
      const hint = state.scheduleSession
        ? `У проекта «${state.scheduleSession}» автоматик нет.`
        : 'Автоматик пока нет.';
      box.appendChild(el('div', 'settings-hint', hint));
      return;
    }
    for (const a of list) box.appendChild(scheduleCard(a));
  } catch (err) {
    box.replaceChildren(el('div', 'banner bad', err.message));
  }
}

function renderScheduleContext() {
  $('#schedule-title').textContent = state.scheduleSession ? `Расписания — ${state.scheduleSession}` : 'Расписания';
  $('#schedule-context').textContent = state.scheduleSession ? `проект: ${state.scheduleSession}` : 'все проекты';
  $('#schedule-all').checked = !state.scheduleSession;
}

// --- вкладка «Автоматизации» (P6.1) ---

// Действие над автоматикой через общий CLI-мост (как в модалке расписаний).
async function automationAction(args) {
  const status = $('#automations-status');
  status.textContent = 'выполняю…';
  status.className = '';
  try {
    const data = await api('/api/actions/schedule', { method: 'POST', body: JSON.stringify({ args }) });
    if (!data.done && data.job_id) {
      await new Promise((resolve) => {
        const poll = setInterval(async () => {
          try {
            const job = await api(`/api/jobs/${encodeURIComponent(data.job_id)}`);
            if (job.done) { clearInterval(poll); resolve(); }
          } catch (_) { clearInterval(poll); resolve(); }
        }, 1000);
      });
      await loadAutomationsPage();
      status.textContent = 'готово';
      status.className = 'ok';
      return;
    }
    const failed = !!data.error;
    status.textContent = data.error || (data.messages || []).join(' ') || 'готово';
    status.className = failed ? 'bad' : 'ok';
    await loadAutomationsPage();
  } catch (err) {
    status.textContent = err.message;
    status.className = 'bad';
  }
}

function automationCard(a) {
  const card = el('div', 'schedule-item');
  const head = el('div', 'schedule-item-head');
  head.appendChild(el('strong', '', a.name));
  const pill = el('span', a.enabled ? 'state-working' : 'state-done', a.enabled ? 'включена' : 'выключена');
  head.appendChild(pill);
  card.appendChild(head);
  const scopeLabel = a.scope === 'project' ? `проект ${a.project || '?'}` : 'личная';
  card.appendChild(el('div', 'schedule-meta',
    `${scopeLabel} · ${a.schedule || '—'} → ${a.action_type} ${a.session || ''}`.trim()));
  card.appendChild(el('div', 'schedule-meta',
    `следующий: ${a.next_run ? fmtDateTime(a.next_run) : '—'} · последний: ${a.last_due ? fmtDateTime(a.last_due) : '—'}${a.last_outcome ? ' · ' + a.last_outcome : ''}`));

  const actions = el('div', 'schedule-actions');
  const mk = (label, args, cls) => {
    const b = el('button', cls || '', label);
    b.type = 'button';
    b.addEventListener('click', () => automationAction(args));
    actions.appendChild(b);
  };
  mk('▶ Запустить', 'run ' + a.name);
  mk(a.enabled ? '⏸ Выключить' : '▶ Включить', (a.enabled ? 'off ' : 'on ') + a.name);
  // Крестик = полное удаление автоматики (с подтверждением).
  const del = el('button', 'danger', '✕');
  del.type = 'button';
  del.title = 'Удалить автоматику';
  del.setAttribute('aria-label', 'Удалить автоматику ' + a.name);
  del.addEventListener('click', () => {
    if (window.confirm(`Удалить автоматику ${a.name}?`)) automationAction('del ' + a.name);
  });
  actions.appendChild(del);
  card.appendChild(actions);
  return card;
}

async function loadAutomationsPage() {
  const box = $('#automations-cards');
  if (!box) return;
  try {
    const data = await api('/api/schedule');
    const list = (data && data.automations) || [];
    box.replaceChildren();
    if (!list.length) {
      box.appendChild(el('div', 'settings-hint',
        'Автоматик нет. Добавить — кнопка «Расписания» на странице сессии или из настроек.'));
    } else {
      for (const a of list) box.appendChild(automationCard(a));
    }
  } catch (err) {
    box.replaceChildren(el('div', 'banner bad', err.message));
  }
  loadNotifications();
}

// P6.2: лента исходящих уведомлений — кто/когда/что отправил в Telegram.
// Сетевой блып, разом разошедшийся по 12 топикам, здесь виден списком.
async function loadNotifications() {
  const box = $('#notifications-list');
  if (!box) return;
  try {
    const data = await api('/api/notifications?limit=50');
    const items = (data && data.notifications) || [];
    $('#notifications-count').textContent = String(items.length);
    box.replaceChildren();
    if (!items.length) {
      box.appendChild(el('div', 'empty-inline', 'Пока ничего не отправлялось.'));
      return;
    }
    for (const it of items) {
      const row = el('div', 'recent-row');
      const head = el('div', 'recent-head');
      head.appendChild(el('span', 'name', it.session));
      if (it.topic_id) head.appendChild(el('span', 'tiny muted', 'топик ' + it.topic_id));
      head.appendChild(el('span', 'time', fmtDateTime(it.ts)));
      row.appendChild(head);
      const text = el('div', 'recent-text', plainPreview(it.text, 200));
      row.appendChild(text);
      box.appendChild(row);
    }
  } catch (err) {
    box.replaceChildren(el('div', 'empty-inline', 'уведомления: ' + err.message));
  }
}

// --- schedule panel: schema-driven form (slice 7) ---

const SCHEDULE_DAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];

const SCHEDULE_FIELD_LABELS = {
  type: 'Действие',
  session: 'Сессия',
  workdir: 'Рабочий каталог',
  prompt: 'Промпт',
  backend: 'Backend',
  if_missing: 'Если сессии нет',
  max_turns: 'Max turns',
  allowed_tools: 'Allowed tools',
  avoid_peak: 'Avoid peak',
  max_late_min: 'Макс. опоздание, мин',
  ref: 'Git ref / base',
  merge: 'Merge',
  import: 'Import',
  topic: 'Topic',
  stream: 'Stream',
  notify: 'Notify',
  permissions: 'Permissions',
  max_tokens: 'Max tokens',
  keep_on_failure: 'Keep on failure',
  retention_days: 'Retention, дней',
  reuse: 'Reuse',
  max_age_hours: 'Max age, часов',
  max_reuse_runs: 'Max reuse runs',
  reset_force: 'Reset force',
  if_running: 'Если child уже работает',
};

const SCHEDULE_ACTION_HINTS = {
  spawn: 'пересоздать сессию',
  inject: 'вставить в живую сессию',
  headless: 'разовый claude -p',
  instance: 'child-worktree',
  recipe: 'прогон сценария',
};

const SCHEDULE_PRESETS = [
  {
    id: 'parent-digest',
    label: 'Родительский дайджест',
    hint: 'inject в живую сессию проекта; если сессии нет — создать (spawn).',
    suggestName: 'daily-digest',
    promptHint: 'Собери дайджест по проекту за сутки и доложи итог.',
    action: { type: 'inject', if_missing: 'spawn' },
  },
  {
    id: 'child-review',
    label: 'Child + review',
    hint: 'instance child в worktree; изменения ждут parent review.',
    suggestName: 'child-review',
    promptHint: 'Выполни задачу в отдельном worktree и оставь изменения для review.',
    action: {
      type: 'instance', merge: 'review', topic: 'none', stream: 'off',
      notify: 'none', permissions: 'gated', max_tokens: 200000,
      keep_on_failure: true, retention_days: 7, reuse: 'new', if_running: 'skip',
    },
  },
  {
    id: 'child-discard',
    label: 'Child + discard',
    hint: 'instance child; worktree удаляется, vault/tickets импортируются до удаления.',
    suggestName: 'child-discard',
    promptHint: 'Выполни разовую задачу и верни результат; знания — в vault.',
    action: {
      type: 'instance', merge: 'discard', import: ['vault', 'tickets'],
      topic: 'none', stream: 'off', notify: 'none', permissions: 'gated',
      max_tokens: 200000, keep_on_failure: true, retention_days: 7,
      reuse: 'new', if_running: 'skip',
    },
  },
  {
    id: 'headless-silent',
    label: 'Headless silent',
    hint: 'instance без child-топика и стрима; короткий итог — в parent-топик.',
    suggestName: 'silent-task',
    promptHint: 'Тихая задача (парсинг/индексация); в ответе — краткий итог.',
    action: {
      type: 'instance', merge: 'discard', import: [],
      topic: 'none', stream: 'off', notify: 'parent', permissions: 'gated',
      max_tokens: 200000, keep_on_failure: true, retention_days: 7,
      reuse: 'new', if_running: 'skip',
    },
  },
];

function isEmptyScheduleValue(v) {
  if (v === undefined || v === null) return true;
  if (typeof v === 'string') return v.trim() === '';
  if (Array.isArray(v)) return v.length === 0;
  return false;
}

function scheduleFieldMeta(name) {
  const schema = state.automationSchema;
  return schema ? (schema.fields || []).find((f) => f.name === name) || null : null;
}

function scheduleFieldLabel(field) {
  return SCHEDULE_FIELD_LABELS[field.name] || field.name;
}

function scheduleFieldApplies(field, type) {
  return !field.applies_to || !field.applies_to.length || field.applies_to.includes(type);
}

function scheduleFieldsFor(type) {
  const schema = state.automationSchema;
  if (!schema) return [];
  return (schema.fields || []).filter((f) => scheduleFieldApplies(f, type));
}

function scheduleFieldRequired(field, type) {
  return !!(field && (field.required || (field.required_for || []).includes(type)));
}

function scheduleDefaultLabel(field) {
  if (field.default === undefined) return '—';
  if (typeof field.default === 'boolean') return field.default ? 'да' : 'нет';
  return String(field.default);
}

function scheduleActionFieldWrap(name) {
  const schemaBox = $('#schedule-schema-fields');
  return schemaBox ? schemaBox.querySelector(`[data-field="${name}"]`) : null;
}

function scheduleActionControl(name) {
  const wrap = scheduleActionFieldWrap(name);
  return wrap ? wrap.querySelector('input, select, textarea') : null;
}

function setScheduleActionField(name, value) {
  if (isEmptyScheduleValue(value)) delete state.scheduleAction[name];
  else state.scheduleAction[name] = value;
}

async function loadAutomationSchema() {
  if (state.automationSchema) return state.automationSchema;
  const data = await api('/api/automations/schema');
  if (!data || !Array.isArray(data.fields) || !data.fields.length) {
    throw new Error('схема автоматизаций пуста');
  }
  state.automationSchema = data;
  return data;
}

function fillSessionDatalist() {
  const list = $('#sch-session-names');
  list.replaceChildren();
  for (const s of state.sessions) {
    const opt = document.createElement('option');
    opt.value = s.session;
    list.appendChild(opt);
  }
}

function syncScheduleFormVisibility() {
  $('#sch-project-wrap').hidden = $('#sch-scope').value !== 'project';
  const raw = !!state.scheduleRawTrigger;
  $('#sch-at').disabled = raw;
  $('#sch-days-mode').disabled = raw;
  $('#sch-days-wrap').hidden = raw || $('#sch-days-mode').value !== 'custom';
  for (const d of SCHEDULE_DAYS) {
    const box = $('#sch-day-' + d);
    if (box) box.disabled = raw;
  }
  const note = $('#schedule-trigger-note');
  if (note) {
    note.hidden = !raw;
    if (raw) {
      const type = state.scheduleRawTrigger.type || '?';
      $('#schedule-trigger-note-text').textContent =
        `JSON: триггер типа «${type}»; форма редактирует только time. Действие синхронизируется, триггер сохраняется как есть.`;
    }
  }
}

function scheduleDaysFromForm() {
  const mode = $('#sch-days-mode').value;
  if (mode === 'weekdays') return ['mon', 'tue', 'wed', 'thu', 'fri'];
  if (mode === 'custom') return SCHEDULE_DAYS.filter((d) => $('#sch-day-' + d).checked);
  return [];
}

function applyScheduleDays(days) {
  const list = Array.isArray(days) ? days.filter((d) => SCHEDULE_DAYS.includes(d)) : [];
  for (const d of SCHEDULE_DAYS) $('#sch-day-' + d).checked = list.includes(d);
  if (!list.length) {
    $('#sch-days-mode').value = 'daily';
  } else if (list.length === 5 && ['mon', 'tue', 'wed', 'thu', 'fri'].every((d) => list.includes(d))) {
    $('#sch-days-mode').value = 'weekdays';
  } else {
    $('#sch-days-mode').value = 'custom';
  }
}

function buildScheduleTrigger() {
  if (state.scheduleRawTrigger) return JSON.parse(JSON.stringify(state.scheduleRawTrigger));
  const trigger = { type: 'time', at: ($('#sch-at').value || '').trim() };
  const days = scheduleDaysFromForm();
  if (days.length) trigger.days = days;
  return trigger;
}

function buildScheduleAutomation() {
  const name = $('#sch-name').value.trim();
  const scope = $('#sch-scope').value || 'project';
  const project = $('#sch-project').value.trim();
  const type = String(state.scheduleAction.type || '');
  const hasSchema = !!state.automationSchema;
  const applicable = new Set(scheduleFieldsFor(type).map((f) => f.name));
  const action = {};
  for (const [k, v] of Object.entries(state.scheduleExtras.action)) action[k] = v;
  for (const [k, v] of Object.entries(state.scheduleAction)) {
    if (hasSchema && k !== 'type' && !applicable.has(k)) continue;
    if (isEmptyScheduleValue(v)) continue;
    action[k] = v;
  }
  if (type) action.type = type;
  const auto = { name, scope };
  if (scope === 'project' && project) auto.project = project;
  auto.trigger = buildScheduleTrigger();
  auto.action = action;
  for (const [k, v] of Object.entries(state.scheduleExtras.top)) {
    if (!(k in auto)) auto[k] = v;
  }
  return auto;
}

function scheduleUnknownFields() {
  const out = [];
  for (const k of Object.keys(state.scheduleExtras.top)) {
    if (k === 'enabled') continue; // известное поле конфига, но вне формы
    out.push(k);
  }
  for (const k of Object.keys(state.scheduleExtras.action)) out.push('action.' + k);
  return out;
}

function validateScheduleDraft(auto) {
  const errors = [];
  const add = (field, message) => errors.push({ field, message });
  if (!auto.name) add('name', 'Укажи имя автоматики');
  if (auto.scope === 'project' && !auto.project) add('project', 'Выбери проект для project-автоматики');
  const trigger = auto.trigger || {};
  if (trigger.type === 'time') {
    if (!/^\d{2}:\d{2}$/.test(trigger.at || '')) add('at', 'Укажи время в формате HH:MM');
    if (!state.scheduleRawTrigger && $('#sch-days-mode').value === 'custom' && !scheduleDaysFromForm().length) {
      add('days', 'Выбери хотя бы один день');
    }
  } else if (!state.scheduleRawTrigger) {
    add('at', 'Триггер должен быть time');
  }
  const action = auto.action || {};
  const type = action.type;
  if (!type) {
    add('action', 'Выбери действие');
    return errors;
  }
  for (const field of scheduleFieldsFor(type)) {
    const v = action[field.name];
    const required = scheduleFieldRequired(field, type);
    if (required && isEmptyScheduleValue(v)) {
      add(field.name, `${scheduleFieldLabel(field)}: обязательное поле`);
      continue;
    }
    if (isEmptyScheduleValue(v)) continue;
    if (field.type === 'integer') {
      if (!Number.isInteger(v) || v < 0) add(field.name, `${scheduleFieldLabel(field)}: нужно целое число ≥ 0`);
    } else if (field.type === 'boolean') {
      if (typeof v !== 'boolean') add(field.name, `${scheduleFieldLabel(field)}: да или нет`);
    } else if (field.type === 'array') {
      if (!Array.isArray(v)) add(field.name, `${scheduleFieldLabel(field)}: нужен список`);
      else if (field.item_enum && v.some((x) => !field.item_enum.includes(x))) {
        add(field.name, `${scheduleFieldLabel(field)}: недопустимое значение`);
      }
    } else if (field.enum && field.enum.length && !field.enum.includes(v)) {
      add(field.name, `${scheduleFieldLabel(field)}: недопустимое значение`);
    } else if (field.type === 'string' && typeof v !== 'string') {
      add(field.name, `${scheduleFieldLabel(field)}: нужно строку`);
    }
  }
  return errors;
}

function scheduleInvalidControl(field) {
  if (field === 'name') return $('#sch-name');
  if (field === 'project') return $('#sch-project');
  if (field === 'at') return $('#sch-at');
  if (field === 'days') return $('#sch-days-mode');
  if (field === 'action') return scheduleActionControl('type');
  const meta = scheduleFieldMeta(field);
  if (meta && meta.type === 'array') return scheduleActionFieldWrap(field);
  return scheduleActionControl(field);
}

function renderScheduleValidation(errors, warnings = []) {
  const box = $('#schedule-validation');
  if (!box) return;
  box.replaceChildren();
  for (const node of document.querySelectorAll('#schedule-form .invalid')) node.classList.remove('invalid');
  if (state.scheduleValidate) {
    if (errors.length) {
      box.className = 'schedule-validation bad';
      box.appendChild(el('div', '', `Проверьте поля (${errors.length}):`));
      const ul = document.createElement('ul');
      for (const err of errors) {
        ul.appendChild(el('li', '', err.message));
        const ctrl = scheduleInvalidControl(err.field);
        if (ctrl) ctrl.classList.add('invalid');
      }
      box.appendChild(ul);
    } else if (warnings.length) {
      box.className = 'schedule-validation warn';
      box.textContent = 'Форма валидна, но есть предупреждения:';
    } else {
      box.className = 'schedule-validation ok';
      box.textContent = 'Готово к сохранению';
    }
  } else {
    box.className = 'schedule-validation';
  }
  if (warnings.length) {
    const warn = el('div', 'schedule-warnings', 'Неизвестные поля JSON: ' + warnings.join(', ') +
      ' — сохраняются в редакторе, но текущая серверная схема их отклоняет.');
    box.appendChild(warn);
  }
}

function updateScheduleValidation() {
  const auto = buildScheduleAutomation();
  state.scheduleErrors = validateScheduleDraft(auto);
  renderScheduleValidation(state.scheduleErrors, scheduleUnknownFields());
}

function setScheduleJSONStatus(text, cls) {
  const node = $('#schedule-json-status');
  if (!node) return;
  node.textContent = text || '';
  node.className = 'schedule-json-status tiny' + (cls ? ' ' + cls : '');
  const box = $('#schedule-json');
  if (box) box.classList.toggle('invalid', cls === 'bad');
}

function writeScheduleJSON() {
  const box = $('#schedule-json');
  if (!box || document.activeElement === box) return;
  const text = JSON.stringify(buildScheduleAutomation(), null, 2);
  if (box.value !== text) box.value = text;
  state.scheduleJSONValid = true;
  state.scheduleJSONDirty = false;
  setScheduleJSONStatus('синхронизировано с формой', '');
}

function updateSchedulePresetState() {
  const active = state.schedulePreset;
  for (const btn of document.querySelectorAll('#schedule-presets [data-preset]')) {
    btn.setAttribute('aria-pressed', active && btn.dataset.preset === active ? 'true' : 'false');
  }
  const note = $('#schedule-preset-note');
  const preset = SCHEDULE_PRESETS.find((p) => p.id === active);
  if (note) note.textContent = preset ? `${preset.label}: ${preset.hint}` : '';
}

function schedulePresetMatches(preset) {
  for (const [k, v] of Object.entries(preset.action)) {
    if (JSON.stringify(state.scheduleAction[k]) !== JSON.stringify(v)) return false;
  }
  return true;
}

function refreshActivePreset() {
  const found = SCHEDULE_PRESETS.find((p) => schedulePresetMatches(p));
  state.schedulePreset = found ? found.id : '';
}

function renderSchedulePresets() {
  const box = $('#schedule-presets');
  if (!box) return;
  box.replaceChildren();
  for (const preset of SCHEDULE_PRESETS) {
    const btn = el('button', 'preset', preset.label);
    btn.type = 'button';
    btn.dataset.preset = preset.id;
    btn.title = preset.hint;
    btn.setAttribute('aria-pressed', 'false');
    btn.addEventListener('click', () => applySchedulePreset(preset));
    box.appendChild(btn);
  }
  updateSchedulePresetState();
}

function applySchedulePreset(preset) {
  const keep = {};
  if (!isEmptyScheduleValue(state.scheduleAction.session)) keep.session = state.scheduleAction.session;
  if (!isEmptyScheduleValue(state.scheduleAction.prompt)) keep.prompt = state.scheduleAction.prompt;
  state.scheduleAction = Object.assign({}, keep, preset.action);
  state.scheduleExtras = { top: {}, action: {} };
  state.scheduleRawTrigger = null;
  const nameBox = $('#sch-name');
  const currentName = nameBox.value.trim();
  if (!currentName || currentName === state.scheduleSuggestedName) {
    nameBox.value = preset.suggestName || '';
    state.scheduleSuggestedName = nameBox.value;
  }
  if (isEmptyScheduleValue(state.scheduleAction.session)) {
    const ctx = $('#sch-project').value.trim() || selectedSessionName() || '';
    if (ctx) state.scheduleAction.session = ctx;
  }
  if ((state.scheduleAction.type === 'spawn' || state.scheduleAction.type === 'headless') &&
      isEmptyScheduleValue(state.scheduleAction.workdir)) {
    const wd = sessionPath(state.scheduleAction.session);
    if (wd) state.scheduleAction.workdir = wd;
  }
  state.schedulePreset = preset.id;
  renderScheduleActionFields();
  syncScheduleFormVisibility();
  state.scheduleValidate = true;
  updateScheduleValidation();
  writeScheduleJSON();
  updateSchedulePresetState();
  const prompt = scheduleActionControl('prompt');
  if (prompt) {
    prompt.placeholder = preset.promptHint || 'Что должен сделать агент';
    prompt.focus();
  }
}

function buildScheduleField(field, type) {
  // array с item_enum содержит вложенные label — внешний элемент div,
  // чтобы не было невалидной вложенности label в label.
  const wrap = el(field.type === 'array' ? 'div' : 'label', 'schedule-field');
  wrap.dataset.field = field.name;
  if (field.name === 'prompt' || field.type === 'array') wrap.classList.add('schedule-wide');
  const required = scheduleFieldRequired(field, type);
  const caption = el('span', 'schedule-field-label', scheduleFieldLabel(field) + (required ? ' *' : ''));
  caption.title = field.description || '';
  wrap.appendChild(caption);

  const value = state.scheduleAction[field.name];
  let control;

  if (field.name === 'type') {
    control = document.createElement('select');
    control.id = 'sch-action-type';
    for (const v of field.enum || []) {
      const opt = el('option', '', `${v} — ${SCHEDULE_ACTION_HINTS[v] || ''}`.trim());
      opt.value = v;
      control.appendChild(opt);
    }
    control.value = value || 'spawn';
  } else if (field.name === 'session') {
    control = document.createElement('input');
    control.type = 'text';
    control.id = 'sch-session';
    control.setAttribute('list', 'sch-session-names');
    control.placeholder = 'имя сессии';
    control.value = value || '';
    control.dataset.prev = value || '';
  } else if (field.name === 'prompt') {
    control = document.createElement('textarea');
    control.id = 'sch-prompt';
    control.rows = 4;
    control.placeholder = 'Что должен сделать агент';
    control.value = value || '';
    control.required = required;
  } else if (field.name === 'backend') {
    control = document.createElement('select');
    control.id = 'sch-backend';
    appendBackendOptions(control);
    control.value = value || '';
  } else if (field.enum && field.enum.length) {
    control = document.createElement('select');
    const def = el('option', '', field.default !== undefined ? `по умолчанию: ${scheduleDefaultLabel(field)}` : '—');
    def.value = '';
    control.appendChild(def);
    for (const v of field.enum) {
      const opt = el('option', '', v);
      opt.value = v;
      control.appendChild(opt);
    }
    control.value = value || '';
  } else if (field.type === 'array' && field.item_enum && field.item_enum.length) {
    control = el('span', 'schedule-array');
    for (const item of field.item_enum) {
      const lab = el('label', 'schedule-array-item');
      const cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.value = item;
      cb.checked = Array.isArray(value) && value.includes(item);
      lab.appendChild(cb);
      lab.appendChild(document.createTextNode(' ' + item));
      control.appendChild(lab);
    }
  } else if (field.type === 'array') {
    control = document.createElement('input');
    control.type = 'text';
    control.placeholder = 'через запятую';
    control.value = Array.isArray(value) ? value.join(', ') : '';
  } else if (field.type === 'boolean') {
    control = document.createElement('select');
    const def = el('option', '', field.default !== undefined ? `по умолчанию: ${scheduleDefaultLabel(field)}` : '—');
    def.value = '';
    control.appendChild(def);
    const yes = el('option', '', 'да');
    yes.value = 'true';
    control.appendChild(yes);
    const no = el('option', '', 'нет');
    no.value = 'false';
    control.appendChild(no);
    control.value = typeof value === 'boolean' ? String(value) : '';
  } else if (field.type === 'integer') {
    control = document.createElement('input');
    control.type = 'number';
    control.min = '0';
    control.step = '1';
    if (field.default !== undefined) control.placeholder = String(field.default);
    control.value = value !== undefined ? String(value) : '';
  } else {
    control = document.createElement('input');
    control.type = 'text';
    if (field.default !== undefined) control.placeholder = String(field.default);
    control.value = value || '';
  }

  if (!control.id) control.id = 'sch-field-' + field.name;
  if (required) control.setAttribute('aria-required', 'true');
  wrap.appendChild(control);
  if (required) {
    const hint = field.name === 'max_tokens'
      ? 'обязателен для instance; 0 — без лимита'
      : 'обязательно';
    wrap.appendChild(el('span', 'schedule-field-hint', hint));
  }
  return wrap;
}

function renderScheduleActionFields() {
  const box = $('#schedule-schema-fields');
  if (!box) return;
  box.replaceChildren();
  if (!state.automationSchema) {
    box.appendChild(el('div', 'settings-hint', 'Схема действий недоступна — используйте JSON.'));
    return;
  }
  const type = String(state.scheduleAction.type || 'spawn');
  if (!state.scheduleAction.type) state.scheduleAction.type = type;
  for (const field of scheduleFieldsFor(type)) box.appendChild(buildScheduleField(field, type));
  const note = $('#schedule-schema-note');
  if (note) {
    const count = scheduleFieldsFor(type).length;
    note.textContent = `схема v${state.automationSchema.schema_version} · ${count} ${plural(count, 'поле', 'поля', 'полей')}`;
  }
  if ((type === 'spawn' || type === 'headless') && isEmptyScheduleValue(state.scheduleAction.workdir)) {
    const wd = scheduleActionControl('workdir');
    const path = sessionPath(state.scheduleAction.session);
    if (wd && path) {
      wd.value = path;
      state.scheduleAction.workdir = path;
    }
  }
}

function changeScheduleActionType(next) {
  const keep = {};
  for (const field of scheduleFieldsFor(next)) {
    if (field.name === 'type') continue;
    if (state.scheduleAction[field.name] !== undefined) keep[field.name] = state.scheduleAction[field.name];
  }
  state.scheduleAction = Object.assign({ type: next }, keep);
  state.schedulePreset = '';
  if ((next === 'spawn' || next === 'headless') && isEmptyScheduleValue(state.scheduleAction.workdir)) {
    const path = sessionPath(state.scheduleAction.session);
    if (path) state.scheduleAction.workdir = path;
  }
  renderScheduleActionFields();
  refreshActivePreset();
  onScheduleDraftChanged();
}

function maybeFillWorkdir(session, prevSession) {
  const wd = scheduleActionControl('workdir');
  if (!wd) return;
  const prevPath = prevSession ? sessionPath(prevSession) : '';
  if (!wd.value || wd.value === prevPath) {
    const path = sessionPath(session);
    if (path) {
      wd.value = path;
      setScheduleActionField('workdir', path);
    }
  }
}

function onScheduleFieldInput(evt) {
  const target = evt.target;
  const wrap = target.closest('[data-field]');
  if (!wrap) return;
  const field = scheduleFieldMeta(wrap.dataset.field);
  if (!field) return;
  const isChoice = target.tagName === 'SELECT' || target.type === 'checkbox';
  if (isChoice && evt.type !== 'change') return;
  if (!isChoice && evt.type !== 'input') return;

  if (field.type === 'array' && target.type === 'checkbox') {
    const boxes = [...wrap.querySelectorAll('input[type="checkbox"]')];
    if (target.checked && target.value === 'all') {
      for (const box of boxes) box.checked = box === target;
    } else if (target.checked) {
      const all = boxes.find((box) => box.value === 'all');
      if (all) all.checked = false;
    }
    const values = boxes.filter((box) => box.checked).map((box) => box.value);
    setScheduleActionField(field.name, values);
  } else if (field.name === 'type') {
    if (target.value && target.value !== state.scheduleAction.type) {
      changeScheduleActionType(target.value);
      return;
    }
  } else if (field.name === 'session') {
    const prev = target.dataset.prev || '';
    setScheduleActionField('session', target.value);
    maybeFillWorkdir(target.value, prev);
    target.dataset.prev = target.value;
  } else if (field.type === 'array') {
    const values = target.value.split(',').map((x) => x.trim()).filter(Boolean);
    setScheduleActionField(field.name, values);
  } else if (field.type === 'boolean') {
    setScheduleActionField(field.name, target.value === '' ? '' : target.value === 'true');
  } else if (field.type === 'integer') {
    if (target.value === '') {
      setScheduleActionField(field.name, '');
    } else {
      const n = Number(target.value);
      if (Number.isFinite(n)) setScheduleActionField(field.name, n);
    }
  } else {
    setScheduleActionField(field.name, target.value);
  }
  refreshActivePreset();
  onScheduleDraftChanged();
}

function onScheduleProjectChange() {
  const project = $('#sch-project').value.trim();
  const prev = $('#sch-project').dataset.prev || '';
  const session = scheduleActionControl('session');
  if (session && (!session.value.trim() || session.value.trim() === prev)) {
    session.value = project;
    setScheduleActionField('session', project);
    maybeFillWorkdir(project, prev);
    session.dataset.prev = project;
  }
  $('#sch-project').dataset.prev = project;
  onScheduleDraftChanged();
}

function resetScheduleTrigger() {
  state.scheduleRawTrigger = null;
  if (!$('#sch-at').value) $('#sch-at').value = '09:00';
  syncScheduleFormVisibility();
  onScheduleDraftChanged();
}

function onScheduleDraftChanged() {
  if (!state.automationSchema) return;
  writeScheduleJSON();
  refreshActivePreset();
  updateSchedulePresetState();
  if (state.scheduleValidate) updateScheduleValidation();
  else renderScheduleValidation([], scheduleUnknownFields());
}

async function applyScheduleJSON(raw, opts = {}) {
  const text = String(raw || '').trim();
  if (!text) {
    state.scheduleJSONValid = false;
    setScheduleJSONStatus('JSON пуст', 'bad');
    return false;
  }
  if (!state.automationSchema) {
    try {
      await loadAutomationSchema();
    } catch (err) {
      setScheduleJSONStatus('схема недоступна: ' + err.message, 'bad');
      return false;
    }
  }
  let data;
  try {
    data = JSON.parse(text);
  } catch (err) {
    state.scheduleJSONValid = false;
    setScheduleJSONStatus('JSON: ' + err.message, 'bad');
    return false;
  }
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    state.scheduleJSONValid = false;
    setScheduleJSONStatus('JSON: ожидается один объект автоматики', 'bad');
    return false;
  }
  $('#sch-name').value = typeof data.name === 'string' ? data.name : '';
  let scope = typeof data.scope === 'string' ? data.scope.toLowerCase() : '';
  if (scope !== 'project' && scope !== 'personal') {
    scope = data.action && data.action.session ? 'project' : 'personal';
  }
  $('#sch-scope').value = scope;
  const project = typeof data.project === 'string' ? data.project : '';
  $('#sch-project').value = project;
  $('#sch-project').dataset.prev = project;

  const trigger = data.trigger && typeof data.trigger === 'object' && !Array.isArray(data.trigger)
    ? data.trigger : {};
  if (String(trigger.type || 'time') === 'time') {
    state.scheduleRawTrigger = null;
    $('#sch-at').value = typeof trigger.at === 'string' ? trigger.at : '';
    applyScheduleDays(trigger.days);
  } else {
    state.scheduleRawTrigger = JSON.parse(JSON.stringify(trigger));
  }

  const schemaNames = new Set((state.automationSchema.fields || []).map((f) => f.name));
  const action = data.action && typeof data.action === 'object' && !Array.isArray(data.action)
    ? data.action : {};
  const known = {};
  const actionExtras = {};
  for (const [k, v] of Object.entries(action)) {
    if (schemaNames.has(k)) known[k] = v;
    else actionExtras[k] = v;
  }
  const topKnown = new Set(['name', 'enabled', 'scope', 'project', 'trigger', 'action']);
  const topExtras = {};
  for (const [k, v] of Object.entries(data)) {
    if (!topKnown.has(k)) topExtras[k] = v;
  }
  state.scheduleAction = known;
  state.scheduleExtras = { top: topExtras, action: actionExtras };
  state.schedulePreset = '';
  renderScheduleActionFields();
  syncScheduleFormVisibility();
  refreshActivePreset();
  updateSchedulePresetState();
  state.scheduleJSONValid = true;
  state.scheduleJSONDirty = false;
  setScheduleJSONStatus('JSON применён к форме', 'ok');
  if (state.scheduleValidate) updateScheduleValidation();
  else renderScheduleValidation([], scheduleUnknownFields());
  return true;
}

function onScheduleJSONInput() {
  state.scheduleJSONDirty = true;
  if (state.scheduleJSONTimer) clearTimeout(state.scheduleJSONTimer);
  state.scheduleJSONTimer = setTimeout(() => {
    state.scheduleJSONTimer = null;
    applyScheduleJSON($('#schedule-json').value, { announce: true, live: true });
  }, 350);
}

function populateScheduleForm() {
  const ctx = state.scheduleSession || selectedSessionName() || (state.sessions[0] && state.sessions[0].session) || '';
  fillSessionDatalist();
  $('#sch-name').value = '';
  $('#sch-at').value = '09:00';
  $('#sch-scope').value = ctx ? 'project' : 'personal';
  $('#sch-project').value = ctx;
  $('#sch-project').dataset.prev = ctx;
  $('#sch-days-mode').value = 'daily';
  for (const d of SCHEDULE_DAYS) $('#sch-day-' + d).checked = false;
  state.scheduleAction = { type: 'spawn', session: ctx };
  const path = sessionPath(ctx);
  if (path) state.scheduleAction.workdir = path;
  state.scheduleExtras = { top: {}, action: {} };
  state.scheduleRawTrigger = null;
  state.schedulePreset = '';
  state.scheduleSuggestedName = '';
  state.scheduleValidate = false;
  state.scheduleErrors = [];
  state.scheduleJSONValid = true;
  state.scheduleJSONDirty = false;
  $('#schedule-json').value = '';
  setScheduleJSONStatus('', '');
  renderSchedulePresets();
  renderScheduleActionFields();
  syncScheduleFormVisibility();
  renderScheduleValidation([]);
  writeScheduleJSON();
}

async function submitScheduleForm(evt) {
  evt.preventDefault();
  state.scheduleValidate = true;
  if (state.scheduleJSONTimer) {
    clearTimeout(state.scheduleJSONTimer);
    state.scheduleJSONTimer = null;
    await applyScheduleJSON($('#schedule-json').value, { announce: true });
  }
  if (state.scheduleJSONDirty && !state.scheduleJSONValid) {
    $('#schedule-status').textContent = 'JSON в редакторе невалиден — исправьте его или сохраните через «Добавить JSON».';
    $('#schedule-status').className = 'bad';
    return;
  }
  const auto = buildScheduleAutomation();
  const errors = validateScheduleDraft(auto);
  state.scheduleErrors = errors;
  renderScheduleValidation(errors, scheduleUnknownFields());
  if (errors.length) {
    const first = scheduleInvalidControl(errors[0].field);
    if (first && first.focus) first.focus();
    return;
  }
  const ok = await scheduleAction('add ' + JSON.stringify(auto));
  if (ok) {
    $('#sch-name').value = '';
    state.scheduleSuggestedName = '';
    const prompt = scheduleActionControl('prompt');
    if (prompt) prompt.value = '';
    delete state.scheduleAction.prompt;
    state.schedulePreset = '';
    state.scheduleValidate = false;
    updateSchedulePresetState();
    renderScheduleValidation([]);
    writeScheduleJSON();
  }
}

async function addScheduleJSON() {
  const box = $('#schedule-json');
  const raw = box.value.trim();
  if (!raw) {
    setScheduleJSONStatus('JSON пуст', 'bad');
    return;
  }
  try {
    const data = JSON.parse(raw);
    if (!data || typeof data !== 'object' || Array.isArray(data)) {
      throw new Error('ожидается один объект автоматики');
    }
  } catch (err) {
    setScheduleJSONStatus('JSON: ' + err.message, 'bad');
    return;
  }
  const ok = await scheduleAction('add ' + raw);
  if (ok) {
    setScheduleJSONStatus('JSON сохранён', 'ok');
    box.value = '';
  } else {
    setScheduleJSONStatus('JSON не сохранён — см. ошибку выше', 'bad');
  }
}

async function openSchedule(session) {
  state.scheduleSession = session || null;
  $('#schedule').hidden = false;
  $('#schedule-status').textContent = '';
  $('#schedule-status').className = '';
  renderScheduleContext();
  if (!state.sessions.length) {
    try { await loadSessions(); } catch (err) { /* список подтянется позже */ }
  }
  try {
    await loadAutomationSchema();
  } catch (err) {
    $('#schedule-status').textContent = 'Схема действий недоступна: ' + err.message;
    $('#schedule-status').className = 'bad';
  }
  populateScheduleForm();
  await loadSchedule();
  $('#sch-name').focus();
}

// Панель расписаний открывается из настроек — при закрытии возвращаемся туда.
function closeSchedule() {
  if (state.scheduleJSONTimer) {
    clearTimeout(state.scheduleJSONTimer);
    state.scheduleJSONTimer = null;
  }
  $('#schedule').hidden = true;
  $('#settings').hidden = false;
}

// --- attachments / file view (U5) ---
const TEXT_PREVIEW_LIMIT = 1 << 20;

function fmtBytes(n) {
  if (!Number.isFinite(n) || n < 0) return '—';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

function downloadBlob(blob, name) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name || 'file';
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

async function loadAttachments() {
  const box = $('#attachments');
  const sid = state.selected;
  if (!sid) {
    state.attachments = [];
    renderAttachments();
    return;
  }
  try {
    const data = await api(`/api/sessions/${encodeURIComponent(sid)}/attachments`);
    if (state.selected !== sid) return; // сессия сменилась — ответ чужой
    state.attachments = data.attachments || [];
    renderAttachments();
  } catch (_) {
    if (state.selected !== sid) return;
    state.attachments = [];
    box.hidden = true;
    const section = $('#attachments-section');
    if (section) section.hidden = true;
  }
}

function renderAttachments() {
  const box = $('#attachments');
  const list = state.attachments || [];
  $('#attachments-title').textContent = `Вложения (${list.length})`;
  box.hidden = list.length === 0;
  const section = $('#attachments-section');
  if (section) section.hidden = list.length === 0;
  const container = $('#attachments-list');
  container.replaceChildren();
  for (const a of list) container.appendChild(attachmentRow(a));
}

// --- Вложения в таймлайне ---

// Кэш objectURL превью: таймлайн перерисовывается часто, а /file требует
// токен в заголовке — <img src> напрямую не авторизуется. Грубая ёмкость,
// старые URL revoked.
const attachThumbCache = new Map();

async function hydrateAttachThumb(img, path) {
  if (attachThumbCache.has(path)) {
    img.src = attachThumbCache.get(path);
    return;
  }
  try {
    const blob = await fetchAttachment({ path });
    const url = URL.createObjectURL(blob);
    if (attachThumbCache.size > 60) {
      const oldest = attachThumbCache.keys().next().value;
      URL.revokeObjectURL(attachThumbCache.get(oldest));
      attachThumbCache.delete(oldest);
    }
    attachThumbCache.set(path, url);
    img.src = url;
  } catch (_) {
    img.remove(); // не скачалось — остаётся строка с именем и кнопкой
  }
}

function attachmentEventBody(ev) {
  const m = ev.meta || {};
  const fake = {
    path: m.path, name: m.name || m.path || '?',
    size: m.size || 0, kind: m.kind, mod_time: null,
  };
  const wrap = el('div', 'attachment-row tl-attachment');
  if (m.kind === 'image' && m.path) {
    const img = el('img', 'attach-thumb');
    img.alt = fake.name;
    img.loading = 'lazy';
    img.addEventListener('click', () => openFileView(fake));
    wrap.appendChild(img);
    hydrateAttachThumb(img, m.path);
  }
  const icon = m.source === 'agent' ? '📤' : (m.kind === 'image' ? '📷' : '📎');
  const name = el('span', 'attachment-name', `${icon} ${fake.name}`);
  name.title = m.path || '';
  wrap.appendChild(name);
  if (fake.size) wrap.appendChild(el('span', 'attachment-meta', fmtBytes(fake.size)));
  if (m.source) wrap.appendChild(el('span', 'attachment-meta', m.source));
  const actions = el('div', 'attachment-actions');
  const btn = el('button', '', '⬇');
  btn.type = 'button';
  btn.title = 'Скачать';
  btn.addEventListener('click', () => downloadAttachment(fake));
  actions.appendChild(btn);
  wrap.appendChild(actions);
  return wrap;
}

function attachmentRow(a) {
  const row = el('div', 'attachment-row');
  const name = el('span', 'attachment-name', a.name);
  name.title = a.path;
  row.appendChild(name);
  row.appendChild(el('span', 'attachment-meta', `${fmtBytes(a.size)} · ${fmtAge(a.mod_time)}`));

  const actions = el('div', 'attachment-actions');
  const mk = (label, title, fn) => {
    const b = el('button', '', label);
    b.type = 'button';
    b.title = title;
    b.addEventListener('click', fn);
    actions.appendChild(b);
  };
  mk('👁', 'Открыть', () => openFileView(a));
  mk('⬇', 'Скачать', () => downloadAttachment(a));
  mk('➤ TG', 'Отправить в Telegram', () => runAction(a.kind === 'image' ? 'photo' : 'file', a.path));
  row.appendChild(actions);
  return row;
}

async function fetchAttachment(a) {
  const res = await fetch(
    `/api/sessions/${encodeURIComponent(state.selected)}/file?path=${encodeURIComponent(a.path)}`,
    { headers: { 'X-Godpack-Token': TOKEN } },
  );
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const data = await res.json();
      msg = (data.error && data.error.message) || msg;
    } catch (_) { /* не JSON */ }
    throw new Error(msg);
  }
  return res.blob();
}

async function downloadAttachment(a) {
  try {
    const cached = state.filePreview && state.filePreview.path === a.path;
    const blob = cached ? state.filePreview.blob : await fetchAttachment(a);
    downloadBlob(blob, a.name);
  } catch (err) {
    toast(`Скачать: ${err.message}`, true);
  }
}

async function downloadFileView() {
  const a = state.fileViewAttachment;
  if (!a) return;
  try {
    const cached = state.filePreview && state.filePreview.path === a.path;
    const blob = cached ? state.filePreview.blob : await fetchAttachment(a);
    downloadBlob(blob, a.name);
  } catch (err) {
    toast(`Скачать: ${err.message}`, true);
  }
}

function clearFilePreview() {
  if (state.filePreview && state.filePreview.url) URL.revokeObjectURL(state.filePreview.url);
  state.filePreview = null;
}

function isMarkdownName(name) {
  return /\.(md|markdown)$/i.test(String(name || ''));
}

async function openFileView(a) {
  const modal = $('#file-view');
  modal.hidden = false;
  state.fileViewAttachment = a;
  state.fileViewMarkdown = false;
  $('#file-view-title').textContent = a.name;
  $('#file-view-status').textContent = 'загружаю…';

  const img = $('#file-view-img');
  const video = $('#file-view-video');
  const audio = $('#file-view-audio');
  const pre = $('#file-view-text');
  const mdBox = $('#file-view-markdown');
  const mdToggle = $('#file-view-md-toggle');
  img.hidden = true;
  video.hidden = true;
  audio.hidden = true;
  pre.hidden = true;
  mdBox.hidden = true;
  mdBox.replaceChildren();
  delete mdBox.dataset.mdSource;
  mdToggle.hidden = true;
  img.removeAttribute('src');
  video.pause();
  video.removeAttribute('src');
  video.load();
  audio.pause();
  audio.removeAttribute('src');
  audio.load();
  pre.textContent = '';
  clearFilePreview();

  try {
    const blob = await fetchAttachment(a);
    state.filePreview = { path: a.path, name: a.name, blob, url: '' };
    if (a.kind === 'text') {
      if (blob.size > TEXT_PREVIEW_LIMIT) {
        $('#file-view-status').textContent = `Файл большой (${fmtBytes(blob.size)}) — скачайте целиком.`;
        return;
      }
      const text = await blob.text();
      pre.textContent = text;
      if (isMarkdownName(a.name)) {
        renderMarkdown(text, mdBox);
        state.fileViewMarkdown = true;
        mdBox.hidden = false;
        mdToggle.hidden = false;
        mdToggle.textContent = 'Текст';
        $('#file-view-status').textContent = `${fmtBytes(blob.size)} · markdown`;
      } else {
        pre.hidden = false;
        $('#file-view-status').textContent = `${fmtBytes(blob.size)} · text`;
      }
      return;
    }
    if (a.kind === 'image' || a.kind === 'audio' || a.kind === 'video') {
      const url = URL.createObjectURL(blob);
      state.filePreview.url = url;
      if (a.kind === 'image') {
        img.src = url;
        img.hidden = false;
      } else if (a.kind === 'audio') {
        audio.src = url;
        audio.hidden = false;
      } else {
        video.src = url;
        video.hidden = false;
      }
      $('#file-view-status').textContent = `${fmtBytes(blob.size)} · ${a.kind}`;
      return;
    }
    $('#file-view-status').textContent = `Предпросмотр недоступен (${fmtBytes(blob.size)}) — скачайте файл.`;
  } catch (err) {
    $('#file-view-status').textContent = err.message;
  }
}

function toggleFileViewMarkdown() {
  const a = state.fileViewAttachment;
  if (!a || !isMarkdownName(a.name)) return;
  const mdBox = $('#file-view-markdown');
  const pre = $('#file-view-text');
  const btn = $('#file-view-md-toggle');
  const showMd = !state.fileViewMarkdown;
  state.fileViewMarkdown = showMd;
  if (showMd && !mdBox.childElementCount) {
    renderMarkdown(pre.textContent || '', mdBox);
  }
  mdBox.hidden = !showMd;
  pre.hidden = showMd;
  btn.textContent = showMd ? 'Текст' : 'Markdown';
}

function closeFileView() {
  const modal = $('#file-view');
  if (!modal || modal.hidden) return;
  modal.hidden = true;
  const img = $('#file-view-img');
  const video = $('#file-view-video');
  const audio = $('#file-view-audio');
  const pre = $('#file-view-text');
  const mdBox = $('#file-view-markdown');
  if (audio) {
    audio.pause();
    audio.removeAttribute('src');
    audio.load();
  }
  if (video) {
    video.pause();
    video.removeAttribute('src');
    video.load();
  }
  if (img) img.removeAttribute('src');
  if (pre) pre.textContent = '';
  if (mdBox) {
    mdBox.replaceChildren();
    mdBox.hidden = true;
    delete mdBox.dataset.mdSource;
  }
  const btn = $('#file-view-md-toggle');
  if (btn) btn.hidden = true;
  state.fileViewMarkdown = false;
  clearFilePreview();
  state.fileViewAttachment = null;
}

// --- страница «Пины» (Ф3) ---

function loadPinsPage() {
  syncPinsWide();
  loadPinsCatalog();
  loadPinsWires();
}

async function loadPinsCatalog() {
  try {
    const data = await api('/api/pins');
    state.pins.catalog = Array.isArray(data.pins) ? data.pins : [];
    renderPinsCatalog();
    renderPinsStreamSelect();
    // Форма провода могла открыться до каталога — добираем options.
    for (const [sel, pins] of [[$('#wire-from'), wireInPins()], [$('#wire-to'), wireOutPins()]]) {
      if (sel && sel.options.length === 0) fillWireSelect(sel, pins, sel.value);
    }
    updateWireTargets();
  } catch (err) {
    toast(`Пины: ${err.message}`, true);
  }
}

function renderPinsCatalog() {
  const tbody = $('#pins-catalog');
  if (!tbody) return;
  tbody.replaceChildren();
  const list = state.pins.catalog;
  const ins = list.filter((d) => d.kind === 'in').length;
  if ($('#pins-count')) $('#pins-count').textContent = String(list.length);
  if ($('#pins-count-sub')) $('#pins-count-sub').textContent = `${ins} in · ${list.length - ins} out`;
  if ($('#pins-scope')) $('#pins-scope').textContent = 'in.* / out.*';
  for (const d of list) {
    const tr = el('tr');
    tr.appendChild(el('td', 'mono', d.id));
    tr.appendChild(el('td', 'work-sub', `${d.kind}/${d.mode}`));
    tr.appendChild(el('td', '', d.title || ''));
    tr.appendChild(el('td', 'work-sub', (d.providers || []).join(', ') || '—'));
    tbody.appendChild(tr);
  }
}

function renderPinsStreamSelect() {
  const sel = $('#pins-stream-pin');
  if (!sel) return;
  const ins = state.pins.catalog.filter((d) => d.kind === 'in');
  const cur = state.pins.streamPin || (ins[0] && ins[0].id) || '';
  sel.replaceChildren();
  for (const d of ins) {
    const opt = el('option', '', d.id);
    opt.value = d.id;
    if (d.id === cur) opt.selected = true;
    sel.appendChild(opt);
  }
  if (cur) startPinsStream(cur);
  sel.onchange = () => startPinsStream(sel.value);
}

function stopPinsStream() {
  if (!state.pins.streamOff) return;
  state.pins.streamOff();
  state.pins.streamOff = null;
  state.pins.streamPin = '';
}

function startPinsStream(pin) {
  if (!pin) return;
  if (state.pins.streamOff) {
    state.pins.streamOff();
    state.pins.streamOff = null;
  }
  state.pins.streamPin = pin;
  state.pins.streamEvents = 0;
  const box = $('#pins-stream');
  if (box) box.replaceChildren();
  if ($('#pins-stream-count')) $('#pins-stream-count').textContent = '0';
  if ($('#pins-stream-state')) $('#pins-stream-state').textContent = pin;
  state.pins.streamOff = addonPinStream(pin, (data, meta) => {
    state.pins.streamEvents++;
    if ($('#pins-stream-count')) $('#pins-stream-count').textContent = String(state.pins.streamEvents);
    if (meta.type === 'ready') return;
    prependPinEvent(meta.type, data);
  });
}

function prependPinEvent(type, ev) {
  const box = $('#pins-stream');
  if (!box) return;
  const row = el('div', 'recent-row');
  const head = el('div', 'recent-head');
  head.appendChild(el('span', 'name', type));
  if (ev && ev.session) head.appendChild(el('span', 'muted', `· ${ev.session}`));
  head.appendChild(el('span', 'time', (ev && ev.ts) ? fmtTime(ev.ts) : ''));
  row.appendChild(head);
  let body = '';
  try { body = JSON.stringify((ev && ev.payload) || {}, null, 0); } catch (_) { body = ''; }
  if (body.length > 220) body = body.slice(0, 220) + '…';
  row.appendChild(el('div', 'recent-text mono', body || '—'));
  box.prepend(row);
  while (box.childElementCount > 50) box.removeChild(box.lastChild);
}

async function loadPinsWires() {
  try {
    const data = await api('/api/pins/wires');
    state.pins.wires = Array.isArray(data.wires) ? data.wires : [];
    renderPinsWires();
  } catch (err) {
    toast(`Провода: ${err.message}`, true);
  }
}

function renderPinsWires() {
  const box = $('#wires-list');
  if (!box) return;
  box.replaceChildren();
  const wires = state.pins.wires;
  const on = wires.filter((w) => w.enabled).length;
  if ($('#wires-count')) $('#wires-count').textContent = String(wires.length);
  if ($('#wires-count-sub')) $('#wires-count-sub').textContent = `включённых — ${on}`;
  if ($('#wires-badge')) $('#wires-badge').textContent = `${on}/${wires.length}`;
  if (!wires.length) {
    box.appendChild(el('div', 'work-sub', 'Проводов нет — добавьте первый.'));
    return;
  }
  for (const w of wires) {
    const row = el('div', 'attn-row wire-item' + (w.enabled ? ' attn-unread' : ''));
    const body = el('div', 'attn-body');
    const title = el('div', 'attn-title');
    title.appendChild(el('span', 'attn-name', w.id));
    if (w.title) title.appendChild(el('span', 'muted', `· ${w.title}`));
    if (w.builtin) title.appendChild(el('span', 'muted', '· ядро'));
    body.appendChild(title);
    body.appendChild(el('div', 'attn-text mono', `${w.from} → ${w.to}${w.target ? '[' + w.target + ']' : ''}`));
    row.appendChild(body);
    const actions = el('div', 'attn-actions');
    const toggle = el('button', 'btn small ghost', w.enabled ? 'выкл' : 'вкл');
    toggle.type = 'button';
    toggle.addEventListener('click', () => togglePinWire(w.id, !w.enabled));
    actions.append(toggle);
    // Встроенный провод задаётся кодом: редактировать/удалять нельзя,
    // только переключать (§10.2).
    if (!w.builtin) {
      const edit = el('button', 'btn small ghost', 'ред.');
      edit.type = 'button';
      edit.addEventListener('click', () => openWireEditor(w));
      const del = el('button', 'btn small danger', '×');
      del.type = 'button';
      del.addEventListener('click', () => deletePinWire(w.id));
      actions.append(edit, del);
    }
    row.appendChild(actions);
    box.appendChild(row);
  }
}

// --- Ф4: визуальный редактор проводов ---------------------

const WIRE_MATCH_OPS = [
  ['eq', '='], ['ne', '≠'], ['in', 'in'], ['nin', 'not in'],
  ['exists', 'exists'], ['contains', 'contains'], ['regex', 'regex'],
  ['gt', '>'], ['gte', '≥'], ['lt', '<'], ['lte', '≤'],
];

function wireInPins() { return state.pins.catalog.filter((d) => d.kind === 'in'); }
function wireOutPins() { return state.pins.catalog.filter((d) => d.kind === 'out'); }

function fillWireSelect(sel, pins, current) {
  if (!sel) return;
  sel.replaceChildren();
  for (const d of pins) {
    const o = el('option', '', d.title ? `${d.id} — ${d.title}` : d.id);
    o.value = d.id;
    sel.appendChild(o);
  }
  if (current && !pins.some((d) => d.id === current)) {
    const o = el('option', '', current);
    o.value = current;
    sel.appendChild(o);
  }
  if (current) sel.value = current;
}

function defaultWire() {
  return {
    id: 'my-wire',
    title: 'Мой провод',
    enabled: true,
    from: 'in.agent.event',
    match: { harness: 'opencode' },
    to: 'out.notify.text',
    target: 'telegram',
    payload: { text: '{{payload.text}}', session: '{{session}}' },
  };
}

function wireMatchRows(match) {
  const rows = [];
  for (const [key, val] of Object.entries(match || {})) {
    if (val && typeof val === 'object' && !Array.isArray(val)) {
      const ops = Object.keys(val);
      if (ops.length === 1 && ops[0].startsWith('$')) {
        const op = ops[0].slice(1);
        let raw = val[ops[0]];
        if (Array.isArray(raw)) raw = raw.join(', ');
        else if (typeof raw === 'boolean') raw = String(raw);
        rows.push([key, op, String(raw ?? '')]);
        continue;
      }
    }
    rows.push([key, 'eq', typeof val === 'string' ? val : JSON.stringify(val)]);
  }
  return rows;
}

function addWireMatchRow(key, op, value) {
  const box = $('#wire-match-rows');
  if (!box) return;
  const row = el('div', 'wire-row');
  const keyIn = el('input', 'search');
  keyIn.placeholder = 'payload.event';
  keyIn.setAttribute('list', 'wire-field-hints');
  keyIn.value = key || '';
  const opSel = el('select', 'search');
  for (const [v, label] of WIRE_MATCH_OPS) {
    const o = el('option', '', label);
    o.value = v;
    opSel.appendChild(o);
  }
  opSel.value = op || 'eq';
  const valIn = el('input', 'search');
  valIn.value = value || '';
  const setPlaceholder = () => {
    if (opSel.value === 'exists') valIn.placeholder = 'true / false';
    else if (opSel.value === 'in' || opSel.value === 'nin') valIn.placeholder = 'a, b, c';
    else valIn.placeholder = 'значение';
  };
  setPlaceholder();
  const del = el('button', 'btn small danger', '×');
  del.type = 'button';
  del.addEventListener('click', () => { row.remove(); syncWireJSON(); });
  keyIn.addEventListener('input', syncWireJSON);
  valIn.addEventListener('input', syncWireJSON);
  opSel.addEventListener('change', () => { setPlaceholder(); syncWireJSON(); });
  row.append(keyIn, opSel, valIn, del);
  box.appendChild(row);
}

function parseWireScalar(raw) {
  const s = String(raw ?? '').trim();
  if (s === '') return '';
  if (s === 'true') return true;
  if (s === 'false') return false;
  if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
  if (s.startsWith('[') || s.startsWith('{')) {
    try { return JSON.parse(s); } catch (_) { /* обычная строка */ }
  }
  return s;
}

function readWireMatch() {
  const out = {};
  for (const row of document.querySelectorAll('#wire-match-rows .wire-row')) {
    const fields = row.querySelectorAll('input, select');
    if (fields.length < 3) continue;
    const key = (fields[0].value || '').trim();
    if (!key) continue;
    const op = fields[1].value;
    const raw = fields[2].value;
    if (op === 'eq') {
      out[key] = parseWireScalar(raw);
    } else if (op === 'in' || op === 'nin') {
      out[key] = { ['$' + op]: String(raw).split(',').map((s) => parseWireScalar(s)) };
    } else if (op === 'exists') {
      out[key] = { $exists: String(raw).trim().toLowerCase() !== 'false' };
    } else {
      out[key] = { ['$' + op]: parseWireScalar(raw) };
    }
  }
  return out;
}

function addWirePayloadRow(key, value) {
  const box = $('#wire-payload-rows');
  if (!box) return;
  const row = el('div', 'wire-row payload-row');
  const keyIn = el('input', 'search');
  keyIn.placeholder = 'text';
  keyIn.value = key || '';
  const valIn = el('input', 'search');
  valIn.placeholder = '{{payload.text}}';
  valIn.value = value || '';
  const del = el('button', 'btn small danger', '×');
  del.type = 'button';
  del.addEventListener('click', () => { row.remove(); syncWireJSON(); });
  keyIn.addEventListener('input', syncWireJSON);
  valIn.addEventListener('input', syncWireJSON);
  row.append(keyIn, valIn, del);
  box.appendChild(row);
}

function readWirePayload() {
  const out = {};
  for (const row of document.querySelectorAll('#wire-payload-rows .wire-row')) {
    const fields = row.querySelectorAll('input');
    if (fields.length < 2) continue;
    const key = (fields[0].value || '').trim();
    if (!key) continue;
    out[key] = fields[1].value;
  }
  return out;
}

function updateWireTargets() {
  const to = $('#wire-to') ? $('#wire-to').value : '';
  const desc = state.pins.catalog.find((d) => d.id === to);
  const list = $('#wire-targets');
  if (!list) return;
  list.replaceChildren();
  for (const p of (desc && desc.providers) || []) {
    const o = document.createElement('option');
    o.value = p;
    list.appendChild(o);
  }
}

function fillWireForm(wire, keepJSON) {
  $('#wire-id').value = wire.id || '';
  $('#wire-title').value = wire.title || '';
  fillWireSelect($('#wire-from'), wireInPins(), wire.from || '');
  fillWireSelect($('#wire-to'), wireOutPins(), wire.to || '');
  $('#wire-target').value = wire.target || '';
  $('#wire-max').value = wire.max_per_minute ? String(wire.max_per_minute) : '';
  $('#wire-enabled').checked = !!wire.enabled;
  $('#wire-replay').checked = !!wire.allow_on_replay;
  updateWireTargets();

  const mbox = $('#wire-match-rows');
  if (mbox) {
    mbox.replaceChildren();
    for (const [k, op, v] of wireMatchRows(wire.match)) addWireMatchRow(k, op, v);
  }
  const pbox = $('#wire-payload-rows');
  if (pbox) {
    pbox.replaceChildren();
    for (const [k, v] of Object.entries(wire.payload || {})) addWirePayloadRow(k, String(v));
  }
  if (!keepJSON) {
    const ta = $('#wire-editor');
    if (ta) ta.value = JSON.stringify(wire, null, 2);
  }
  showWireError('');
}

function readWireForm() {
  const wire = {
    id: ($('#wire-id').value || '').trim(),
    title: ($('#wire-title').value || '').trim(),
    enabled: !!$('#wire-enabled').checked,
    from: $('#wire-from').value,
    to: $('#wire-to').value,
    target: ($('#wire-target').value || '').trim(),
    match: readWireMatch(),
    payload: readWirePayload(),
  };
  const max = parseInt($('#wire-max').value, 10);
  if (max > 0) wire.max_per_minute = max;
  if ($('#wire-replay').checked) wire.allow_on_replay = true;
  return wire;
}

let wireJSONTimer = null;

function syncWireJSON() {
  const ta = $('#wire-editor');
  if (!ta) return;
  ta.value = JSON.stringify(readWireForm(), null, 2);
}

function applyWireJSON() {
  const ta = $('#wire-editor');
  if (!ta) return;
  let wire;
  try {
    wire = JSON.parse(ta.value);
  } catch (err) {
    showWireError(`JSON: ${err.message}`);
    return;
  }
  fillWireForm(wire, true);
}

// P5.3: пока провод не редактируется — каталог и поток на всю ширину.
function syncPinsWide() {
  const grid = document.querySelector('#view-pins .overview-grid');
  if (!grid) return;
  const panel = $('#wire-editor-panel');
  grid.classList.toggle('pins-wide', !panel || panel.hidden);
}

function openWireEditor(wire) {
  const panel = $('#wire-editor-panel');
  if (!panel) return;
  state.pins.editing = wire ? wire.id : '';
  panel.hidden = false;
  syncPinsWide();
  if ($('#wire-editor-title')) $('#wire-editor-title').textContent = wire ? `Провод ${wire.id}` : 'Новый провод';
  fillWireForm(wire || defaultWire());
}

function showWireError(msg) {
  const box = $('#wire-error');
  if (!box) return;
  box.hidden = !msg;
  box.textContent = msg || '';
}

async function saveWire() {
  // Форма и JSON синхронизированы; источник истины — JSON.
  syncWireJSON();
  const ta = $('#wire-editor');
  if (!ta) return;
  let wire;
  try {
    wire = JSON.parse(ta.value);
  } catch (err) {
    showWireError(`JSON: ${err.message}`);
    return;
  }
  try {
    const data = await api('/api/pins/wires', { method: 'POST', body: JSON.stringify(wire) });
    state.pins.wires = Array.isArray(data.wires) ? data.wires : state.pins.wires;
    renderPinsWires();
    showWireError('');
    toast(`Провод ${wire.id} сохранён`);
  } catch (err) {
    showWireError(err.message);
  }
}

async function exportPinsWires() {
  try {
    const data = await api('/api/pins/wires/export');
    const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'godpack-wires.json';
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);
  } catch (err) {
    toast(`Экспорт: ${err.message}`, true);
  }
}

async function importPinsWires(ev) {
  const file = ev.target.files && ev.target.files[0];
  ev.target.value = '';
  if (!file) return;
  try {
    const payload = JSON.parse(await file.text());
    const data = await api('/api/pins/wires/import', { method: 'POST', body: JSON.stringify(payload) });
    state.pins.wires = Array.isArray(data.wires) ? data.wires : state.pins.wires;
    renderPinsWires();
    toast(`Импортировано проводов: ${data.imported ?? 0}`);
  } catch (err) {
    toast(`Импорт: ${err.message}`, true);
  }
}

async function togglePinWire(id, enabled) {
  try {
    const data = await api(`/api/pins/wires/${encodeURIComponent(id)}`, {
      method: 'POST', body: JSON.stringify({ enabled }),
    });
    state.pins.wires = Array.isArray(data.wires) ? data.wires : state.pins.wires;
    renderPinsWires();
  } catch (err) {
    toast(`Провод ${id}: ${err.message}`, true);
  }
}

async function deletePinWire(id) {
  try {
    const data = await api(`/api/pins/wires/${encodeURIComponent(id)}`, { method: 'DELETE' });
    state.pins.wires = Array.isArray(data.wires) ? data.wires : state.pins.wires;
    renderPinsWires();
    if (state.pins.editing === id) {
      const panel = $('#wire-editor-panel');
      if (panel) panel.hidden = true;
      syncPinsWide();
    }
  } catch (err) {
    toast(`Провод ${id}: ${err.message}`, true);
  }
}
