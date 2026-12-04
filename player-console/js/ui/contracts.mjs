import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
// player-console/js/ui/contracts.mjs
// Build the drill/contract FORM once (per supplier+store set), then live-update only
// the active/queued contracts table each tick — so the dropdowns and number inputs you're
// editing aren't wiped by the per-tick re-render.

// Escape server-supplied strings (store/supplier names, contract status) before they
// enter innerHTML. worldLabel() only remaps bundled demo names and passes everything
// else through unchanged, so names from custom/uploaded maps reach the DOM verbatim.
// Mirrors the helper in storeDialog.mjs.
const escape = value => String(value ?? '—').replace(/[&<>"']/g,
  c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

export function renderContracts(el, s, api) {
  if (s.phase !== 'PLAYING') { el.className = 'card empty'; el.innerHTML = ''; el.dataset.sig = ''; return; }
  el.className = 'card';
  const suppliers = s.suppliers ?? [];
  const sig = suppliers.map(x => x.id).join(',') + '|' + s.myStores.map(x => x.storeId).join(',');
  if (el.dataset.sig !== sig) {
    el.dataset.sig = sig;
    const supplierOpts = suppliers.map(su =>
      `<option value="${su.id}">${escape(worldLabel(su.name))} (${escape(productLabel(su.productCategory))} $${su.pricePerUnit})</option>`).join('');
    const myStoreOpts = s.myStores.map(st => `<option value="${st.storeId}">${escape(worldLabel(st.storeName))}</option>`).join('');
    el.innerHTML = `
      <h3>Drills &amp; contracts</h3>
      <div class="row"><select id="supplier">${supplierOpts}</select><select id="cStore">${myStoreOpts}</select></div>
      <div class="row">
        <span>qty</span><input class="n" id="cQty" value="10">
        <span>$/u</span><input class="n" id="cPrice" value="12">
        <span>ticks</span><input class="n" id="cDur" value="20">
        <button id="signBtn">Sign</button>
      </div>
      <table><thead><tr><th>#</th><th>Drill → outpost</th><th>q/t</th><th>status</th><th></th></tr></thead><tbody id="contractsBody"></tbody></table>`;
    el.querySelector('#signBtn').onclick = () => api.signContract({
      supplierId: Number(el.querySelector('#supplier').value),
      storeId: Number(el.querySelector('#cStore').value),
      quantityPerTick: Number(el.querySelector('#cQty').value),
      offeredPrice: Number(el.querySelector('#cPrice').value),
      durationTicks: Number(el.querySelector('#cDur').value),
    });
  }
  const body = el.querySelector('#contractsBody');       // live update only the table rows
  body.innerHTML = s.contracts.map(c =>
    `<tr><td>${c.contractId}</td><td>${escape(c.supplierName)} → #${c.storeId}</td><td>${c.quantityPerTick}</td>
      <td><span class="tag ${escape(c.status)}">${escape(c.status)}</span></td>
      <td><button class="sec cancel" data-id="${c.contractId}">Cancel</button></td></tr>`).join('');
  body.querySelectorAll('.cancel').forEach(b => b.onclick = () => api.cancelContract(Number(b.dataset.id)));
}
