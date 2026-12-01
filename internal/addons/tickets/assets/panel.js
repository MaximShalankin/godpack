// Тикеты: канбан-доска по tickets/*.md проектов реестра.
// Колонки = статусы шапок верbatim (порядок на сервере: OPEN,
// IN_PROGRESS, CLOSED, PARKED, прочие по алфавиту). Порция 1 — read-only
// доска; порция 2 — мутации: меню карточки (смена статуса,
// переименование), создание тикета; mtime-guard: при 409 — баннер
// «файл изменился» и перечитка доски. Триггер «В работу» — порция 3.

const CANON_STATUSES = ['OPEN', 'IN_PROGRESS', 'CLOSED', 'PARKED'];

const CSS = `
.tk-page { height: 100%; display: flex; flex-direction: column; }
.tk-wrap { display: flex; flex-direction: column; gap: 12px; height: 100%; min-height: 0; }
.tk-head { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.tk-head h1 { margin: 0; font-size: 20px; }
.tk-head select, .tk-head button { background: var(--panel-2); color: var(--text);
  border: 1px solid var(--line); border-radius: 8px; padding: 5px 10px; font-size: 13px; }
.tk-head button { cursor: pointer; }
.tk-head button:hover { border-color: var(--accent); }
.tk-summary { font-size: 13px; color: var(--muted); }
.tk-conn { font-size: 12px; color: var(--red); }
.tk-banner { padding: 8px 12px; border-radius: 8px; background: var(--panel-2);
  border: 1px solid var(--yellow); color: var(--yellow); font-size: 13px; }
.tk-board { display: flex; gap: 12px; overflow-x: auto; flex: 1; min-height: 0;
  align-items: stretch; padding-bottom: 8px; }
.tk-col { flex: 1 1 280px; min-width: 280px; max-width: 380px; background: var(--panel);
  border: 1px solid var(--line); border-radius: 10px; display: flex; flex-direction: column;
  min-height: 0; max-height: 100%; }
.tk-col-head { padding: 10px 12px; border-bottom: 1px solid var(--line);
  font-weight: 600; font-size: 13px; display: flex; justify-content: space-between;
  position: sticky; top: 0; background: var(--panel); border-radius: 10px 10px 0 0; }
.tk-col-head .n { color: var(--muted); font-weight: 400; }
.tk-col[data-status="OPEN"] .tk-col-head { color: var(--accent); }
.tk-col[data-status="IN_PROGRESS"] .tk-col-head { color: var(--yellow); }
.tk-col[data-status="CLOSED"] .tk-col-head { color: var(--green); }
.tk-col[data-status="PARKED"] .tk-col-head { color: var(--muted); }
.tk-cards { padding: 8px; display: flex; flex-direction: column; gap: 8px; overflow-y: auto; min-height: 0; }
.tk-card { background: var(--panel-2); border: 1px solid var(--line); border-radius: 8px;
  padding: 8px 10px; font-size: 13px; position: relative; }
.tk-card .top { display: flex; gap: 8px; align-items: baseline; }
.tk-card .num { color: var(--accent); font-weight: 600; flex: none; }
.tk-card .title { font-weight: 500; flex: 1; }
.tk-card .menu-btn { visibility: hidden; flex: none; background: none; border: none;
  color: var(--muted); cursor: pointer; font-size: 15px; padding: 0 4px; border-radius: 6px; }
.tk-card:hover .menu-btn { visibility: visible; }
.tk-card .menu-btn:hover { background: var(--panel); color: var(--text); }
.tk-card .meta { margin-top: 5px; display: flex; gap: 8px; font-size: 12px;
  color: var(--muted); flex-wrap: wrap; }
.tk-card .proj { border: 1px solid var(--line); border-radius: 6px; padding: 0 6px; }
.tk-card .dim { color: var(--dim); font-style: italic; }
.tk-bar { margin-top: 6px; height: 4px; background: var(--line); border-radius: 2px; }
.tk-bar i { display: block; height: 100%; background: var(--green); border-radius: 2px; }
.tk-empty { color: var(--dim); padding: 20px; font-size: 13px; }
.tk-empty-big { flex: 1; display: flex; flex-direction: column; align-items: center;
  justify-content: center; gap: 10px; color: var(--muted); font-size: 14px;
  border: 1px dashed var(--line); border-radius: 10px; padding: 40px 20px; }
.tk-empty-big button { background: var(--panel-2); color: var(--text);
  border: 1px solid var(--line); border-radius: 8px; padding: 6px 14px;
  font-size: 13px; cursor: pointer; }
.tk-empty-big button:hover { border-color: var(--accent); }
.tk-empty-big .tk-note { font-size: 13px; color: var(--muted); max-width: 560px;
  text-align: center; }
.tk-card:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
@media (hover: none) { .tk-card .menu-btn { visibility: visible; } }
.tk-menu { position: fixed; z-index: 30; background: var(--panel); border: 1px solid var(--line);
  border-radius: 8px; box-shadow: var(--shadow-pop, 0 8px 24px rgba(0,0,0,.4)); padding: 4px; min-width: 170px; }
.tk-menu button { display: block; width: 100%; text-align: left; background: none; border: none;
  color: var(--text); padding: 6px 10px; font-size: 13px; border-radius: 6px; cursor: pointer; }
.tk-menu button:hover { background: var(--panel-2); }
.tk-menu .sep { border-top: 1px solid var(--line); margin: 4px 0; }
.tk-modal { position: fixed; inset: 0; z-index: 40; background: var(--overlay-scrim, rgba(0,0,0,.45));
  display: flex; align-items: center; justify-content: center; }
.tk-modal-card { background: var(--panel); border: 1px solid var(--line); border-radius: 12px;
  padding: 16px; width: 420px; display: flex; flex-direction: column; gap: 10px; }
.tk-modal-card.wide { width: 680px; max-width: 92vw; }
.tk-modal-card textarea { background: var(--panel-2); color: var(--text);
  border: 1px solid var(--line); border-radius: 8px; padding: 8px 10px; font-size: 13px;
  font-family: ui-monospace, monospace; resize: vertical; }
.tk-modal-card h3 { margin: 0; font-size: 15px; }
.tk-modal-card input, .tk-modal-card select { background: var(--panel-2); color: var(--text);
  border: 1px solid var(--line); border-radius: 8px; padding: 7px 10px; font-size: 13px; }
.tk-modal-card .row { display: flex; gap: 8px; justify-content: flex-end; }
.tk-modal-card button { background: var(--panel-2); color: var(--text); border: 1px solid var(--line);
  border-radius: 8px; padding: 6px 14px; font-size: 13px; cursor: pointer; }
.tk-modal-card button.primary { border-color: var(--accent); color: var(--accent); }
.tk-modal-card .tk-note { font-size: 13px; color: var(--muted); }
`;

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}

