import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
import { node, status, field, numberInput } from './dom.mjs';
import { ownedStores, money, INPUT_LIMITS } from './viewState.mjs';
import { updateSupplyPreview, createSupplySubmission } from './supply.mjs';

export function createSupplierDialog(dialog, getState, api, { onChange = () => {} } = {}) {
  const title = dialog.querySelector('[data-supplier-title]'), body = dialog.querySelector('[data-supplier-body]');
  let selected = null, view = null, version = 0;
  const pendingState = { pending: false };
  let backdropPointer = null, dismissOnClick = false;
  const clearBackdropGesture = () => { backdropPointer = null; dismissOnClick = false; };
  const outside = event => {
    const r = dialog.getBoundingClientRect();
    return event.clientX < r.left || event.clientX > r.right || event.clientY < r.top || event.clientY > r.bottom;
  };
  const currentSupplier = () => getState().suppliers.find(su => su.id === selected);
  function makeView() {
    const contracts = node('section'), contractList = node('tbody'), contractEmpty = node('p', 'muted', 'No active or queued contracts with this drill.');
    contracts.setAttribute('data-supplier-contracts', '');
    const table = node('table'), headers = node('tr'), head = node('thead'), scroll = node('div', 'table-scroll');
    for (const label of ['Outpost', 'Status', 'Units / tick', 'Price / unit', 'Timing']) headers.append(node('th', '', label));
    head.append(headers); table.append(head, contractList); scroll.append(table);
    contracts.append(node('h3', '', 'Your active & queued contracts'),
      node('p', 'muted', 'Only your house’s contracts are visible. Other players’ contracts are not available.'), contractEmpty, scroll);
    const facts = node('dl', 'store-facts'), values = {};
    for (const [key, label] of [['productCategory', 'Product'], ['pricePerUnit', 'Listed price / unit'],
      ['capacityPerTick', 'Total capacity / tick'], ['usedCapacity', 'Used capacity / tick'], ['available', 'Available / tick']]) {
      values[key] = node('dd'); facts.append(node('dt', '', label), values[key]);
    }
    const form = node('section'), store = node('select'), qty = numberInput(10, 1, INPUT_LIMITS.quantityPerTick), price = numberInput(currentSupplier()?.pricePerUnit ?? '', 1, INPUT_LIMITS.money), duration = numberInput(20, 1, INPUT_LIMITS.durationTicks);
    for (const [key, input] of [['store', store], ['qty', qty], ['price', price], ['duration', duration]]) input.setAttribute('data-supply-' + key, '');
    const cost = node('div', 'cost-card'), warning = status(), feedback = status();
    cost.setAttribute('data-supply-cost', ''); feedback.setAttribute('data-supply-feedback', '');
    const requestVersion = version;
    function update() {
      const s = getState(), su = currentSupplier(), destination = ownedStores(s).find(st => String(st.storeId) === store.value);
      const readOnly = ['spectator', 'admin'].includes(String(s.team ?? '').toLowerCase());
      if (readOnly) { contracts.remove(); form.remove(); }
      else if (requestVersion === version && dialog.open) {
        if (!contracts.parentElement) body.append(contracts);
        if (!form.parentElement) body.append(form);
      }
      const warnings = [];
      if (!su) warnings.push('This drill is no longer available.');
      if (s.phase !== 'PLAYING') warnings.push('Supply contracts can be created during play.');
      if (!destination) warnings.push('Select an outpost you own to create a contract.');
      const { check, capacity } = updateSupplyPreview(cost, warning, { quantity: qty.value, price: price.value,
        duration: duration.value, balance: s.balance, supplier: su, store: destination, warnings });
      for (const [key, value] of Object.entries(values)) value.textContent = key === 'available' ? capacity.available ?? 'Unavailable'
        : key === 'pricePerUnit' ? money(su?.pricePerUnit) : key === 'productCategory' ? (productLabel(su?.productCategory) ?? 'Unavailable') : su?.[key] ?? 'Unavailable';
      sign.disabled = readOnly || submission.pending || requestVersion !== version || !dialog.open || s.phase !== 'PLAYING' || !su || !destination || !check.valid;
      return { supplier: su, store: destination, check };
    }
    const submission = createSupplySubmission({ update, feedback, signContract: contract => api.signContract(contract),
      onChange, isCurrent: () => requestVersion === version, pendingState, onSettled: () => view?.update() });
    const sign = submission.button;
    for (const input of [qty, price, duration]) input.addEventListener('input', update);
    store.addEventListener('change', update);
    const pair = node('div', 'form-grid'); pair.append(field('Units delivered per tick', qty), field('Duration in ticks', duration));
    form.append(node('h3', '', 'Create a supply contract'), field('Outpost to supply', store), field('Your competitive offer per unit', price), pair, cost, warning, sign, feedback,
      node('p', 'muted', 'Payment is charged upfront. Queued contracts wait for capacity; active contracts deliver each tick. Listed prices and current capacity do not guarantee future delivery.'));
    body.replaceChildren(facts, contracts, form);
    return { store, update, contractList, contractEmpty, contractTable: scroll };
  }
  function render() {
    if (!dialog.open || !view) return;
    title.textContent = worldLabel(currentSupplier()?.name) ?? 'Drill unavailable';
    const options = new Map([...view.store.children].map(o => [o.value, o]));
    const stores = ownedStores(getState());
    for (const st of stores) {
      let option = options.get(String(st.storeId));
      if (!option) { option = node('option'); option.value = String(st.storeId); view.store.append(option); }
      if (option.textContent !== worldLabel(st.storeName)) option.textContent = worldLabel(st.storeName);
      options.delete(String(st.storeId));
    }
    for (const option of options.values()) option.remove();
    if (!stores.some(st => String(st.storeId) === view.store.value)) view.store.value = String(stores[0]?.storeId ?? '');
    view.store.disabled = !stores.length || getState().phase !== 'PLAYING';
    const s = getState(), contracts = s.contracts.filter(c => c.supplierId === selected && (c.status === 'ACTIVE' || c.status === 'QUEUED'));
    view.contractEmpty.hidden = contracts.length > 0; view.contractTable.hidden = !contracts.length;
    view.contractList.replaceChildren(...contracts.map(c => {
      const row = node('tr'); row.setAttribute('data-contract-id', c.contractId);
      const storeName = s.myStores.find(st => st.storeId === c.storeId)?.storeName
        ?? Object.entries(s.storesByName).find(([, st]) => st.id === c.storeId)?.[0] ?? 'Outpost #' + c.storeId;
      const timing = c.status === 'QUEUED' ? (c.durationTicks ?? '—') + ' ticks · Waiting for capacity'
        : 'Ticks ' + (c.startTick ?? '—') + '–' + (c.endTick ?? '—')
          + (Number.isFinite(c.endTick) ? ' · ' + Math.max(0, c.endTick - s.tick) + ' remaining' : '');
      for (const value of [worldLabel(storeName), c.status, c.quantityPerTick, money(c.offeredPrice), timing]) row.append(node('td', '', value ?? '—'));
      return row;
    }));
    view.update();
  }
  function reset() {
    clearBackdropGesture();
    version++; selected = null; view = null; body.replaceChildren();
    if (dialog.open) dialog.close();
  }
  dialog.querySelector('[data-supplier-close]').addEventListener('click', () => dialog.close());
  dialog.addEventListener('close', () => { if (!dialog.open) reset(); });
  // Live contract updates can move the dialog between a press and release.
  // Dismiss only a complete gesture that began and ended on the backdrop.
  dialog.addEventListener('pointerdown', e => {
    clearBackdropGesture();
    if (e.button === 0 && e.target === dialog && outside(e)) backdropPointer = e.pointerId;
  }, true);
  dialog.addEventListener('pointerup', e => {
    dismissOnClick = backdropPointer != null && backdropPointer === e.pointerId && e.target === dialog && outside(e);
    backdropPointer = null;
  }, true);
  dialog.addEventListener('pointercancel', clearBackdropGesture);
  dialog.addEventListener('click', e => {
    const dismiss = dismissOnClick; clearBackdropGesture();
    if (dismiss && e.target === dialog && outside(e)) dialog.close();
  });
  return {
    open(supplier) { clearBackdropGesture(); version++; selected = supplier.id; if (!dialog.open) dialog.showModal(); view = makeView(); render(); },
    render, reset,
  };
}
