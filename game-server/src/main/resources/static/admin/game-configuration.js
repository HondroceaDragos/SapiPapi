(function (root, factory) {
  const api = factory(root);
  if (typeof module === 'object' && module.exports) module.exports = api;
  else root.GameConfiguration = api;
})(globalThis, function (root) {
  'use strict';

  const storageKey = 'retail-sim.game-configuration';
  const fields = {
    name: ['g-name', ''],
    competitionLabel: ['g-competition-label', null],
    startingBalance: ['g-balance', 100000],
    playingTicks: ['g-ticks', 500],
    tickIntervalMs: ['g-tick', 2000],
    auctionRoundDurationSeconds: ['g-auction', 10],
    auctionStrategy: ['g-auction-strategy', 'SEQUENTIAL'],
    mapId: ['g-map', null],
    auctionPollIntervalMs: ['g-poll-interval', 250],
    auctionBidCooldownMs: ['g-bid-cooldown', 500],
    auctionMaxStoresPerTeam: ['g-max-stores', 2],
    auctionMinBid: ['g-min-bid', 1],
    auctionMaxBid: ['g-max-bid', 1000000],
    contractCancelPenaltyPercent: ['g-cancel-penalty', 20],
    maxContractDurationFraction: ['g-max-duration-fraction', 0.1],
    initialRating: ['g-initial-rating', 3],
    minRating: ['g-min-rating', 0.5],
    maxRating: ['g-max-rating', 5],
    demandPerCustomer: ['g-demand-per-customer', 1.5],
    demandElasticityK: ['g-elasticity-k', 3],
    fulfillmentTarget: ['g-fulfillment-target', 0.8],
    fulfillmentRewardScale: ['g-fulfillment-reward', 0.02],
    stockoutPenaltyScale: ['g-stockout-penalty', 0.05],
    ratingDeltaScale: ['g-rating-delta-scale', 0.05],
    publicStoreVisibility: ['g-public-store', false],
    exposeQueuedDemand: ['g-expose-queued', false],
    spectatorPriceVisibility: ['g-spectator-price', true],
    playerStoreRevenueVisibility: ['g-player-revenue', false],
    playerStoreRevenueSummaryVisibility: ['g-player-revenue-summary', false],
    playerSupplierAssociationsVisibility: ['g-player-supplier-assoc', false]
  };
  const defaults = Object.freeze({
    ...Object.fromEntries(Object.entries(fields).map(([key, [, value]]) => [key, value])),
    participatingTeamIds: Object.freeze([])
  });

  function browserStorage() {
    try { return root.localStorage; } catch { return null; }
  }

  function stored(storage) {
    try {
      const value = JSON.parse(storage?.getItem(storageKey) || 'null');
      return value && typeof value === 'object' && !Array.isArray(value) ? value : null;
    } catch { return null; }
  }

  function normalize(configuration) {
    const value = configuration && typeof configuration === 'object' ? configuration : {};
    const result = {};
    for (const [key, [, fallback]] of Object.entries(fields)) {
      const candidate = value[key];
      if (key === 'mapId') result[key] = Number.isFinite(candidate) ? candidate : null;
      else if (key === 'competitionLabel') result[key] = typeof candidate === 'string' ? candidate.trim() || null : null;
      else result[key] = typeof candidate === typeof fallback && (typeof fallback !== 'number' || Number.isFinite(candidate)) ? candidate : fallback;
    }
    result.participatingTeamIds = Array.isArray(value.participatingTeamIds)
      ? value.participatingTeamIds.filter(Number.isFinite) : [];
    return result;
  }

  function read(storage = browserStorage()) {
    return normalize(stored(storage));
  }

  function hasSaved(storage = browserStorage()) {
    return stored(storage) !== null;
  }

  function save(configuration, storage = browserStorage()) {
    const result = normalize(configuration);
    try { storage?.setItem(storageKey, JSON.stringify(result)); } catch {}
    return result;
  }

  function capture(document) {
    const result = {};
    for (const [key, [id, fallback]] of Object.entries(fields)) {
      const element = document.getElementById(id);
      if (key === 'mapId') result[key] = element.value ? Number(element.value) : null;
      else if (key === 'competitionLabel') result[key] = element.value.trim() || null;
      else if (typeof fallback === 'boolean') result[key] = element.checked;
      else result[key] = typeof fallback === 'number' ? Number(element.value) : element.value;
    }
    result.participatingTeamIds = Array.from(document.querySelectorAll('.team-check'))
      .filter(element => element.checked).map(element => Number(element.value));
    return result;
  }

  function apply(document, configuration) {
    const values = normalize(configuration);
    for (const [key, [id, fallback]] of Object.entries(fields)) {
      const element = document.getElementById(id);
      if (typeof fallback === 'boolean') element.checked = values[key];
      else element.value = values[key] == null ? '' : String(values[key]);
    }
    const selected = new Set(values.participatingTeamIds);
    document.querySelectorAll('.team-check').forEach(element => { element.checked = selected.has(Number(element.value)); });
  }

  return { storageKey, defaults, read, hasSaved, save, capture, apply };
});
