// theme.js — реестр и менеджер тем web UI (порция 2).
//
// Загружается классическим скриптом в <head> ДО style.css: синхронно
// ставит data-theme/color-scheme, чтобы не было вспышки чужой темы.
// Значения токенов живут в style.css (блоки :root и
// :root[data-theme="light"]); здесь — только реестр режимов и API.
//
// Режимы:
//   auto  — следовать системной теме (prefers-color-scheme), live-подписка;
//   light — светлая (дефолт для новых браузеров с 2026-11-12);
//   dark  — тёмная.
// Добавление темы = запись в THEMES + набор токенов в CSS-блоке темы;
// компоненты и аддоны читают только семантические var(--…).
(function () {
  var STORE_KEY = 'godpack.theme';
  var LEGACY_KEY = 'tgtmux.theme';
  var DEFAULT_MODE = 'light';
  var THEMES = [
    { id: 'auto', label: 'Системная', scheme: null, order: 0 },
    { id: 'light', label: 'Светлая', scheme: 'light', order: 10 },
    { id: 'dark', label: 'Тёмная', scheme: 'dark', order: 20 }
  ];

  function find(id) {
    for (var i = 0; i < THEMES.length; i++) {
      if (THEMES[i].id === id) return THEMES[i];
    }
    return null;
  }

  function readStored() {
    try {
      var v = localStorage.getItem(STORE_KEY);
      if (v) return v;
      v = localStorage.getItem(LEGACY_KEY);
      if (v) return v;
    } catch (e) { /* localStorage может быть недоступен */ }
    return '';
  }

  function systemScheme() {
    try {
      if (window.matchMedia && matchMedia('(prefers-color-scheme: dark)').matches) return 'dark';
    } catch (e) { /* noop */ }
    return 'light';
  }

  function resolve(id) {
    var t = find(id);
    if (t && t.scheme) return t.scheme;
    return systemScheme();
  }

  var currentMode = DEFAULT_MODE;

  function apply(mode, notify) {
    var t = find(mode);
    if (!t) { mode = DEFAULT_MODE; t = find(mode); }
    currentMode = mode;
    var scheme = t.scheme || systemScheme();
    var root = document.documentElement;
    // data-theme — id темы (auto резолвится в схему), data-theme-scheme —
    // схема: внешняя тема наследует базовый набор своей схемы и
    // переопределяет токены блоком :root[data-theme="<id>"]
    // (ревью design 2026-11-12, находка 1/P0).
    var resolvedId = (mode === 'auto') ? scheme : mode;
    root.setAttribute('data-theme', resolvedId);
    root.setAttribute('data-theme-scheme', scheme);
    root.setAttribute('data-theme-mode', mode);
    try { root.style.colorScheme = scheme; } catch (e) { /* noop */ }
    var detail = { id: mode, mode: mode, resolved: scheme, scheme: scheme, label: t.label };
    if (notify) {
      try {
        document.dispatchEvent(new CustomEvent('godpack:themechange', { detail: detail }));
      } catch (e) { /* noop */ }
    }
    return detail;
  }

  function set(id, opts) {
    var t = find(id);
    var mode = t ? t.id : DEFAULT_MODE;
    try {
      localStorage.setItem(STORE_KEY, mode);
      localStorage.removeItem(LEGACY_KEY);
    } catch (e) { /* noop */ }
    return apply(mode, !(opts && opts.silent));
  }

  // auto: реагируем на смену системной темы на лету.
  try {
    if (window.matchMedia) {
      var mq = matchMedia('(prefers-color-scheme: dark)');
      var onSystem = function () { if (currentMode === 'auto') apply('auto', true); };
      if (mq.addEventListener) mq.addEventListener('change', onSystem);
      else if (mq.addListener) mq.addListener(onSystem);
    }
  } catch (e) { /* noop */ }

  // Другие вкладки: применяем сохранённый выбор без записи обратно.
  try {
    window.addEventListener('storage', function (e) {
      if (e.key !== STORE_KEY && e.key !== LEGACY_KEY) return;
      var stored = readStored();
      apply(find(stored) ? stored : DEFAULT_MODE, true);
    });
  } catch (e) { /* noop */ }

  // Первичное применение — синхронно и без события (слушателей ещё нет).
  var initial = readStored();
  apply(find(initial) ? initial : DEFAULT_MODE, false);

  window.godpackTheme = {
    storageKey: STORE_KEY,
    defaultMode: DEFAULT_MODE,
    list: function () {
      return THEMES.map(function (t) {
        return { id: t.id, label: t.label, scheme: t.scheme, order: t.order };
      });
    },
    get: function () {
      var t = find(currentMode) || find(DEFAULT_MODE);
      return {
        id: currentMode,
        mode: currentMode,
        label: t.label,
        resolved: resolve(currentMode),
        scheme: resolve(currentMode)
      };
    },
    resolve: resolve,
    set: set,
    onChange: function (cb) {
      var h = function (e) { cb(e.detail); };
      document.addEventListener('godpack:themechange', h);
      return function () { document.removeEventListener('godpack:themechange', h); };
    }
  };
})();