// plural — русская форма числительного: 1 тикет, 3 тикета, 1173 тикета.
function plural(n, one, few, many) {
  const a = Math.abs(n) % 100, b = a % 10;
  if (a > 10 && a < 20) return many;
  if (b === 1) return one;
  if (b >= 2 && b <= 4) return few;
  return many;
}

export function mount(root, api) {
  root.classList.add('tk-page');
  const style = document.createElement('style');
  style.textContent = CSS;
  root.appendChild(style);

  const wrap = el('div', 'tk-wrap');
  const head = el('div', 'tk-head');
  head.appendChild(el('h1', '', 'Тикеты'));
  const projSel = document.createElement('select');
  head.appendChild(projSel);
  const createBtn = el('button', '', '+ Тикет');
  head.appendChild(createBtn);
  const refreshBtn = el('button', '', 'Обновить');
  head.appendChild(refreshBtn);
  const conn = el('span', 'tk-conn', 'нет связи');
  conn.hidden = true;
  head.appendChild(conn);
  const summary = el('div', 'tk-summary', '…');
  head.appendChild(summary);
  wrap.appendChild(head);
  const banner = el('div', 'tk-banner');
  banner.hidden = true;
  wrap.appendChild(banner);
  const board = el('div', 'tk-board');
  wrap.appendChild(board);
  root.appendChild(wrap);

  let timer = null;
  let dead = false;
  let busy = false;
  let lastBoard = null;

  function note(text) {
    banner.hidden = false;
    banner.textContent = text;
    clearTimeout(note.t);
    note.t = setTimeout(() => { banner.hidden = true; }, 6000);
  }

  // ---------------------------------------------------------- мутации

  async function mutate(path, body) {
    try {
      await api.post('/addons/tickets' + path, body);
    } catch (e) {
      const msg = String(e && e.message || e);
      if (/mtime/i.test(msg)) {
        note('файл изменился снаружи — доска перечитана, повторите действие');
      } else if (/already in progress/i.test(msg)) {
        note('тикет уже в работе — промпт не отправлен');
      } else {
        note('мутация не удалась: ' + msg);
      }
    }
    await poll();
  }

  function closeOverlays() {
    for (const d of root.querySelectorAll('.tk-menu, .tk-modal')) d.remove();
  }
  document.addEventListener('click', closeOverlays);

  function openMenu(c, anchor) {
    closeOverlays();
    const menu = el('div', 'tk-menu');
    // Триггер «В работу» (порция 3): OPEN/PARKED → подтверждение →
    // статус IN_PROGRESS + промпт сессии проекта (авто-старт при мёртвой).
    if (c.status === 'OPEN' || c.status === 'PARKED') {
      const go = el('button', '', '▶ В работу');
      go.addEventListener('click', (ev) => {
        ev.stopPropagation();
        closeOverlays();
        openConfirm(
          `Запустить работу над «${c.title}» (#${String(c.num).padStart(3, '0')})?`,
          `Проект: ${c.project}. Статус → IN_PROGRESS; сессия проекта получит промпт «прочитай тикет и приступай» (мёртвая сессия стартует автоматически).`,
          () => mutate('/api/ticket/start', { project: c.project, file: c.file, mtime: c.mtime }));
      });
      menu.appendChild(go);
      menu.appendChild(el('div', 'sep'));
    }
    // Enum спеки vault-core; фолбэк — встроенный канон.
    const statuses = new Set((lastBoard && lastBoard.status_enum) || CANON_STATUSES);
    for (const st of statuses) {
      if (st === c.status) continue;
      const b = el('button', '', '→ ' + st);
      b.addEventListener('click', (ev) => {
        ev.stopPropagation();
        closeOverlays();
        mutate('/api/ticket/status', { project: c.project, file: c.file, status: st, mtime: c.mtime });
      });
      menu.appendChild(b);
    }
    menu.appendChild(el('div', 'sep'));
    const edit = el('button', '', '✏ Редактировать…');
    edit.addEventListener('click', (ev) => {
      ev.stopPropagation();
      closeOverlays();
      openEditor(c);
    });
    menu.appendChild(edit);
    const ren = el('button', '', 'Переименовать…');
    ren.addEventListener('click', (ev) => {
      ev.stopPropagation();
      closeOverlays();
      openModal('Переименовать ' + c.file, [{ key: 'title', label: 'Заголовок', value: c.title }],
        (vals) => mutate('/api/ticket/title', { project: c.project, file: c.file, title: vals.title, mtime: c.mtime }));
    });
    menu.appendChild(ren);
    root.appendChild(menu);
    const r = anchor.getBoundingClientRect();
    menu.style.left = Math.min(r.left, innerWidth - 190) + 'px';
    menu.style.top = (r.bottom + 4) + 'px';
  }

  // Простая модалка: поля + OK/Отмена; noteText — пояснение под заголовком;
  // field.textarea — многострочное поле; opts.wide — широкая карточка.
  function openModal(title, fields, onOk, noteText, opts) { // opts опционален
    closeOverlays();
    const ov = el('div', 'tk-modal');
    const card = el('div', 'tk-modal-card' + (opts && opts.wide ? ' wide' : ''));
    // клики внутри карточки не должны доходить до document-закрывалки
    card.addEventListener('click', (e) => e.stopPropagation());
    card.appendChild(el('h3', '', title));
    if (noteText) card.appendChild(el('div', 'tk-note', noteText));
    const inputs = {};
    for (const f of fields) {
      if (f.textarea) {
        const ta = document.createElement('textarea');
        ta.rows = f.rows || 14;
        ta.placeholder = f.label;
        ta.value = f.value || '';
        card.appendChild(ta);
        inputs[f.key] = ta;
      } else if (f.options) {
        const sel = document.createElement('select');
        for (const o of f.options) sel.appendChild(new Option(o, o));
        if (f.value) sel.value = f.value;
        card.appendChild(sel);
        inputs[f.key] = sel;
      } else {
        const inp = document.createElement('input');
        inp.placeholder = f.label;
        inp.value = f.value || '';
        card.appendChild(inp);
        inputs[f.key] = inp;
      }
    }
    const row = el('div', 'row');
    const cancel = el('button', '', 'Отмена');
    cancel.addEventListener('click', closeOverlays);
    const ok = el('button', 'primary', (opts && opts.okLabel) || 'Готово');
    ok.addEventListener('click', () => {
      const vals = {};
      let valid = true;
      for (const f of fields) {
        vals[f.key] = inputs[f.key].value.trim();
        if (!vals[f.key] && !f.optional) valid = false;
      }
      if (!valid) return;
      closeOverlays();
      onOk(vals);
    });
    row.appendChild(cancel);
    row.appendChild(ok);
    card.appendChild(row);
    ov.appendChild(card);
    ov.addEventListener('click', (e) => { if (e.target === ov) closeOverlays(); });
    root.appendChild(ov);
    const first = card.querySelector('input');
    if (first) first.focus();
  }

  // Форма тикета (порция 4): поля стандартной схемы + тело markdown.
  // Легаси-файл без шапки: поля пустые, тело = всё содержимое.
  async function openEditor(c) {
    let f;
    try {
      f = await api.get(`/addons/tickets/api/ticket?project=${encodeURIComponent(c.project)}&file=${encodeURIComponent(c.file)}`);
    } catch (e) {
      note('не прочитать тикет: ' + (e && e.message || e));
      return;
    }
    const statuses = [...CANON_STATUSES];
    if (f.status && !statuses.includes(f.status)) statuses.push(f.status); // легаси-статус — как есть
    openModal(
      `#${String(f.num).padStart(3, '0')} · ${c.project}`,
      [
        { key: 'title', label: 'Заголовок', value: f.title },
        { key: 'status', label: 'Статус', options: statuses, value: f.status || 'OPEN' },
        { key: 'date', label: 'Дата (YYYY-MM-DD)', value: f.date, optional: true },
        { key: 'related', label: 'Related', value: f.related, optional: true },
        { key: 'body', label: 'Содержимое (markdown)', value: f.body, textarea: true, rows: 16 },
      ],
      (vals) => mutate('/api/ticket/update', {
        project: c.project, file: c.file, mtime: f.mtime,
        title: vals.title, status: vals.status, date: vals.date,
        related: vals.related, body: vals.body,
      }),
      f.status ? '' : 'легаси-тикет без шапки — поля пустые, редактируется содержимое',
      { wide: true, okLabel: 'Сохранить' });
  }

  function openConfirm(title, text, onOk) {
    openModal(title, [], onOk, text);
  }

  createBtn.addEventListener('click', (ev) => {
    ev.stopPropagation();
    const projects = lastBoard ? lastBoard.projects : [];
    if (!projects.length) {
      note(lastBoard
        ? 'нет проектов с тикетами — создание недоступно'
        : 'доска не загружена — создание недоступно');
      return;
    }
    openModal('Новый тикет', [
      { key: 'project', label: 'Проект', options: projects, value: projSel.value || projects[0] },
      { key: 'title', label: 'Заголовок тикета' },
      { key: 'goal', label: 'Цель (что должно получиться)', textarea: true, rows: 4, optional: true },
    ], (vals) => mutate('/api/ticket/create', vals), '', { wide: true });
  });

  // ---------------------------------------------------------- доска

  function cardEl(c, colStatus) {
    const d = el('div', 'tk-card');
    const top = el('div', 'top');
    top.appendChild(el('span', 'num', '#' + String(c.num).padStart(3, '0')));
    top.appendChild(el('span', 'title', c.title));
    const mb = el('button', 'menu-btn', '⋯');
    mb.title = 'Действия';
    mb.addEventListener('click', (ev) => { ev.stopPropagation(); openMenu(c, mb); });
    top.appendChild(mb);
    d.appendChild(top);
    const meta = el('div', 'meta');
    meta.appendChild(el('span', 'proj', c.project));
    if (c.date) meta.appendChild(el('span', '', c.date));
    // Легаси-статус отличается от нормализованной колонки — показываем как было.
    if (colStatus && c.status !== colStatus) meta.appendChild(el('span', 'dim', 'было: ' + c.status));
    if (c.total > 0) meta.appendChild(el('span', '', `☑ ${c.done}/${c.total}`));
    d.appendChild(meta);
    // Клик по карточке — форма редактирования; клавиатура — Enter/Space.
    d.tabIndex = 0;
    d.setAttribute('role', 'button');
    d.title = 'Открыть тикет';
    d.addEventListener('click', () => openEditor(c));
    d.addEventListener('keydown', (ev) => {
      if (ev.target !== d) return;
      if (ev.key === 'Enter' || ev.key === ' ') {
        ev.preventDefault();
        openEditor(c);
      }
    });
    d.style.cursor = 'pointer';
    if (c.total > 0) {
      const bar = el('div', 'tk-bar');
      bar.appendChild(el('i'));
      bar.firstChild.style.width = Math.round(100 * c.done / c.total) + '%';
      d.appendChild(bar);
    }
    return d;
  }

  // emptyState — общее пустое состояние доски (нет тикетов всего или у
  // выбранного проекта). Кнопка сбрасывает фильтр, если он активен.
  function emptyState(sel, projects) {
    const box = el('div', 'tk-empty-big');
    if (sel) {
      box.appendChild(el('div', '', `У проекта «${sel}» нет тикетов`));
      const b = el('button', '', 'Показать все проекты');
      b.addEventListener('click', () => { projSel.value = ''; poll(); });
      box.appendChild(b);
    } else if (projects) {
      box.appendChild(el('div', '', 'Тикеты не найдены'));
      box.appendChild(el('div', 'tk-note',
        'В проектах реестра нет файлов tickets/*.md — доска показывает только их.'));
    } else {
      box.appendChild(el('div', '', 'Загружаю доску…'));
    }
    board.appendChild(box);
  }

  function render(b) {
    if (!b || !b.columns) {
      note('доска недоступна: ' + ((b && b.error) || 'нет данных'));
      summary.textContent = '';
      board.textContent = '';
      emptyState('', null);
      return;
    }
    lastBoard = b;
    if (b.errors && b.errors.length) note('не прочитаны проекты: ' + b.errors.join(', '));

    const sel = projSel.value || '';
    // Список проектов перестраиваем при изменении набора (выбор сохраняем).
    const sig = b.projects.join('\u0000');
    if (projSel.dataset.sig !== sig) {
      projSel.textContent = '';
      projSel.appendChild(new Option('Все проекты', ''));
      for (const p of b.projects) projSel.appendChild(new Option(p, p));
      projSel.value = sel;
      projSel.dataset.sig = sig;
    }

    board.textContent = '';
    let total = 0, shown = 0;
    for (const col of b.columns) {
      const cards = sel ? col.cards.filter((c) => c.project === sel) : col.cards;
      total += col.cards.length;
      shown += cards.length;
      if (sel && !cards.length) continue;
      const cd = el('div', 'tk-col');
      cd.dataset.status = col.status;
      const ch = el('div', 'tk-col-head');
      ch.appendChild(el('span', '', col.status));
      ch.appendChild(el('span', 'n', String(cards.length)));
      cd.appendChild(ch);
      const list = el('div', 'tk-cards');
      for (const c of cards) list.appendChild(cardEl(c, col.status));
      if (!cards.length) list.appendChild(el('div', 'tk-empty', 'пусто'));
      cd.appendChild(list);
      board.appendChild(cd);
    }
    if (!shown) {
      emptyState(sel, b.projects);
    }
    summary.textContent = `${total} ${plural(total, 'тикет', 'тикета', 'тикетов')} · ` +
      `${b.projects.length} ${plural(b.projects.length, 'проект', 'проекта', 'проектов')}` +
      (sel ? ` · фильтр: ${sel} (${shown})` : '');
  }

  async function poll() {
    if (document.hidden || dead || busy) return;
    busy = true;
    refreshBtn.disabled = true;
    try {
      const b = await api.get('/addons/tickets/api/board');
      conn.hidden = true;
      render(b);
    } catch (e) {
      // Сетевой сбой: доска остаётся как была, но статус связи видим.
      conn.hidden = false;
      conn.textContent = 'нет связи';
      conn.title = String((e && e.message) || e);
      if (!lastBoard) {
        summary.textContent = '—';
        board.textContent = '';
        const box = el('div', 'tk-empty-big');
        box.appendChild(el('div', '', 'Доска недоступна'));
        box.appendChild(el('div', 'tk-note',
          'listener не отвечает — проверьте, что он запущен. Повтор через 30 с.'));
        board.appendChild(box);
      }
    } finally {
      busy = false;
      refreshBtn.disabled = false;
    }
  }

  refreshBtn.addEventListener('click', poll);
  projSel.addEventListener('change', poll);
  emptyState('', null); // placeholder до первого ответа
  poll();
  timer = setInterval(poll, 30000); // мутации редки — live-подписка не нужна
  return () => {
    dead = true;
    clearInterval(timer);
    document.removeEventListener('click', closeOverlays);
    root.classList.remove('tk-page');
  };
}
