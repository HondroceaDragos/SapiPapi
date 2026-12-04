// Bounded newest-first log; request credentials are redacted by api.mjs.
const entries = [];
const listeners = new Set();
export function addEntry(entry) { entries.unshift(entry); entries.length = Math.min(entries.length, 200); listeners.forEach(fn => fn(entries)); }
export function onLog(fn) { listeners.add(fn); fn(entries); return () => listeners.delete(fn); }
export function renderLog(el, list) {
  const rows = list.map(e => {
    const row = document.createElement('div');
    row.className = 'le ' + (e.status == null ? 'pending' : e.ok ? 'ok' : 'err');
    row.textContent = e.method + ' ' + e.path + ' ' + (e.body ?? '') + ' ' + (e.status == null ? '…' : '→ ' + e.status + ' ' + (e.response ?? ''));
    return row;
  });
  el.replaceChildren(...rows);
}
