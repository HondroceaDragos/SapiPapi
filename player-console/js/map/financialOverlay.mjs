import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
import { createFinancialCard, selectStoreFinancials, selectTeamFinancials } from '../ui/financials.mjs';
import { money, priceText, productKey, teamDisplayName } from '../ui/viewState.mjs';
import { getTeamColor } from '../../../map-renderer/theme.mjs';
import { normalizeTeamName } from '../../../map-renderer/data.mjs';
import { dockCollapse, helpPin } from '../ui/dom.mjs';

export function createFinancialOverlay(canvas, stores, options = {}) {
  const parent = canvas.parentElement, document = canvas.ownerDocument;
  if (!parent || !document?.createElement) return { render() {}, destroy() {}, setSuspended() {},
    setOptions() {}, getOptions: () => ({ showPrices: false, product: null }) };
  const element = (tag, className, attribute) => {
    const node = document.createElement(tag); node.className = className;
    if (attribute) node.setAttribute(attribute, ''); return node;
  };
  const layer = element('div', 'financial-map-layer'); layer.hidden = true; parent.append(layer);
  const dock = element('section', 'financial-map-dock');
  const heading = element('h3', 'financial-map-heading'); heading.textContent = 'House cash · Δ5 ticks';
  const teamsHost = element('div', 'financial-team-list');
  const controls = element('div', 'financial-map-controls');
  const product = element('select', 'financial-product', 'data-price-product'); product.setAttribute('aria-label', 'Product for outpost price chips');
  product.hidden = !(options.financialOptions?.showPrices ?? false);
  const toggle = element('button', 'financial-price-toggle', 'data-price-toggle'); toggle.type = 'button';
  const header = element('div', 'supplier-dock-heading');
  header.append(heading, helpPin('House panel help', [
    ['Cash', 'The large amount is current house cash.'],
    ['Δ5 ticks', 'The difference in cash compared to 5 ticks ago.'],
    ['Missing change', '— means a snapshot needed for the comparison is missing.'],
    ['Bars', 'Cash relative to the richest house.'],
    ['Hover', 'Highlight a house’s outposts on the map.'],
    ['Click', 'Keep the highlight. Click the same house to clear it or another house to switch.'],
  ], { document }));
  controls.append(product, toggle); dock.append(header, teamsHost, controls); layer.append(dock);
  dockCollapse(dock, header, [teamsHost, controls], { label: 'Houses', attribute: 'data-team-collapse', document,
    onChange: collapsed => { if (collapsed) clearTeamHover(); } });
  const hover = element('div', 'financial-hover', 'data-financial-hover'); hover.hidden = true;
  const hoverPrice = element('span', 'store-price-chip hover-price-chip', 'data-hover-price');
  const cardHost = element('div', 'financial-hover-card');
  hover.append(hoverPrice, cardHost); layer.append(hover);
  const card = createFinancialCard(cardHost), chips = new Map(), rows = new Map();
  let projection = null, state = {}, interaction = {}, visible = true, destroyed = false, suspended = false;
  let showPrices = options.financialOptions?.showPrices ?? false, chosenProduct = options.financialOptions?.product ?? null;
  let hoveredName = null, dismissedName = null, pointerInCard = false, closeTimer = null, cardSignature = null, productSignature = null;
  const changed = () => options.onFinancialOptionsChange?.({ showPrices, product: chosenProduct });
  function clearTeamHover(name) {
    if (!destroyed && interaction.hover?.kind === 'team' && (name == null || interaction.hover.name === name)) {
      options.onTeamHoverChange?.(null);
    }
  }
  const close = () => { clearTimeout(closeTimer); closeTimer = null; hoveredName = null; pointerInCard = false; hover.hidden = true; card.clear(); cardSignature = null; };
  const scheduleClose = () => {
    if (closeTimer != null || pointerInCard) return;
    closeTimer = setTimeout(() => { closeTimer = null; if (!pointerInCard && interaction.hover?.kind !== 'store') close(); }, 160);
  };
  const storePriceText = summary => {
    const price = summary.pricing?.find(item => productKey(item) === chosenProduct)?.price;
    return priceText(price, { known: summary.pricing != null });
  };
  function update() {
    if (destroyed) return;
    toggle.textContent = 'Prices'; toggle.setAttribute('aria-pressed', String(showPrices));
    toggle.setAttribute('aria-label', 'Show outpost prices'); product.hidden = !showPrices || state.phase !== 'PLAYING';
    layer.hidden = !projection || !visible || state.phase !== 'PLAYING' || canvas.clientWidth <= 0 || canvas.clientHeight <= 0;
    if (layer.hidden) { close(); clearTeamHover(); return; }
    const rect = canvas.getBoundingClientRect(), host = parent.getBoundingClientRect();
    layer.style.left = rect.left - host.left - (parent.clientLeft ?? 0) + 'px';
    layer.style.top = rect.top - host.top - (parent.clientTop ?? 0) + 'px';
    layer.style.width = canvas.clientWidth + 'px'; layer.style.height = canvas.clientHeight + 'px';
    const live = { myStores: [], contracts: [], suppliers: [], storesByName: {}, zonesByName: {}, ...state };
    const summaries = stores.map(marker => selectStoreFinancials(live, marker, live.storeDetailsById?.[live.storesByName?.[marker.name]?.id] ?? {}));
    const products = new Map();
    for (const summary of summaries) for (const item of summary.pricing ?? []) products.set(productKey(item), item);
    if (!chosenProduct && products.size) { chosenProduct = products.keys().next().value; changed(); }
    const keys = [...new Set([...products.keys(), ...(chosenProduct ? [chosenProduct] : [])])].sort();
    const signature = JSON.stringify(keys);
    if (signature !== productSignature) {
      product.replaceChildren(...(keys.length ? keys : ['']).map(key => {
        const option = element('option', ''); option.value = key;
        option.textContent = key ? productLabel(key.split('/')[0]).toLowerCase() : 'Unavailable'; return option;
      })); productSignature = signature;
    }
    product.value = chosenProduct ?? ''; product.disabled = !keys.length;
    for (let i = 0; i < stores.length; i++) {
      const marker = stores[i], summary = summaries[i], point = projection.project([marker.lng, marker.lat]);
      let chip = chips.get(marker.name);
      if (!chip) { chip = element('span', 'store-price-chip'); chip.setAttribute('data-store-price', marker.name); layer.append(chip); chips.set(marker.name, chip); }
      chip.textContent = storePriceText(summary); chip.title = worldLabel(marker.name) + ' · ' + (productLabel(chosenProduct?.split('/')[0]) ?? 'Price') + ' · ' + chip.textContent + ' / unit';
      const width = Math.max(30, chip.textContent.length * 6 + 12);
      const x = point.x + 24 + width > canvas.clientWidth - 8 ? point.x - 24 - width : point.x + 24;
      chip.style.left = Math.max(8, Math.min(canvas.clientWidth - width - 8, x)) + 'px';
      chip.style.top = Math.max(10, Math.min(canvas.clientHeight - 10, point.y)) + 'px';
      chip.hidden = !showPrices || point.x < 0 || point.x > canvas.clientWidth || point.y < 0 || point.y > canvas.clientHeight;
    }
    const teams = live.teamFinancials ?? selectTeamFinancials(live);
    const remaining = new Set(teams.map(team => team.teamName));
    for (const [name, row] of rows) if (!remaining.has(name)) { row.remove(); rows.delete(name); }
    const maximum = Math.max(0, ...teams.map(team => Number.isFinite(team.balance) ? team.balance : 0));
    for (const team of teams) {
      let row = rows.get(team.teamName);
      if (!row) {
        row = element('div', 'financial-team-row'); row.setAttribute('data-team-cash', team.teamName);
        row.setAttribute('role', 'button'); row.setAttribute('tabindex', '0'); row.style.cursor = 'pointer';
        row.addEventListener('pointerenter', () => {
          if (!destroyed && !layer.hidden && !suspended && !interaction.selectedTeamName) options.onTeamHoverChange?.({ kind: 'team', name: team.teamName });
        });
        row.addEventListener('pointerleave', () => clearTeamHover(team.teamName));
        row.addEventListener('click', () => {
          if (!destroyed && !layer.hidden && !suspended) options.onTeamSelectionChange?.(interaction.selectedTeamName === team.teamName ? null : team.teamName);
        });
        row.addEventListener('keydown', event => {
          if (event.key !== 'Enter' && event.key !== ' ') return;
          event.preventDefault(); if (!event.repeat) row.click();
        });
        row.append(element('span', 'financial-team-name'), element('strong', 'financial-team-cash'),
          element('span', 'financial-team-delta'), element('span', 'financial-team-bar'));
        teamsHost.append(row); rows.set(team.teamName, row);
      }
      const color = getTeamColor(team.teamName, { state });
      row.setAttribute('aria-pressed', String(interaction.selectedTeamName === team.teamName));
      row.style.setProperty?.('--financial-team-color', color);
      const label = teamDisplayName(state, team.teamName);
      row.querySelector('.financial-team-name').textContent = label === team.teamName ? normalizeTeamName(label) : label;
      row.querySelector('.financial-team-cash').textContent = money(team.balance);
      const delta = row.querySelector('.financial-team-delta');
      delta.textContent = 'Δ5 ' + (Number.isFinite(team.cashDelta) ? (team.cashDelta < 0 ? '−' : team.cashDelta > 0 ? '+' : '') + money(Math.abs(team.cashDelta)) : '—');
      delta.classList.toggle('is-negative', team.cashDelta < 0);
      delta.title = 'Cash change over ' + (team.windowTicks ?? 5) + ' observed ticks';
      row.querySelector('.financial-team-bar').style.width = (maximum && Number.isFinite(team.balance) ? Math.max(0, team.balance) / maximum * 100 : 0) + '%';
    }
    const nextName = interaction.hover?.kind === 'store' ? interaction.hover.name : null;
    if (nextName !== dismissedName) dismissedName = null;
    if (!suspended && nextName && nextName !== dismissedName && stores.some(marker => marker.name === nextName)) {
      clearTimeout(closeTimer); closeTimer = null; hoveredName = nextName;
    } else if (!nextName && hoveredName) scheduleClose();
    if (suspended || !hoveredName || dismissedName === hoveredName) { hover.hidden = true; return; }
    const index = stores.findIndex(marker => marker.name === hoveredName);
    if (index < 0) { close(); return; }
    const marker = stores[index], summary = summaries[index], point = projection.project([marker.lng, marker.lat]);
    if (point.x < 0 || point.x > canvas.clientWidth || point.y < 0 || point.y > canvas.clientHeight) { close(); return; }
    hover.hidden = false; hoverPrice.textContent = storePriceText(summary);
    hoverPrice.title = (chosenProduct ?? 'Price') + ' / unit';
    const nextSignature = JSON.stringify([summary, chosenProduct]);
    if (nextSignature !== cardSignature) {
      card.render(live, marker, live.storeDetailsById?.[summary.id] ?? {}); cardSignature = nextSignature;
    }
    const width = Math.min(410, canvas.clientWidth - 24);
    hover.style.width = width + 'px'; hover.style.maxHeight = canvas.clientHeight - 24 + 'px';
    const height = hover.getBoundingClientRect().height || Math.min(310, canvas.clientHeight - 24);
    hover.style.left = Math.max(12, Math.min(canvas.clientWidth - width - 12, point.x + 24)) + 'px';
    hover.style.top = Math.max(12, Math.min(canvas.clientHeight - height - 12, point.y + 28)) + 'px';
  }
  const toggleClick = () => { showPrices = !showPrices; changed(); update(); };
  const productChange = () => { chosenProduct = product.value || null; changed(); update(); };
  const enter = () => { pointerInCard = true; clearTimeout(closeTimer); closeTimer = null; };
  const leave = () => { pointerInCard = false; scheduleClose(); };
  const escape = event => {
    if (event.key !== 'Escape' || hover.hidden) return;
    dismissedName = hoveredName; close(); event.preventDefault();
  };
  toggle.addEventListener('click', toggleClick); product.addEventListener('change', productChange);
  hover.addEventListener('pointerenter', enter); hover.addEventListener('pointerleave', leave); parent.addEventListener('keydown', escape);
  return {
    render(nextProjection, nextState, storesVisible = true, nextInteraction = {}) {
      projection = nextProjection; state = nextState ?? {}; visible = storesVisible; interaction = nextInteraction; update();
    },
    getOptions: () => ({ showPrices, product: chosenProduct }),
    getControls: () => ({ product, toggle, container: controls }),
    setOptions(next) { if (typeof next.showPrices === 'boolean') showPrices = next.showPrices; if ('product' in next) chosenProduct = next.product; changed(); update(); },
    setSuspended(value) { if (value === suspended) return; suspended = value; if (value) { dismissedName = interaction.hover?.name ?? hoveredName; close(); } update(); },
    destroy() {
      if (destroyed) return; destroyed = true; close();
      toggle.removeEventListener('click', toggleClick); product.removeEventListener('change', productChange);
      hover.removeEventListener('pointerenter', enter); hover.removeEventListener('pointerleave', leave); parent.removeEventListener('keydown', escape);
      layer.remove(); chips.clear(); rows.clear();
    },
  };
}
