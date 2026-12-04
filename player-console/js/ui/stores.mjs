import { worldLabel } from '../../../map-renderer/story.mjs';
import { ownedStores, storeAttention } from './viewState.mjs';
import { node, button } from './dom.mjs';
const lists = new WeakMap();
export function renderStores(el, s, onSelect, selectedId, details = new Map()) {
  el.hidden = s.phase !== 'PLAYING'; if (el.hidden) return;
  let view = lists.get(el);
  if (!view) { const title = node('h3', '', 'Your outposts'), summary = node('p', 'muted'), list = node('div', 'owned-list'); view = { summary, list, rows: new Map() }; el.replaceChildren(title, summary, list); lists.set(el, view); }
  const stores = ownedStores(s);
  view.summary.textContent = stores.length + ' owned · Select an outpost to manage it';
  const ids = new Set();
  for (const st of stores) {
    ids.add(st.storeId); let row = view.rows.get(st.storeId);
    if (!row) {
      const b = button('', () => onSelect(st.storeId), 'store-choice'), name = node('strong'), facts = node('span', 'muted');
      const hint = node('span', 'store-hint', '!'), description = node('span');
      hint.setAttribute('aria-hidden', 'true'); description.hidden = true; description.id = 'store-' + st.storeId + '-attention';
      b.append(name, facts, hint, description); row = { b, name, facts, hint, description }; view.rows.set(st.storeId, row); view.list.append(b);
    }
    row.name.textContent = worldLabel(st.storeName); row.facts.textContent = '★ ' + (st.rating?.toFixed(1) ?? 'Unavailable') + ' · ' + st.usedShelfSpace + ' / ' + st.shelfCapacity + ' units';
    row.b.classList.toggle('active', st.storeId === selectedId); row.b.setAttribute('aria-pressed', String(st.storeId === selectedId));
    const attention = storeAttention(s, st, details.get(st.storeId)).join(' ');
    row.hint.hidden = !attention; row.b.classList.toggle('has-hint', !!attention);
    if (row.description.textContent !== attention) row.description.textContent = attention;
    if (attention) {
      if (row.b.getAttribute('title') !== attention) row.b.setAttribute('title', attention);
      row.b.setAttribute('aria-describedby', row.description.id);
    } else { row.b.removeAttribute('title'); row.b.removeAttribute('aria-describedby'); }
  }
  for (const [id, row] of view.rows) if (!ids.has(id)) { row.b.remove(); view.rows.delete(id); }
  if (!stores.length) view.summary.textContent = 'You have no outposts to manage. Watch the live game status above.';
}
