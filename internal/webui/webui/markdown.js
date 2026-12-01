'use strict';

/*
 * godpack safe markdown renderer.
 *
 * Никакого innerHTML и сторонних зависимостей: весь текст создаётся
 * текстовыми узлами, поэтому HTML из сообщений не исполняется. Ссылки
 * разрешены только http(s), открываются в новой вкладке с noopener.
 *
 * Поддержано: заголовки, параграфы с переносами строк, fenced/inline code,
 * **bold**, *italic*, ~~strike~~, ссылки, голые http(s)-URL, списки
 * (вложенные, ordered/unordered, task-list), blockquote, hr, GFM-таблицы.
 * Не поддержано: raw HTML, images, footnotes, syntax highlighting.
 */
(function () {
  const FENCE_RE = /^\s*```(.*)$/;
  const CLOSE_FENCE_RE = /^\s*```\s*$/;
  const HEADING_RE = /^(#{1,6})\s+(.*?)\s*#*\s*$/;
  const HR_RE = /^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/;
  const QUOTE_RE = /^\s*>\s?(.*)$/;
  const LIST_RE = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/;
  const TABLE_SEP_RE = /^\s*\|?\s*:?-{2,}:?\s*(?:\|\s*:?-{2,}:?\s*)+\|?\s*$/;

  function renderMarkdown(text, target) {
    if (!target) return target;
    target.classList.add('md');
    target.replaceChildren();
    const lines = String(text == null ? '' : text).replace(/\r\n?/g, '\n').split('\n');
    renderBlocks(lines, target);
    return target;
  }

  window.renderMarkdown = renderMarkdown;

  function indentWidth(s) {
    return s.replace(/\t/g, '  ').length;
  }

  function lineIndent(s) {
    const m = String(s).match(/^[ \t]*/);
    return indentWidth(m ? m[0] : '');
  }

  function isTableStart(lines, i) {
    return lines[i].includes('|') && i + 1 < lines.length && TABLE_SEP_RE.test(lines[i + 1]);
  }

  function isBlockStart(lines, i) {
    const line = lines[i];
    return FENCE_RE.test(line) || HEADING_RE.test(line) || HR_RE.test(line) ||
      QUOTE_RE.test(line) || LIST_RE.test(line) || isTableStart(lines, i);
  }

  function renderBlocks(lines, target) {
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim()) {
        i++;
        continue;
      }

      let m = line.match(FENCE_RE);
      if (m) {
        const info = (m[1] || '').trim().split(/\s+/)[0] || '';
        const codeLines = [];
        i++;
        while (i < lines.length && !CLOSE_FENCE_RE.test(lines[i])) {
          codeLines.push(lines[i]);
          i++;
        }
        if (i < lines.length) i++;
        const pre = document.createElement('pre');
        const code = document.createElement('code');
        if (info) code.className = 'language-' + info.replace(/[^\w+-]/g, '');
        highlightCodeInto(code, codeLines.join('\n'), info);
        pre.appendChild(code);
        target.appendChild(pre);
        continue;
      }

      m = line.match(HEADING_RE);
      if (m) {
        const h = document.createElement('h' + Math.min(6, m[1].length));
        appendInline(m[2], h);
        target.appendChild(h);
        i++;
        continue;
      }

      if (HR_RE.test(line)) {
        target.appendChild(document.createElement('hr'));
        i++;
        continue;
      }

      if (QUOTE_RE.test(line)) {
        const quoteLines = [];
        while (i < lines.length && (m = lines[i].match(QUOTE_RE))) {
          quoteLines.push(m[1]);
          i++;
        }
        const bq = document.createElement('blockquote');
        renderBlocks(quoteLines, bq);
        target.appendChild(bq);
        continue;
      }

      if (isTableStart(lines, i)) {
        i = renderTable(lines, i, target);
        continue;
      }

      if (LIST_RE.test(line)) {
        i = parseList(lines, i, target);
        continue;
      }

      const para = [line];
      i++;
      while (i < lines.length && lines[i].trim() && !isBlockStart(lines, i)) {
        para.push(lines[i]);
        i++;
      }
      const p = document.createElement('p');
      para.forEach((ln, idx) => {
        if (idx) p.appendChild(document.createElement('br'));
        appendInline(ln, p);
      });
      target.appendChild(p);
    }
  }

  function renderTable(lines, start, target) {
    const header = splitTableRow(lines[start]);
    const aligns = splitTableRow(lines[start + 1]).map((cell) => {
      const left = cell.startsWith(':');
      const right = cell.endsWith(':');
      if (left && right) return 'center';
      if (right) return 'right';
      if (left) return 'left';
      return '';
    });

    const wrap = document.createElement('div');
    wrap.className = 'md-table-wrap';
    const table = document.createElement('table');
    const thead = document.createElement('thead');
    const htr = document.createElement('tr');
    header.forEach((cell, idx) => {
      const th = document.createElement('th');
      if (aligns[idx]) th.style.textAlign = aligns[idx];
      appendInline(cell, th);
      htr.appendChild(th);
    });
    thead.appendChild(htr);
    table.appendChild(thead);

    const tbody = document.createElement('tbody');
    let i = start + 2;
    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim() || !line.includes('|') || isBlockStart(lines, i)) break;
      const cells = splitTableRow(line);
      const tr = document.createElement('tr');
      for (let c = 0; c < header.length; c++) {
        const td = document.createElement('td');
        if (aligns[c]) td.style.textAlign = aligns[c];
        appendInline(cells[c] || '', td);
        tr.appendChild(td);
      }
      tbody.appendChild(tr);
      i++;
    }
    table.appendChild(tbody);
    wrap.appendChild(table);
    target.appendChild(wrap);
    return i;
  }

  function splitTableRow(line) {
    let s = line.trim();
    if (s.startsWith('|')) s = s.slice(1);
    if (s.endsWith('|')) s = s.slice(0, -1);
    return s.split('|').map((cell) => cell.trim());
  }

  function parseList(lines, start, target) {
    const first = lines[start].match(LIST_RE);
    const baseIndent = indentWidth(first[1]);
    const ordered = /^\d/.test(first[2]);
    const list = document.createElement(ordered ? 'ol' : 'ul');
    if (ordered) {
      const n = parseInt(first[2], 10);
      if (Number.isFinite(n) && n !== 1) list.start = String(n);
    }

    let i = start;
    let currentItem = null;
    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim()) {
        let j = i + 1;
        while (j < lines.length && !lines[j].trim()) j++;
        if (j < lines.length) {
          const nm = lines[j].match(LIST_RE);
          if (nm && indentWidth(nm[1]) >= baseIndent) {
            i = j;
            continue;
          }
          if (currentItem && lineIndent(lines[j]) > baseIndent) {
            i = j;
            continue;
          }
        }
        break;
      }

      const m = line.match(LIST_RE);
      if (!m) {
        if (currentItem && lineIndent(line) > baseIndent) {
          currentItem.appendChild(document.createElement('br'));
          appendInline(line.trim(), currentItem);
          i++;
          continue;
        }
        break;
      }

      const indent = indentWidth(m[1]);
      if (indent < baseIndent) break;
      if (indent > baseIndent) {
        if (!currentItem) break;
        // Вложенный список любого типа — внутрь текущего li.
        i = parseList(lines, i, currentItem);
        continue;
      }
      if (/^\d/.test(m[2]) !== ordered) break;

      const li = document.createElement('li');
      let content = m[3];
      const task = content.match(/^\[( |x|X)\]\s+(.*)$/);
      if (task) {
        const box = document.createElement('span');
        box.className = 'md-task';
        box.textContent = task[1].trim() ? '☑' : '☐';
        li.appendChild(box);
        li.appendChild(document.createTextNode(' '));
        content = task[2];
      }
      appendInline(content, li);
      list.appendChild(li);
      currentItem = li;
      i++;
    }
    target.appendChild(list);
    return i;
  }

  function safeHref(raw) {
    const url = String(raw || '').trim();
    if (!/^https?:\/\//i.test(url)) return '';
    try {
      const parsed = new URL(url);
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return '';
      return parsed.href;
    } catch (_) {
      return '';
    }
  }

  function makeLink(label, rawURL) {
    const href = safeHref(rawURL);
    if (!href) return null;
    const a = document.createElement('a');
    a.href = href;
    a.target = '_blank';
    a.rel = 'noopener noreferrer';
    if (label !== undefined) appendInline(label, a);
    return a;
  }

  function appendInline(text, parent) {
    let i = 0;
    while (i < text.length) {
      const rest = text.slice(i);

      if (rest[0] === '\\' && i + 1 < text.length && /[\\`*_{}\[\]()#+\-.!~>]/.test(text[i + 1])) {
        parent.appendChild(document.createTextNode(text[i + 1]));
        i += 2;
        continue;
      }

      let m;
      if (rest[0] === '`') {
        m = rest.match(/^`([^`\n]+)`/);
        if (m) {
          const code = document.createElement('code');
          code.textContent = m[1];
          parent.appendChild(code);
          i += m[0].length;
          continue;
        }
      }

      if (rest[0] === '[') {
        m = rest.match(/^\[([^\]\n]+)\]\(([^)\s]+)(?:\s+"[^"]*")?\)/);
        if (m) {
          const a = makeLink(m[1], m[2]);
          if (a) parent.appendChild(a);
          else parent.appendChild(document.createTextNode(m[0]));
          i += m[0].length;
          continue;
        }
      }

      if (rest.startsWith('**')) {
        m = rest.match(/^\*\*([\s\S]+?)\*\*/);
        if (m) {
          const strong = document.createElement('strong');
          appendInline(m[1], strong);
          parent.appendChild(strong);
          i += m[0].length;
          continue;
        }
      }

      if (rest.startsWith('~~')) {
        m = rest.match(/^~~([\s\S]+?)~~/);
        if (m) {
          const strike = document.createElement('s');
          appendInline(m[1], strike);
          parent.appendChild(strike);
          i += m[0].length;
          continue;
        }
      }

      if (rest[0] === '*') {
        m = rest.match(/^\*([^*\n]+)\*/);
        if (m) {
          const em = document.createElement('em');
          appendInline(m[1], em);
          parent.appendChild(em);
          i += m[0].length;
          continue;
        }
      }

      if (/^https?:\/\//i.test(rest)) {
        m = rest.match(/^https?:\/\/[^\s<>"'`)\]]+/i);
        if (m) {
          let url = m[0];
          const trail = url.match(/[.,;:!?]+$/);
          if (trail) url = url.slice(0, -trail[0].length);
          const a = makeLink(undefined, url);
          if (a) {
            a.textContent = url;
            parent.appendChild(a);
          } else {
            parent.appendChild(document.createTextNode(url));
          }
          i += url.length;
          continue;
        }
      }

      m = rest.match(/^[^`*~\[\]\\]+/);
      if (m) {
        // Не проглатывать голый URL, который начинается в середине куска:
        // «Ссылка: https://…» должен стать текстом + ссылкой.
        const urlAt = m[0].search(/https?:\/\//i);
        if (urlAt > 0) {
          parent.appendChild(document.createTextNode(m[0].slice(0, urlAt)));
          i += urlAt;
          continue;
        }
        parent.appendChild(document.createTextNode(m[0]));
        i += m[0].length;
        continue;
      }

      parent.appendChild(document.createTextNode(rest[0]));
      i++;
    }
  }

  // --- syntax highlighting --------------------------------
  // Токенайзер на DOM-узлах: код остаётся обычным текстом (копируется как
  // есть), HTML не парсится. Неизвестный язык — plain.

  const LANG_ALIASES = {
    golang: 'go',
    js: 'javascript', jsx: 'javascript', node: 'javascript',
    ts: 'javascript', tsx: 'javascript', typescript: 'javascript',
    py: 'python',
    sh: 'bash', shell: 'bash', zsh: 'bash', console: 'bash',
    yml: 'yaml',
    xml: 'html', svg: 'html', htm: 'html',
    jsonc: 'json',
    patch: 'diff',
  };

  const JS_KEYWORDS = ('async await break case catch class const continue debugger default delete do else enum export extends ' +
    'finally for from function get if implements import in instanceof interface let namespace new of package private protected ' +
    'public readonly return set static super switch this throw try type typeof var void while with yield').split(' ');
  const JS_TYPES = ('any bigint boolean never number object string symbol unknown void Array Boolean Date Error Map Number Object ' +
    'Promise Record RegExp Set String WeakMap WeakSet').split(' ');
  const JS_BUILTINS = ('console document window globalThis JSON Math process require module exports fetch setTimeout clearTimeout ' +
    'setInterval clearInterval structuredClone').split(' ');
  const JS_LITERALS = ['true', 'false', 'null', 'undefined', 'NaN', 'Infinity'];

  const LANG_DEFS = {
    go: {
      keywords: ('break case chan const continue default defer else fallthrough for func go goto if import interface map ' +
        'package range return select struct switch type var').split(' '),
      types: ('bool byte complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 ' +
        'uint32 uint64 uintptr any').split(' '),
      builtins: ('append cap close complex copy delete imag len make new panic print println real recover').split(' '),
      literals: ['true', 'false', 'nil', 'iota'],
      lineComment: '//', blockComment: ['/*', '*/'],
      strings: [{ q: '`', multi: true }, { q: '"', esc: true }, { q: "'", esc: true }],
    },
    javascript: {
      keywords: JS_KEYWORDS, types: JS_TYPES, builtins: JS_BUILTINS, literals: JS_LITERALS,
      lineComment: '//', blockComment: ['/*', '*/'],
      strings: [{ q: '`', esc: true, multi: true }, { q: '"', esc: true }, { q: "'", esc: true }],
      keyIdents: true,
    },
    python: {
      keywords: ('and as assert async await break class continue def del elif else except finally for from global if import in ' +
        'is lambda nonlocal not or pass raise return try while with yield match case').split(' '),
      types: ['bool', 'bytes', 'dict', 'float', 'int', 'list', 'object', 'set', 'str', 'tuple'],
      builtins: ('abs all any bin bool bytes callable chr dict dir enumerate filter float format frozenset getattr hasattr hash ' +
        'hex id input int isinstance iter len list map max min next object oct open ord print range repr reversed round set ' +
        'setattr sorted str sum super tuple type zip').split(' '),
      literals: ['True', 'False', 'None'],
      lineComment: '#',
      strings: [
        { q: '"""', esc: true, multi: true }, { q: "'''", esc: true, multi: true },
        { q: '"', esc: true }, { q: "'", esc: true },
      ],
      decorators: true,
    },
    bash: {
      keywords: ('if then else elif fi for while until do done case esac function in select return break continue local ' +
        'export readonly declare typeset').split(' '),
      builtins: ('echo printf cd pwd read set unset shift source alias unalias test true false exec eval trap wait sleep ' +
        'mkdir rmdir rm cp mv cat grep sed awk sort uniq head tail find xargs git go make docker curl').split(' '),
      literals: [],
      lineComment: '#',
      strings: [{ q: '"', esc: true, multi: true }, { q: "'", multi: true }],
      variables: true,
    },
    json: {
      keywords: [], types: [], builtins: [], literals: ['true', 'false', 'null'],
      strings: [{ q: '"', esc: true }],
      keyStrings: true,
    },
    sql: {
      keywords: ('select from where join inner left right outer full on group by order having limit offset insert into values ' +
        'update set delete create alter drop table index view and or not null is in like between exists as distinct union all ' +
        'case when then else end asc desc primary key foreign references default unique constraint begin commit rollback ' +
        'transaction with returning').split(' '),
      types: ('bigint boolean char date decimal double float int integer interval json numeric real smallint text time ' +
        'timestamp uuid varchar').split(' '),
      builtins: ('count sum avg min max coalesce nullif now lower upper length substring trim cast').split(' '),
      literals: ['true', 'false', 'null'],
      lineComment: '--', blockComment: ['/*', '*/'],
      strings: [{ q: "'", double: true, multi: true }],
      ignoreCase: true,
    },
    yaml: {
      keywords: [], types: [], builtins: [], literals: ['true', 'false', 'null', 'yes', 'no', 'on', 'off'],
      lineComment: '#',
      strings: [{ q: '"', esc: true }, { q: "'", double: true, multi: true }],
      keyStrings: true, keyIdents: true, hyphenIdents: true,
    },
    css: {
      keywords: ('important media supports layer container keyframes font-face import charset page').split(' '),
      types: [], builtins: [], literals: [],
      blockComment: ['/*', '*/'],
      strings: [{ q: '"', esc: true }, { q: "'", esc: true }],
      keyIdents: true, keyAnywhere: true, hyphenIdents: true, hashColor: true, decorators: true,
    },
    html: { custom: 'html' },
    diff: { custom: 'diff' },
  };

  // Компилируем конфиги один раз.
  for (const name of Object.keys(LANG_DEFS)) {
    const cfg = LANG_DEFS[name];
    if (cfg.custom) continue;
    cfg.kw = new Set(cfg.keywords || []);
    cfg.ty = new Set(cfg.types || []);
    cfg.bi = new Set(cfg.builtins || []);
    cfg.lit = new Set(cfg.literals || []);
    if (cfg.strings) cfg.strings = cfg.strings.slice().sort((a, b) => b.q.length - a.q.length);
  }

  const NUM_RE = /(?:0[xX][0-9a-fA-F_]+|0[bB][01_]+|0[oO][0-7_]+|\d[\d_]*(?:\.[\d_]+)?(?:[eE][+-]?\d+)?)/y;
  const ID_RE = /[A-Za-z_$][\w$]*/y;
  const ID_HYPHEN_RE = /[A-Za-z_$][\w$-]*/y;
  const OP_RE = /[{}()[\];:,.<>+\-*/%=&|!?^~]+/y;
  const VAR_RE = /\$(?:\{[^}]*\}|[A-Za-z_][\w]*|[0-9@#?*!$-])/y;
  const DECORATOR_RE = /@[A-Za-z_][\w.-]*/y;
  const HASH_COLOR_RE = /#[0-9a-fA-F]{3,8}\b/y;

  function spanToken(frag, cls, text) {
    if (!text) return;
    const span = document.createElement('span');
    span.className = 'tok-' + cls;
    span.textContent = text;
    frag.appendChild(span);
  }

  function appendText(frag, text) {
    if (!text) return;
    frag.appendChild(document.createTextNode(text));
  }

  function atLineKey(code, start) {
    const lineStart = code.lastIndexOf('\n', start - 1) + 1;
    const prefix = code.slice(lineStart, start);
    return /^\s*(?:[-*?]\s+)?$/.test(prefix);
  }

  function keyAhead(code, end) {
    let k = end;
    while (k < code.length && (code[k] === ' ' || code[k] === '\t')) k++;
    return code[k] === ':';
  }

  function highlightGeneric(code, frag, cfg) {
    let i = 0;
    const n = code.length;
    const idRe = cfg.hyphenIdents ? ID_HYPHEN_RE : ID_RE;

    while (i < n) {
      if (cfg.lineComment && code.startsWith(cfg.lineComment, i)) {
        let j = code.indexOf('\n', i);
        if (j < 0) j = n;
        spanToken(frag, 'com', code.slice(i, j));
        i = j;
        continue;
      }
      if (cfg.blockComment && code.startsWith(cfg.blockComment[0], i)) {
        const end = code.indexOf(cfg.blockComment[1], i + cfg.blockComment[0].length);
        const j = end < 0 ? n : end + cfg.blockComment[1].length;
        spanToken(frag, 'com', code.slice(i, j));
        i = j;
        continue;
      }

      let matchedString = false;
      if (cfg.strings) {
        for (const spec of cfg.strings) {
          if (!code.startsWith(spec.q, i)) continue;
          let j = i + spec.q.length;
          while (j < n) {
            if (spec.double && code.startsWith(spec.q, j) && code.startsWith(spec.q, j + spec.q.length)) {
              j += spec.q.length * 2;
              continue;
            }
            if (spec.esc && code[j] === '\\') {
              j += 2;
              continue;
            }
            if (code.startsWith(spec.q, j)) {
              j += spec.q.length;
              break;
            }
            if (!spec.multi && code[j] === '\n') break;
            j++;
          }
          let cls = 'str';
          if (cfg.keyStrings && keyAhead(code, j)) cls = 'attr';
          spanToken(frag, cls, code.slice(i, j));
          i = j;
          matchedString = true;
          break;
        }
      }
      if (matchedString) continue;

      let m;
      if (cfg.hashColor && code[i] === '#') {
        HASH_COLOR_RE.lastIndex = i;
        m = HASH_COLOR_RE.exec(code);
        if (m && m[0]) {
          spanToken(frag, 'num', m[0]);
          i += m[0].length;
          continue;
        }
      }

      if (cfg.variables && code[i] === '$') {
        VAR_RE.lastIndex = i;
        m = VAR_RE.exec(code);
        if (m && m[0]) {
          spanToken(frag, 'var', m[0]);
          i += m[0].length;
          continue;
        }
      }

      if (cfg.decorators && code[i] === '@') {
        DECORATOR_RE.lastIndex = i;
        m = DECORATOR_RE.exec(code);
        if (m && m[0]) {
          spanToken(frag, 'fn', m[0]);
          i += m[0].length;
          continue;
        }
      }

      NUM_RE.lastIndex = i;
      m = NUM_RE.exec(code);
      if (m && m[0]) {
        spanToken(frag, 'num', m[0]);
        i += m[0].length;
        continue;
      }

      idRe.lastIndex = i;
      m = idRe.exec(code);
      if (m && m[0]) {
        const word = m[0];
        const end = i + word.length;
        const lower = cfg.ignoreCase ? word.toLowerCase() : word;
        let cls = '';
        if (cfg.kw.has(lower)) cls = 'kw';
        else if (cfg.ty.has(lower)) cls = 'type';
        else if (cfg.bi.has(lower)) cls = 'bi';
        else if (cfg.lit.has(lower)) cls = 'lit';
        else if (cfg.keyIdents && (cfg.keyAnywhere || atLineKey(code, i)) && keyAhead(code, end)) cls = 'attr';
        else {
          let k = end;
          while (k < n && (code[k] === ' ' || code[k] === '\t')) k++;
          if (code[k] === '(') cls = 'fn';
        }
        if (cls) spanToken(frag, cls, word);
        else appendText(frag, word);
        i = end;
        continue;
      }

      OP_RE.lastIndex = i;
      m = OP_RE.exec(code);
      if (m && m[0]) {
        spanToken(frag, 'op', m[0]);
        i += m[0].length;
        continue;
      }

      appendText(frag, code[i]);
      i++;
    }
  }

  function highlightHTML(code, frag) {
    let i = 0;
    const n = code.length;
    while (i < n) {
      if (code.startsWith('<!--', i)) {
        const end = code.indexOf('-->', i + 4);
        const j = end < 0 ? n : end + 3;
        spanToken(frag, 'com', code.slice(i, j));
        i = j;
        continue;
      }
      if (code.startsWith('<!', i)) {
        const end = code.indexOf('>', i + 2);
        const j = end < 0 ? n : end + 1;
        spanToken(frag, 'meta', code.slice(i, j));
        i = j;
        continue;
      }
      if (code[i] === '<' && (/[A-Za-z]/.test(code[i + 1] || '') || code[i + 1] === '/')) {
        let j = i + 1;
        if (code[j] === '/') j++;
        const tagRe = /[A-Za-z][\w:-]*/y;
        tagRe.lastIndex = j;
        const tag = tagRe.exec(code);
        if (tag) {
          spanToken(frag, 'op', code.slice(i, j));
          spanToken(frag, 'tag', tag[0]);
          j = tagRe.lastIndex;
          while (j < n && code[j] !== '>') {
            if (/\s/.test(code[j])) {
              let k = j + 1;
              while (k < n && /\s/.test(code[k])) k++;
              appendText(frag, code.slice(j, k));
              j = k;
              continue;
            }
            if (code[j] === '"' || code[j] === "'") {
              const quote = code[j];
              let k = j + 1;
              while (k < n && code[k] !== quote) k++;
              if (k < n) k++;
              spanToken(frag, 'str', code.slice(j, k));
              j = k;
              continue;
            }
            const attrRe = /[A-Za-z_:][\w:.-]*/y;
            attrRe.lastIndex = j;
            const attr = attrRe.exec(code);
            if (attr) {
              spanToken(frag, 'attr', attr[0]);
              j = attrRe.lastIndex;
              continue;
            }
            spanToken(frag, 'op', code[j]);
            j++;
          }
          if (code[j] === '>') {
            spanToken(frag, 'op', '>');
            j++;
          }
          i = j;
          continue;
        }
      }
      const next = code.indexOf('<', i + 1);
      const j = next < 0 ? n : next;
      appendText(frag, code.slice(i, j));
      i = j;
    }
  }

  function highlightDiff(code, frag) {
    const lines = code.split('\n');
    lines.forEach((line, idx) => {
      let cls = '';
      if (/^@@/.test(line) || /^(?:diff|index|\+\+\+|---) /.test(line)) cls = 'meta';
      else if (line.startsWith('+')) cls = 'add';
      else if (line.startsWith('-')) cls = 'del';
      if (cls) spanToken(frag, cls, line);
      else appendText(frag, line);
      if (idx < lines.length - 1) appendText(frag, '\n');
    });
  }

  function highlightCodeInto(el, src, info) {
    const key = String(info || '').toLowerCase();
    const lang = LANG_ALIASES[key] || key;
    const cfg = LANG_DEFS[lang];
    if (!cfg || !src || src.length > 100000) {
      el.textContent = src;
      return false;
    }
    const frag = document.createDocumentFragment();
    if (cfg.custom === 'diff') highlightDiff(src, frag);
    else if (cfg.custom === 'html') highlightHTML(src, frag);
    else highlightGeneric(src, frag, cfg);
    el.replaceChildren(frag);
    return true;
  }
})();
