// Hello — пример дискового аддона (docs/addons.md). Скопируй каталог в
// ~/.godpack-addons/hello/ и обнови web UI: панель появится в «Обзоре».
//
// Данные берём из пина in.sessions.snapshot (api.state): при подписке шина
// присылает snapshot, дальше — delta. Настройка greeting приходит из формы
// настроек аддона (api.settings).
'use strict';

export function mount(el, api) {
  const line = document.createElement('div');
  line.textContent = 'ожидаю снимок флота…';
  el.appendChild(line);

  let greeting = '';
  api.settings('hello').then((data) => {
    greeting = (data.values && data.values.greeting) || '';
  }).catch(() => { /* настроек ещё нет */ });

  const off = api.state('in.sessions.snapshot', (snap) => {
    const sessions = (snap && snap.sessions) || [];
    const working = sessions.filter((s) => s.state === 'working').length;
    const prefix = greeting ? `${greeting}: ` : '';
    line.textContent = `${prefix}сессий: ${sessions.length} · работают: ${working}`;
  });

  return () => off(); // cleanup обязателен
}
