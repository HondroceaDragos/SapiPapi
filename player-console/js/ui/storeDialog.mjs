import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
import { selectStoreDetails } from '../state.mjs';
import { storeAttention, teamLabel } from './viewState.mjs';
import { createManagementWorkspace } from './management.mjs';
import { createFinancialCard } from './financials.mjs';
import { node } from './dom.mjs';

const escape = value => String(value ?? '—').replace(/[&<>"']/g,
  c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
const table = (headers, rows) => `<div class="table-scroll"><table><thead><tr>${headers.map(h => `<th>${escape(h)}</th>`).join('')}</tr></thead><tbody>${rows.map(row => `<tr>${row.map(cell => `<td>${escape(cell)}</td>`).join('')}</tr>`).join('')}</tbody></table></div>`;

export function createStoreDialog(dialog, getState, api, { onManage, onChange = () => {} } = {}) {
  const title = dialog.querySelector('[data-store-title]');
  const body = dialog.querySelector('[data-store-body]');
  const close = dialog.querySelector('[data-store-close]');
  const retry = dialog.querySelector('[data-store-retry]');
  const manage = dialog.querySelector('[data-store-manage]');
  const actions = dialog.querySelector('[data-store-actions]');
  const financialHost = node('div', 'store-financial-card');
  const financialCard = createFinancialCard(financialHost);
  const workspace = actions && api.setPrice && api.cancelContract
    ? createManagementWorkspace(actions, getState, api, { popup: true, onChange: () => { refresh(); onChange(); } }) : null;
  let selected = null, fetched = {}, error = '', loading = false;
  let version = 0, pendingVersion = null;

  function render() {
    if (!selected || !dialog.open) return;
    const s = getState(), store = selectStoreDetails(s, selected, fetched);
    const interactive = workspace && s.phase === 'PLAYING' && !!s.team && store.owner === s.team
      && s.myStores.some(st => st.storeId === store.id);
    const attention = s.team && store.owner === s.team
      ? storeAttention(s, { storeId: store.id, inventory: store.inventory }, { pricing: store.pricing }).join(' ') : '';
    title.textContent = worldLabel(store.name);
    if (manage) manage.hidden = !onManage || getState().phase !== 'PLAYING' || store.owner !== getState().team;
    retry.hidden = !error;
    const rating = typeof store.rating === 'number' ? store.rating.toFixed(1) + ' / 5' : 'Unavailable';
    const zones = store.zones.map(z => `${escape(worldLabel(z.name))}${z.population == null ? '' : ` <span class="muted">(population ${escape(z.population)})</span>`}`).join('<br>');
    body.innerHTML = `
      ${attention ? '<p class="store-attention" data-store-attention>' + escape(attention) + '</p>' : ''}
      <dl class="store-facts">
        <dt>Tribal territory</dt><dd>${zones || '—'}</dd>
        <dt>Owner</dt><dd>${escape(teamLabel(s, store.owner))}</dd>
        <dt>Rating</dt><dd>${escape(rating)}</dd>
        <dt>Storage capacity</dt><dd>${escape(store.shelfCapacity)}</dd>
        <dt>Spice in storage</dt><dd>${escape(store.usedShelfSpace)} / ${escape(store.shelfCapacity)}</dd>
        <dt>Outpost ID</dt><dd>${escape(store.id)}</dd>
      </dl>
      ${loading ? '<p class="muted" role="status">Loading outpost details…</p>' : ''}
      ${error ? `<p class="err" role="status">${escape(error)}</p>` : ''}
      <section><h3>Spice in storage</h3>${store.inventory == null
        ? '<p class="muted">' + (loading ? 'Loading…' : 'Unavailable') + '</p>'
        : store.inventory.length ? table(['Product', 'Quantity'], store.inventory.map(i => [productLabel(i.productCategory), i.quantity]))
          : '<p class="muted">No spice in storage.</p>'}</section>
      ${interactive ? '' : `
      <section><h3>Drills &amp; contracts</h3>${store.contracts == null
        ? '<p class="muted">Contracts are visible for your house’s outposts.</p>'
        : store.contracts.length ? table(['Drill', 'Goods', 'Qty / tick', 'Cost / unit', 'Ticks', 'Status'], store.contracts.map(c => [
          worldLabel(c.supplierName), c.supplier ? productLabel(c.supplier.productCategory) : '—',
          c.quantityPerTick, '$' + c.offeredPrice, c.startTick == null ? c.durationTicks + ' (queued)' : c.startTick + '–' + c.endTick, c.status,
        ])) : '<p class="muted">No active or queued contracts.</p>'}</section>`}`;
    body.append(financialHost);
    financialCard.render(s, selected, fetched, { showPrices: !interactive, loading });
    workspace?.render(interactive ? store.id : null, store, { loading });
  }

  async function refresh({ quiet = true } = {}) {
    if (!selected || !dialog.open || pendingVersion === version) return;
    const id = getState().storesByName[selected.name]?.id;
    if (id == null) { render(); return; }
    const requestVersion = version;
    pendingVersion = requestVersion;
    loading = fetched.id == null;
    render();
    try {
      const result = await api.store(id, { quiet });
      if (requestVersion !== version) return;
      fetched = result;
      error = '';
    } catch (e) {
      if (requestVersion !== version) return;
      error = e?.data?.error || `Could not load outpost details${e?.status ? ' (HTTP ' + e.status + ')' : ''}.`;
    } finally {
      if (requestVersion === version) { pendingVersion = null; loading = false; render(); }
    }
  }

  async function open(marker) {
    version++; selected = marker; fetched = {}; error = '';
    if (!dialog.open) dialog.showModal();
    render();
    await refresh({ quiet: false });
  }

  manage?.addEventListener('click', () => {
    if (!selected || getState().phase !== 'PLAYING') return;
    const store = selectStoreDetails(getState(), selected, fetched);
    if (store.owner !== getState().team) return;
    dialog.close(); onManage?.(store.id);
  });
  close.addEventListener('click', () => dialog.close());
  retry.addEventListener('click', () => refresh({ quiet: false }));
  dialog.addEventListener('close', () => {
    // Native close events are queued; a store may already have reopened the dialog.
    if (!dialog.open) { version++; selected = null; financialCard.clear(); }
  });
  dialog.addEventListener('click', e => {
    if (e.target !== dialog) return;
    const r = dialog.getBoundingClientRect();
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) dialog.close();
  });
  return { open, render, refresh, reset() {
    version++; selected = null; fetched = {}; error = ''; loading = false; pendingVersion = null;
    financialCard.clear();
    workspace?.reset(); if (actions) actions.hidden = true;
    if (dialog.open) dialog.close();
  } };
}
