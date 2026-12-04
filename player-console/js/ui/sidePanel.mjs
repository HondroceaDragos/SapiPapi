import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
import { node, button, helpPin } from './dom.mjs';
import { money, priceText, teamLabel } from './viewState.mjs';
import { createSpectatorAuction } from './auction.mjs';

export const isSpectator = state => String(state.team ?? '').toLowerCase() === 'spectator';

export function createSidePanel(side, grid) {
  const header = node('div', 'side-panel-header'), title = node('strong', '', 'House controls');
  const toggle = button('›', () => { collapsed = !collapsed; update(); }, 'side-collapse');
  toggle.setAttribute('data-side-collapse', '');
  header.append(title, toggle);
  const resize = node('div', 'side-resize'); resize.tabIndex = 0;
  resize.setAttribute('role', 'separator'); resize.setAttribute('aria-orientation', 'vertical'); resize.setAttribute('aria-label', 'Resize right panel');
  side.append(header, resize);
  let collapsed = false, width = 600, drag = null;
  const desktop = () => globalThis.matchMedia?.('(min-width: 881px)').matches ?? true;
  const maximum = () => Math.max(340, Math.min(900, (grid.clientWidth || 1200) - 320));
  const update = () => {
    side.classList.toggle('is-collapsed', collapsed); grid.classList.toggle('side-collapsed', collapsed);
    grid.style.setProperty?.('--side-width', width + 'px');
    toggle.textContent = collapsed ? '‹' : '›';
    toggle.setAttribute('aria-label', collapsed ? 'Expand right panel' : 'Collapse right panel');
    toggle.setAttribute('aria-expanded', String(!collapsed));
    resize.setAttribute('aria-valuemin', '340'); resize.setAttribute('aria-valuemax', String(maximum())); resize.setAttribute('aria-valuenow', String(Math.round(width)));
    resize.hidden = collapsed;
  };
  const setWidth = next => { width = Math.max(340, Math.min(maximum(), next)); update(); };
  const start = event => {
    if (event.button !== 0 || collapsed || !desktop()) return;
    drag = { x: event.clientX, width }; resize.setPointerCapture?.(event.pointerId);
    grid.classList.add('is-resizing'); event.preventDefault();
  };
  const move = event => { if (drag) setWidth(drag.width + drag.x - event.clientX); };
  const stop = () => { drag = null; grid.classList.remove('is-resizing'); };
  const key = event => {
    if (!desktop()) return;
    if (event.key === 'ArrowLeft') setWidth(width + 20);
    else if (event.key === 'ArrowRight') setWidth(width - 20);
    else if (event.key === 'Home') setWidth(340);
    else if (event.key === 'End') setWidth(maximum());
    else return;
    event.preventDefault();
  };
  resize.addEventListener('pointerdown', start); resize.addEventListener('keydown', key);
  side.ownerDocument.addEventListener('pointermove', move); side.ownerDocument.addEventListener('pointerup', stop); side.ownerDocument.addEventListener('pointercancel', stop);
  update();
  return {
    render(state) { title.textContent = isSpectator(state) ? state.phase === 'AUCTION' ? 'Auction watch' : 'House explorer' : 'House controls'; },
    expand() { collapsed = false; update(); },
    destroy() {
      stop(); resize.removeEventListener('pointerdown', start); resize.removeEventListener('keydown', key);
      side.ownerDocument.removeEventListener('pointermove', move); side.ownerDocument.removeEventListener('pointerup', stop); side.ownerDocument.removeEventListener('pointercancel', stop);
      header.remove(); resize.remove();
    },
  };
}

