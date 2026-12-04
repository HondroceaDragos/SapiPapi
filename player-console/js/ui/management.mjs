import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
import { node, button, status, field, numberInput, errorMessage, helpPin } from './dom.mjs';
import { ownedStores, selectedOwnedStore, storeProducts, storeAttention, productKey, wholeNumber, money, priceText, INPUT_LIMITS } from './viewState.mjs';
import { selectStoreDetails } from '../state.mjs';
import { updateSupplyPreview, createSupplySubmission } from './supply.mjs';

export function createManagementWorkspace(el, getState, api, { onChange = () => {}, popup = false } = {}) {
  const views = new Map(); let selected = null;
  const canAct = id => getState().phase === 'PLAYING' && ownedStores(getState()).some(st => st.storeId === id);
  function makeView(id) {
    const root = node('div', 'store-workspace'), head = node('header', 'detail-head');
    const title = node('h2'), facts = node('p', 'muted'), heading = node('div', 'store-heading'), attention = node('p', 'store-attention');
    attention.setAttribute('data-store-attention', ''); heading.append(title, attention);
    head.append(node('span', 'eyebrow', 'Selected outpost · Yours'), heading, facts);
    const navigation = node('nav', 'workspace-nav'); navigation.setAttribute('aria-label', 'Outpost management sections');
    const stock = node('section', 'detail-body stock-prices'), supply = node('section', 'detail-body'), contracts = node('section', 'detail-body');
    const panels = [stock, supply, contracts], sectionButtons = [], sectionHeadings = [];
    const setCurrentSection = i => sectionButtons.forEach((b, j) => {
      b.classList.toggle('active', i === j);
      if (i === j) b.setAttribute('aria-current', 'location'); else b.removeAttribute('aria-current');
    });
    const goToSection = i => {
      setCurrentSection(i);
      panels[i].scrollIntoView({ block: 'start', behavior: globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
      sectionHeadings[i].focus({ preventScroll: true });
    };
    ['Stock & prices', 'Order supply', 'Contracts'].forEach((label, i) => {
      const b = button(label, () => goToSection(i), 'tab'); b.tabIndex = 0;
      const heading = node('h3', 'section-label', label); heading.tabIndex = -1;
      panels[i].id = (popup ? 'popup-store-' : 'store-') + id + '-section-' + i; heading.id = panels[i].id + '-heading';
      panels[i].setAttribute('aria-labelledby', heading.id); b.setAttribute('aria-controls', panels[i].id);
      panels[i].append(heading); sectionHeadings.push(heading);
      sectionButtons.push(b); navigation.append(b);
    });
    root.append(...(popup ? [stock, contracts] : [head, navigation, ...panels])); setCurrentSection(0);
    const productRows = new Map(), products = node('div', 'price-groups'), productGrid = node('div', 'price-grid');
    products.append(productGrid);
    const priceFeedback = status(); priceFeedback.setAttribute('data-price-feedback', '');
    let pricesPending = false;
    function updatePrices() {
      const changes = [...productRows.values()].map(row => ({ row, value: wholeNumber(row.input.value, 0, INPUT_LIMITS.money) }))
        .filter(({ row, value }) => row.dirty && (value !== row.currentPrice || (value == null && row.input.value.trim() !== '')));
      savePrices.disabled = pricesPending || !canAct(id) || !changes.length || changes.some(({ row, value }) => !row.priceKnown || value == null);
      return changes;
    }
    const savePrices = button('Save all prices', async () => {
      const changes = updatePrices(); if (savePrices.disabled) return;
      pricesPending = true; updatePrices(); priceFeedback.textContent = 'Saving prices…';
      const results = await Promise.allSettled(changes.map(async ({ row, value }) => {
        row.pending = true; row.feedback.textContent = '';
        try {
          await api.setPrice(id, row.productCategory, row.qualityTier, value);
          row.savedPrice = value; row.currentPrice = value; row.priceKnown = true;
          row.dirty = wholeNumber(row.input.value) !== value;
          row.configured.textContent = 'Now ' + money(value); row.configured.title = 'Current price ' + money(value) + ' / unit'; row.configured.className = 'small muted';
        } catch (e) {
          row.feedback.textContent = errorMessage(e); throw e;
        } finally { row.pending = false; }
      }));
      const saved = results.filter(result => result.status === 'fulfilled').length;
      const errors = results.flatMap((result, i) => result.status === 'rejected'
        ? [changes[i].row.productCategory + ': ' + errorMessage(result.reason)] : []);
      priceFeedback.textContent = (saved ? 'Saved ' + saved + (saved === 1 ? ' price.' : ' prices.') : '') + (errors.length ? ' ' + errors.join(' ') : '');
      pricesPending = false; updatePrices(); if (saved) onChange();
    }, 'primary wide'); savePrices.setAttribute('data-price-save', '');
    stock.append(products, savePrices, priceFeedback);
    if (!popup) stock.append(button('Order supply for this outpost →', () => goToSection(1), 'primary wide'));
    const supplier = node('select'); supplier.setAttribute('data-supply-supplier', '');
    const supplierInfo = node('p', 'muted'), qty = numberInput(10, 1, INPUT_LIMITS.quantityPerTick), price = numberInput('', 1, INPUT_LIMITS.money), duration = numberInput(20, 1, INPUT_LIMITS.durationTicks);
    const capacity = node('section', 'supplier-capacity'), capacityGrid = node('dl'), capacityValues = {};
    for (const [key, label] of [['total', 'Total'], ['used', 'Used'], ['available', 'Available']]) {
      const value = node('dd'), cell = node('div'); value.setAttribute('data-supplier-capacity', key);
      cell.append(node('dt', '', label), value); capacityGrid.append(cell); capacityValues[key] = value;
    }
    capacity.append(node('span', 'eyebrow', 'Drill capacity · units per tick'), capacityGrid);
    qty.setAttribute('data-supply-qty', ''); price.setAttribute('data-supply-price', ''); duration.setAttribute('data-supply-duration', '');
    const cost = node('div', 'cost-card'); cost.setAttribute('data-supply-cost', '');
    const warning = status(), supplyFeedback = status(); let offerInitialized = false, offerEdited = false;
    const currentSupplier = () => getState().suppliers.find(su => String(su.id) === supplier.value);
    function updateSupply() {
      const s = getState(), st = s.myStores.find(st => st.storeId === id), su = currentSupplier();
      const { check, capacity } = updateSupplyPreview(cost, warning, { quantity: qty.value, price: price.value,
        duration: duration.value, balance: s.balance, supplier: su, store: st });
      for (const [key, value] of Object.entries(capacity)) capacityValues[key].textContent = value ?? 'Unavailable';
      supplierInfo.textContent = su ? productLabel(su.productCategory) + ' · Listed ' + money(su.pricePerUnit) + ' / unit' : 'Drill availability is not loaded.';
      sign.disabled = submission.pending || !canAct(id) || !su || !check.valid;
      return { check, supplier: su, store: st };
    }
    const submission = createSupplySubmission({ update: updateSupply, feedback: supplyFeedback,
      signContract: contract => api.signContract(contract), onChange });
    const sign = submission.button;
    price.addEventListener('input', () => { offerEdited = true; });
    function initializeOffer() {
      const su = currentSupplier();
      if (!offerInitialized && su) { if (!offerEdited) price.value = String(su.pricePerUnit ?? ''); offerInitialized = true; }
    }
    for (const input of [qty, price, duration]) input.addEventListener('input', updateSupply);
    supplier.addEventListener('change', () => { offerInitialized = true; offerEdited = false; price.value = String(currentSupplier()?.pricePerUnit ?? ''); updateSupply(); });
    const pair = node('div', 'form-grid'); pair.append(field('Units delivered per tick', qty), field('Duration in ticks', duration));
    sectionHeadings[1].append(helpPin('Order supply help', 'Drill capacity goes to competitive offers. Listed prices and current capacity do not guarantee future delivery. Queued contracts wait for capacity; active contracts deliver each tick. Payment is charged upfront.'));
    supply.append(field('Drill & spice', supplier), supplierInfo, capacity, field('Your competitive offer per unit', price), pair, cost, warning, sign, supplyFeedback);
    const contractRows = new Map(), contractList = node('div'), contractEmpty = node('p', 'muted', 'No active or queued contracts for this outpost.');
    contracts.append(contractEmpty, contractList);
    if (!popup) contracts.append(button('Add a supply contract →', () => goToSection(1), 'primary wide'));
    return { root, title, facts, attention, products, productRows, productGrid, updatePrices, supplier, price, initializeOffer, updateSupply, contractList, contractRows, contractEmpty, sectionButtons, setCurrentSection };
  }
  function render(id, fetched = {}, { loading = false } = {}) {
    const s = getState(), store = popup ? ownedStores(s).find(st => st.storeId === id) : selectedOwnedStore(s, id);
    if (s.phase !== 'PLAYING' || !store) { el.hidden = true; selected = null; return; }
    el.hidden = false; selected = store.storeId;
    let view = views.get(selected); if (!view) { view = makeView(selected); views.set(selected, view); }
    if (el.firstChild !== view.root) { el.replaceChildren(view.root); el.scrollTop = 0; view.setCurrentSection(0); }
    view.title.textContent = worldLabel(store.storeName);
    const attention = storeAttention(s, store, fetched).join(' ');
    if (view.attention.textContent !== attention) view.attention.textContent = attention;
    view.attention.hidden = !attention;
    const financials = selectStoreDetails(s, { name: store.storeName }, fetched).financials;
    view.facts.textContent = '★ ' + (store.rating?.toFixed(1) ?? 'Unavailable') + ' / 5 · Storage ' + store.usedShelfSpace + ' / ' + store.shelfCapacity
      + ' · Outpost sales · ' + (financials?.windowTicks ?? 5) + ' ticks ' + money(financials?.recentRevenue);
    for (const p of storeProducts(s, store, fetched)) {
      const key = productKey(p); let row = view.productRows.get(key);
      if (!row) {
        const box = node('section', 'price-product'), inventory = node('p', 'muted'), configured = node('p', 'small');
        const input = numberInput(p.price ?? '', 0, INPUT_LIMITS.money); input.setAttribute('data-price-input', key);
        input.setAttribute('aria-label', productLabel(p.productCategory) + ' selling price per unit');
        const feedback = status();
        row = { box, inventory, configured, input, feedback, productCategory: p.productCategory, qualityTier: p.qualityTier, currentPrice: p.price, dirty: false, pending: false };
        input.addEventListener('input', () => { row.dirty = true; feedback.textContent = ''; view.updatePrices(); });
        box.append(field(productLabel(p.productCategory), input), inventory, configured, feedback);
        view.productGrid.append(box); view.productRows.set(key, row);
      }
      if (row.savedPrice === p.price) row.savedPrice = undefined;
      row.currentPrice = row.savedPrice ?? p.price; row.priceKnown = fetched.pricing != null || row.savedPrice != null;
      row.inventory.textContent = 'Stock ' + p.quantity; row.inventory.title = p.quantity + ' units in storage';
      row.configured.textContent = !row.priceKnown || row.currentPrice == null ? priceText(null, { known: row.priceKnown, loading }) : 'Now ' + money(row.currentPrice);
      row.configured.title = !row.priceKnown || row.currentPrice == null ? priceText(null, { known: row.priceKnown, loading }) : 'Current price ' + money(row.currentPrice) + ' / unit';
      row.configured.className = row.currentPrice == null ? 'small amber' : 'small muted';
      if (!row.dirty && !row.pending && document.activeElement !== row.input) row.input.value = row.currentPrice == null ? '' : String(row.currentPrice);
    }
    view.updatePrices();
    const options = new Map([...view.supplier.children].map(o => [o.value, o]));
    for (const su of s.suppliers) {
      let option = options.get(String(su.id));
      if (!option) { option = node('option'); option.value = String(su.id); view.supplier.append(option); }
      const label = worldLabel(su.name) + ' · ' + productLabel(su.productCategory);
      if (option.textContent !== label) option.textContent = label;
      options.delete(String(su.id));
    }
    for (const option of options.values()) option.remove();
    if (!s.suppliers.some(su => String(su.id) === view.supplier.value)) { view.supplier.value = String(s.suppliers[0]?.id ?? ''); }
    view.initializeOffer(); view.updateSupply();
    const currentContracts = s.contracts.filter(c => c.storeId === selected), remaining = new Set();
    view.contractEmpty.hidden = currentContracts.length > 0;
    for (const c of currentContracts) {
      remaining.add(c.contractId); let row = view.contractRows.get(c.contractId);
      if (!row) {
        const box = node('section', 'contract'), title = node('h3'), info = node('p', 'muted'), feedback = status();
        row = { box, title, info, feedback, pending: false };
        const cancel = button('Cancel contract', async () => {
          if (row.pending || !canAct(store.storeId)) return;
          if (!confirm('Cancel this supply contract? The server applies its cancellation refund and penalty rules.')) return;
          row.pending = true; cancel.disabled = true; feedback.textContent = 'Cancelling…';
          try { await api.cancelContract(c.contractId); feedback.textContent = 'Cancellation accepted.'; onChange(); }
          catch (e) { feedback.textContent = errorMessage(e); }
          finally { row.pending = false; cancel.disabled = !canAct(store.storeId); }
        }, 'sec');
        box.append(title, info, cancel, feedback); view.contractList.append(box); view.contractRows.set(c.contractId, row);
      }
      const su = s.suppliers.find(su => su.id === c.supplierId);
      row.title.textContent = (worldLabel(c.supplierName ?? su?.name) ?? 'Drill #' + c.supplierId) + ' · ' + c.status;
      row.info.textContent = (su ? productLabel(su.productCategory) + ' · ' : '') + c.quantityPerTick + ' units / tick · ' + money(c.offeredPrice) + ' / unit · ' + (c.status === 'QUEUED' ? 'Waiting for capacity · ' + c.durationTicks + ' ticks' : 'Ticks ' + c.startTick + '–' + c.endTick + ' · ' + Math.max(0, c.endTick - s.tick) + ' remaining');
    }
    for (const [id, row] of view.contractRows) if (!remaining.has(id)) { row.box.remove(); view.contractRows.delete(id); }
  }
  return { render, focus() { views.get(selected)?.sectionButtons[0].focus(); }, reset() { views.clear(); selected = null; el.replaceChildren(); } };
}
