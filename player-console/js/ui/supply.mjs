import { node, button, errorMessage } from './dom.mjs';
import { money, validateSupply } from './viewState.mjs';

export function supplierCapacity(supplier) {
  const total = Number.isFinite(supplier?.capacityPerTick) ? supplier.capacityPerTick : null;
  const used = Number.isFinite(supplier?.usedCapacity) ? supplier.usedCapacity : null;
  return { total, used, available: total == null || used == null ? null : Math.max(0, total - used) };
}

export function updateSupplyPreview(cost, warning, { quantity, price, duration, balance, supplier, store, warnings = [] }) {
  const check = validateSupply(quantity, price, duration, balance), capacity = supplierCapacity(supplier);
  cost.replaceChildren(node('p', '', quantity + ' units × ' + money(check.offeredPrice) + ' × ' + duration + ' ticks'),
    node('strong', '', 'Upfront commitment ' + (check.valid ? money(check.total) : 'Unavailable')),
    node('p', '', 'Cash after signing ' + (check.valid ? money(check.remaining) : 'Unavailable')));
  const messages = [...warnings];
  if (check.error) messages.push(check.error);
  if (capacity.available != null && check.quantityPerTick > capacity.available) {
    messages.push('Your quantity exceeds current drill free capacity and may wait in the queue.');
  }
  if (store && check.quantityPerTick > store.shelfCapacity - store.usedShelfSpace) {
    messages.push('Your delivery exceeds current free storage space. Excess spice may be discarded.');
  }
  warning.textContent = messages.join(' ');
  return { check, capacity };
}

export function createSupplySubmission({ update, feedback, signContract, onChange, isCurrent = () => true,
  pendingState = { pending: false }, onSettled }) {
  const sign = button('Sign supply contract', async () => {
    const { supplier, store, check } = update();
    if (sign.disabled || pendingState.pending) return;
    pendingState.pending = true; update(); feedback.textContent = 'Signing…';
    try {
      await signContract({ supplierId: supplier.id, storeId: store.storeId, quantityPerTick: check.quantityPerTick,
        offeredPrice: check.offeredPrice, durationTicks: check.durationTicks });
      if (isCurrent()) { feedback.textContent = 'Contract signed. Check its queued or active status.'; onChange(); }
    } catch (e) { if (isCurrent()) feedback.textContent = errorMessage(e); }
    finally {
      pendingState.pending = false;
      if (onSettled) onSettled(); else if (isCurrent()) update();
    }
  }, 'primary wide');
  sign.setAttribute('data-supply-submit', '');
  return { button: sign, get pending() { return pendingState.pending; } };
}