export function createSpectatorPanel(host, onStore = () => {}) {
  const auctionHost = node('section'); auctionHost.hidden = true;
  const auction = createSpectatorAuction(auctionHost);
  const heading = node('div', 'chart-toolbar'), selector = node('select');
  selector.setAttribute('data-spectator-team', ''); selector.setAttribute('aria-label', 'Explore house');
  heading.append(node('h2', '', 'Houses'), helpPin('House explorer help', 'Select any house to inspect its cash, net worth, sales, outpost ratings, stock and prices. Open an outpost for full details. Drill pins show active deliveries to that house.'));
  const summary = node('div', 'spectator-metrics'), suppliers = node('div', 'spectator-suppliers'), stores = node('div', 'spectator-stores');
  const empty = node('p', 'muted', 'Waiting for houses.');
  host.replaceChildren(auctionHost, heading, selector, summary, suppliers, stores, empty);
  let state, details, signature, storeSignature;
  const rows = new Map();
  function update() {
    if (!state) return;
    const selected = selector.value;
    const board = state.leaderboard ?? [], entry = board.find(team => team.teamName === selected);
    const owned = Object.entries(state.storesByName ?? {}).filter(([, store]) => store.owner === selected);
    const ratings = owned.map(([, store]) => store.rating).filter(Number.isFinite);
    const average = ratings.length ? (ratings.reduce((sum, value) => sum + value, 0) / ratings.length).toFixed(2) + ' / 5' : 'Unavailable';
    summary.replaceChildren(...[['Cash', money(entry?.balance)], ['Net worth', money(entry?.score)], ['Sales revenue', money(entry?.totalRevenue)],
      ['Rank', entry ? String(board.indexOf(entry) + 1) : 'Unavailable'], ['Outposts', String(owned.length)], ['Avg. rating', average]].map(([label, value]) => {
      const metric = node('div', 'metric'); metric.append(node('span', 'metric-label', label), node('strong', '', value)); return metric;
    }));
    const activeSuppliers = (state.suppliers ?? []).filter(supplier => supplier.activeTeams?.includes(selected));
    suppliers.textContent = activeSuppliers.length ? 'Supplying this house: ' + activeSuppliers.map(supplier => worldLabel(supplier.name)).join(', ') : '';
    const storeRows = owned.map(([name, live]) => {
      const cached = details?.get(live.id), fetched = cached?.owner === selected ? cached : {};
      const store = { ...fetched, ...live, name };
      const inventory = fetched.inventory;
      const used = Number.isFinite(fetched.usedShelfSpace) ? fetched.usedShelfSpace : Array.isArray(inventory) ? inventory.reduce((sum, item) => sum + item.quantity, 0) : null;
      const stock = Number.isFinite(used) && Number.isFinite(fetched.shelfCapacity) && fetched.shelfCapacity > 0
        ? Math.round(Math.min(1, used / fetched.shelfCapacity) * 100) + '%' : 'Unavailable';
      let view = rows.get(name);
      if (!view) {
        const row = node('article', 'spectator-store'), facts = node('p', 'small'), sales = node('p', 'small muted'), prices = node('div', 'spectator-prices');
        const open = button('', () => onStore(view.store), 'spectator-store-open');
        row.append(open, facts, sales, prices); view = { row, open, facts, sales, prices, store }; rows.set(name, view);
      }
      view.store = store; view.row.setAttribute('data-spectator-store-row', live.id); view.open.setAttribute('data-spectator-store', live.id);
      view.open.textContent = worldLabel(name) + ' ↗';
      view.facts.textContent = 'Rating ' + (Number.isFinite(live.rating) ? live.rating.toFixed(2) + ' / 5' : 'Unavailable') + ' · Stock ' + stock;
      view.sales.textContent = 'Sales · 5 ticks ' + money(store.financials?.recentRevenue);
      view.prices.replaceChildren(...(store.pricing ?? []).map(price => node('span', '', productLabel(price.productCategory).toLowerCase() + ' ' + priceText(price.price))));
      if (!store.pricing?.length) view.prices.append(node('span', 'muted', priceText(null, { known: store.pricing != null })));
      return view.row;
    });
    const nextStoreSignature = JSON.stringify(owned.map(([name]) => name));
    if (storeSignature !== nextStoreSignature) {
      stores.replaceChildren(...storeRows);
      if (selected && !owned.length) stores.append(node('p', 'muted', 'This house has no outposts yet.'));
      storeSignature = nextStoreSignature;
    }
    const existing = new Set(Object.keys(state.storesByName ?? {}));
    for (const name of rows.keys()) if (!existing.has(name)) rows.delete(name);
  }
  selector.addEventListener('change', update);
  return { render(next, storeDetails = new Map()) {
    state = next; details = storeDetails;
    auction.render(state);
    const names = [...new Set([...(state.leaderboard ?? []).map(team => team.teamName), ...Object.values(state.storesByName ?? {}).map(store => store.owner), ...Object.keys(state.teamDisplayNames ?? {})].filter(name => name && name.toLowerCase() !== 'spectator'))];
    const nextSignature = JSON.stringify(names.map(name => [name, teamLabel(state, name)]));
    if (signature !== nextSignature) {
      const selected = selector.value; selector.replaceChildren(...names.map(name => { const option = node('option', '', teamLabel(state, name)); option.value = name; return option; }));
      selector.value = names.includes(selected) ? selected : names[0] ?? ''; signature = nextSignature;
    }
    selector.hidden = !names.length; empty.hidden = !!names.length; summary.hidden = !names.length; update();
  } };
}
