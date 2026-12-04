import { productLabel } from '../../../map-renderer/story.mjs';
// Pure presentation and validation: no DOM, requests, or strategy.
import { displayNameFor, formatTeamName } from '../../../map-renderer/teamNames.mjs';
export { validateDisplayName, displayNameTaken } from '../../../map-renderer/teamNames.mjs';
export const money = n => Number.isFinite(n) ? '$' + n.toLocaleString() : 'Unavailable';
export const teamLabel = (s, name) => formatTeamName(name, s.teamDisplayNames ?? {});
export const teamDisplayName = (s, name) => displayNameFor(name, s.teamDisplayNames ?? {});
export const priceText = (price, { known = true, loading = false } = {}) => Number.isFinite(price)
  ? money(price) : known ? 'No price set' : loading ? 'Loading…' : 'Unavailable';
export function phaseView(phase) {
  return { map: phase === 'AUCTION' || phase === 'PLAYING', lobby: phase === 'LOBBY', auction: phase === 'AUCTION', playing: phase === 'PLAYING', results: phase === 'FINISHED' };
}
export const ownedStores = s => s.myStores.filter(st => {
  const live = s.storesByName[st.storeName];
  return !live || !Object.hasOwn(live, 'owner') || live.owner === s.team;
});
export const selectedOwnedStore = (s, id) => ownedStores(s).find(st => st.storeId === id) ?? ownedStores(s)[0] ?? null;
export function teamSummary(s) {
  const index = s.leaderboard.findIndex(e => e.teamName === s.team), e = s.leaderboard[index];
  return { score: e?.score ?? null, rank: index < 0 ? null : index + 1, teams: s.leaderboard.length, revenue: e?.totalRevenue ?? null };
}
export const storeSales = () => null; // The current API has no store-level revenue.
export const productKey = p => p.productCategory + '/' + p.qualityTier;
export function storeProducts(s, store, fetched = {}) {
  const products = new Map();
  for (const p of [...(store.inventory ?? []), ...(fetched.pricing ?? []), ...s.suppliers,
    ...s.contracts.filter(c => c.storeId === store.storeId).map(c => s.suppliers.find(su => su.id === c.supplierId)).filter(Boolean)]) {
    if (!p.productCategory || !p.qualityTier) continue;
    const key = productKey(p);
    if (!products.has(key)) products.set(key, { productCategory: p.productCategory, qualityTier: p.qualityTier, quantity: 0, price: null });
  }
  for (const p of store.inventory ?? []) products.get(productKey(p)).quantity = p.quantity;
  for (const p of fetched.pricing ?? []) products.get(productKey(p)).price = p.price;
  return [...products.values()];
}
export function storeAttention(s, store, fetched = {}) {
  if (s.phase !== 'PLAYING' || !store) return [];
  const contracts = s.contracts.filter(c => c.storeId === store.storeId && (c.status === 'ACTIVE' || c.status === 'QUEUED'));
  const contracted = new Set(contracts.map(c => s.suppliers.find(su => su.id === c.supplierId)).filter(Boolean).map(productKey));
  const hints = [];
  if (fetched.pricing != null) {
    const missing = storeProducts(s, store, fetched).filter(p => p.price == null && (p.quantity > 0 || contracted.has(productKey(p))));
    if (missing.length) hints.push('Set selling prices for ' + missing.map(p => productLabel(p.productCategory).toLowerCase()).join(', ') + '.');
  }
  if (!contracts.length) hints.push('No active or queued supply contract.');
  return hints;
}
export const INPUT_LIMITS = { money: 1000000, quantityPerTick: 200, durationTicks: 2700 };
export function wholeNumber(value, min = 0, max = Number.MAX_SAFE_INTEGER) {
  if (value == null || String(value).trim() === '') return null;
  const n = Number(value);
  return Number.isSafeInteger(n) && n >= min && n <= max ? n : null;
}
export function validateSupply(qty, price, duration, balance) {
  const quantityPerTick = wholeNumber(qty, 1), offeredPrice = wholeNumber(price, 1), durationTicks = wholeNumber(duration, 1);
  const total = quantityPerTick * offeredPrice * durationTicks;
  let error = [quantityPerTick, offeredPrice, durationTicks].includes(null) ? 'Enter positive whole numbers in all supply fields.'
    : quantityPerTick > INPUT_LIMITS.quantityPerTick ? 'Supply quantity must not exceed 200 units per tick.'
    : offeredPrice > INPUT_LIMITS.money ? 'Your offer per unit must not exceed ' + money(INPUT_LIMITS.money) + '.'
    : durationTicks > INPUT_LIMITS.durationTicks ? 'Supply duration must not exceed 2700 ticks.'
    : !Number.isSafeInteger(total) ? 'The upfront commitment is too large.'
    : total > balance ? 'Not enough cash for this upfront commitment.' : '';
  return { valid: !error, quantityPerTick, offeredPrice, durationTicks, total: error && !Number.isSafeInteger(total) ? null : total, remaining: balance - total, error };
}
export function validateBid(value, auction, balance, now = Date.now(), settings = {}, team = null) {
  const amount = wholeNumber(value, 1);
  const error = !auction ? 'Waiting for the next auction round.'
    : auction.endsAtEpochMs && now >= auction.endsAtEpochMs ? 'This round has closed. Waiting for the server.'
    : amount == null ? 'Enter a positive whole-number bid.'
    : amount < (settings?.minBid ?? 1) ? 'Your bid must be at least ' + money(settings.minBid) + '.'
    : amount > (settings?.maxBid ?? Number.MAX_SAFE_INTEGER) ? 'Your bid must not exceed ' + money(settings.maxBid) + '.'
    : team && auction.currentLeader === team ? 'You are already leading this round.'
    : amount <= (auction.currentHighBid ?? 0) ? 'Your bid must exceed the current high bid.'
    : amount > balance ? 'Your bid exceeds available cash.' : '';
  return { valid: !error, amount, remaining: amount == null ? null : balance - amount, error };
}
export function auctionQueue(s) {
  const order = s.storeOrder ?? [], index = order.indexOf(s.auction?.storeName);
  return { upcoming: index < 0 ? null : order.slice(index + 1).map(name => s.storesByName[name]), won: Object.values(s.storesByName).filter(st => st.owner === s.team) };
}
